import * as esbuild from 'esbuild';
import fs from 'node:fs';
import path from 'node:path';

const root = path.resolve(import.meta.dirname);
const distDir = path.join(root, 'dist');
fs.mkdirSync(distDir, { recursive: true });

const buildResult = await esbuild.build({
  entryPoints: [path.join(root, 'src', 'main.tsx')],
  bundle: true,
  minify: true,
  format: 'iife',
  target: ['es2022'],
  jsx: 'automatic',
  define: {
    'process.env.NODE_ENV': '"production"',
  },
  outdir: distDir,
  entryNames: 'bundle',
  write: false,
});

let rawJs = '';
let bundledCss = '';
for (const file of buildResult.outputFiles) {
  if (file.path.endsWith('.js')) rawJs += file.text;
  if (file.path.endsWith('.css')) bundledCss += file.text;
}

const customCss = fs.readFileSync(path.join(root, 'src', 'styles.css'), 'utf-8');
const safeCss = `${bundledCss}\n${customCss}`.replaceAll('</style', '<\\/style');
const safeJs = rawJs.replaceAll('</script', '<\\/script');

// Self-check JS syntax before writing single-file HTML.
new Function(safeJs);

const template = fs.readFileSync(path.join(root, 'index.html'), 'utf-8');
const html = template
  .replace('<!--INLINE_CSS-->', () => `<style>${safeCss}</style>`)
  .replace('<!--INLINE_JS-->', () => `<script>${safeJs}</script>`);

if (html.includes('<!--INLINE_JS-->') || html.includes('<!--INLINE_CSS-->')) {
  throw new Error('Template placeholder leaked into final HTML bundle');
}

const outPath = path.join(distDir, 'board.html');
fs.writeFileSync(outPath, html, 'utf-8');
console.log(`Built ${outPath} (${(Buffer.byteLength(html, 'utf-8') / 1024).toFixed(1)} KiB) — JS parse OK`);
