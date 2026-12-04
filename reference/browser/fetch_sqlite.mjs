// Download the pinned SQLite WebAssembly build of sqlite.org, check its SHA-256 digest, and unpack it.
// The repository keeps no binary file: CI and each developer run this script.
//
//   node reference/browser/fetch_sqlite.mjs <folder>
//
// The script writes the zip file and its unpacked folder in <folder>, and prints the path of the folder that
// has `jswasm/sqlite3.mjs` (the value of AAVANAM_SQLITE_DIR). It uses the system `unzip` command.

import { createHash } from 'node:crypto';
import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const pin = JSON.parse(readFileSync(path.join(here, 'sqlite-wasm.json'), 'utf8'));
const folder = process.argv[2];
if (!folder) {
  console.error('usage: node fetch_sqlite.mjs <folder>');
  process.exit(2);
}
mkdirSync(folder, { recursive: true });
const zip = path.join(folder, path.basename(new URL(pin.url).pathname));
const sha = (bytes) => createHash('sha256').update(bytes).digest('hex');

if (!existsSync(zip) || sha(readFileSync(zip)) !== pin.sha256) {
  const response = await fetch(pin.url);
  if (!response.ok) throw new Error(`the download of ${pin.url} failed: HTTP ${response.status}`);
  const bytes = Buffer.from(await response.arrayBuffer());
  if (sha(bytes) !== pin.sha256) throw new Error(`the SHA-256 digest of ${pin.url} is ${sha(bytes)}, not ${pin.sha256}`);
  writeFileSync(zip, bytes);
}
const unpacked = path.join(folder, pin.folder);
if (!existsSync(path.join(unpacked, 'jswasm', 'sqlite3.mjs'))) execFileSync('unzip', ['-q', '-o', zip, '-d', folder]);
if (!existsSync(path.join(unpacked, 'jswasm', 'sqlite3.mjs'))) throw new Error(`the zip file has no ${pin.folder}/jswasm/sqlite3.mjs`);
console.log(path.resolve(unpacked));
