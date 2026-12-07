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
const jsText = jsResult.outputFiles[0].text;
const template = fs.readFileSync(path.join(root, 'index.html'), 'utf-8');

const html = template
  .replace('<!--INLINE_CSS-->', `<style>${cssText}</style>`)
  .replace('<!--INLINE_JS-->', `<script>${jsText}</script>`);

const outPath = path.join(distDir, 'board.html');
fs.writeFileSync(outPath, html, 'utf-8');
console.log(`Built ${outPath} (${(Buffer.byteLength(html, 'utf-8') / 1024).toFixed(1)} KiB)`);
