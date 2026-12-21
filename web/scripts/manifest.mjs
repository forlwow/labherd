// Record the complete build before packaging, including dynamic imports and public files.
import { createHash } from 'node:crypto';
import { lstatSync, readdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join, sep } from 'node:path';
import { fileURLToPath } from 'node:url';

const dist = fileURLToPath(new URL('../dist/', import.meta.url));
const manifest = 'labherd-assets.json';
const files = {};
for (const file of readdirSync(dist, { recursive: true }).sort()) {
  const path = join(dist, file);
  const stat = lstatSync(path);
  if (stat.isDirectory()) continue;
  if (!stat.isFile() || file === manifest) throw new Error(`Unexpected build output: ${file}`);
  files[file.split(sep).join('/')] = createHash('sha256').update(readFileSync(path)).digest('hex');
}
const graph = JSON.parse(readFileSync(join(dist, 'vite-assets.json'), 'utf8'));
for (const chunk of Object.values(graph)) {
  for (const file of [chunk.file, ...(chunk.css ?? []), ...(chunk.assets ?? [])]) {
    if (!Object.hasOwn(files, file)) throw new Error(`Missing Vite output: ${file}`);
  }
}
writeFileSync(join(dist, manifest), JSON.stringify(files), { flag: 'wx' });
