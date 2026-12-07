import * as esbuild from 'esbuild';
import fs from 'node:fs';
import path from 'node:path';

const root = path.resolve(import.meta.dirname);
const distDir = path.join(root, 'dist');
fs.mkdirSync(distDir, { recursive: true });

const jsResult = await esbuild.build({
  entryPoints: [path.join(root, 'src', 'main.ts')],
  bundle: true,
  minify: true,
  format: 'iife',
  target: ['es2022'],
  write: false,
});

const cssText = fs.readFileSync(path.join(root, 'src', 'styles.css'), 'utf-8');
const rawJs = jsResult.outputFiles[0].text;
// Escape </script> sequences so HTML parser never prematurely closes the tag.
const safeJs = rawJs.replaceAll('</script', '<\\/script');
const safeCss = cssText.replaceAll('</style', '<\\/style');

// Self-check: verify bundled JS parses cleanly before writing HTML.
new Function(safeJs);

const template = fs.readFileSync(path.join(root, 'index.html'), 'utf-8');
// IMPORTANT: always pass replacement functions so $& / $' / $$ inside JS are NOT expanded!
const html = template
  .replace('<!--INLINE_CSS-->', () => `<style>${safeCss}</style>`)
  .replace('<!--INLINE_JS-->', () => `<script>${safeJs}</script>`);

if (html.includes('<!--INLINE_JS-->') || html.includes('<!--INLINE_CSS-->')) {
  throw new Error('Template placeholder leaked into final HTML bundle');
}

const outPath = path.join(distDir, 'board.html');
fs.writeFileSync(outPath, html, 'utf-8');
console.log(`Built ${outPath} (${(Buffer.byteLength(html, 'utf-8') / 1024).toFixed(1)} KiB) — JS parse OK`);
