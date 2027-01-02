// The named stores of one origin, on the origin private file system (OPFS). Run this module in a dedicated
// Worker: the `opfs-sahpool` VFS of the SQLite WebAssembly build uses sync access handles, and a page cannot
// have them. Each named store is one VFS pool in its own directory. One tab at a time can open a store.

import { WasmConnection } from './db.mjs';

const ROOT = 'aavanam-stores'; // the OPFS directory of the stores of the reader
const NAME = /^[a-z0-9][a-z0-9_-]{0,63}$/;

let sqlite3 = null;
const pools = new Map(); // store name -> the pool utility of its VFS

// Load the SQLite WebAssembly build one time. `url` is the URL of its `sqlite3.mjs`.
export async function load(url) {
  if (sqlite3 === null) {
    const module = await import(url);
    sqlite3 = await module.default();
    const missing = !sqlite3.capi.sqlite3_compileoption_used('ENABLE_FTS5');
    if (missing) throw new Error('the SQLite WebAssembly build has no FTS5');
  }
  return sqlite3;
}

// A store name is 1 to 64 characters: a to z, 0 to 9, `-` and `_`, with a letter or digit first.
export function checkName(name) {
  if (typeof name !== 'string' || !NAME.test(name)) throw new Error('a store name is 1 to 64 characters of a-z, 0-9, - and _');
}

async function pool(name) {
  checkName(name);
  if (sqlite3 === null) throw new Error('load the SQLite WebAssembly build first');
  let p = pools.get(name);
  if (!p) {
    p = await sqlite3.installOpfsSAHPoolVfs({ name: `aavanam-${name}`, directory: `/${ROOT}/${name}`, clearOnInit: false });
    pools.set(name, p);
  } else if (p.isPaused()) await p.unpauseVfs();
  return p;
}

// The file of a device store and the file of a user store. A named store has one of them (USR-ISO-3).
export const DEVICE_FILE = '/device.sqlite';
export const USER_FILE = '/user.sqlite';

// Open the file of a named store. A named store with the other file is an error, and it does not change. A second open of the same store in a second tab fails, because the
// VFS has exclusive access to its files.
export async function open(name, file = DEVICE_FILE) {
  const p = await pool(name);
  const other = file === DEVICE_FILE ? USER_FILE : DEVICE_FILE;
  if (p.getFileNames().includes(other)) {
    p.pauseVfs(); // it releases the OPFS handles
    throw new Error(`the store ${name} has a different role`);
  }
  const db = new p.OpfsSAHPoolDb(file);
  db.exec('PRAGMA secure_delete = ON'); // a deleted row leaves no bytes in a free page
  return new WasmConnection(db);
}

// Close a store or a connection, and release the OPFS handles of the store.
export async function close(name, open) {
  await open.close();
  const p = pools.get(name);
  if (p && !p.isPaused()) p.pauseVfs();
}

// Remove a named store with each of its files. The caller closed its connection first.
export async function remove(name) {
  const p = await pool(name);
  await p.removeVfs();
  pools.delete(name);
  const root = await navigator.storage.getDirectory();
  try {
    const parent = await root.getDirectoryHandle(ROOT);
    await parent.removeEntry(name, { recursive: true });
  } catch (e) {
    if (e.name !== 'NotFoundError') throw e;
  }
}

// The names of the stores in the origin.
export async function list() {
  const root = await navigator.storage.getDirectory();
  const out = [];
  try {
    const parent = await root.getDirectoryHandle(ROOT);
    for await (const [entry, handle] of parent.entries()) if (handle.kind === 'directory') out.push(entry);
  } catch (e) {
    if (e.name !== 'NotFoundError') throw e;
  }
  return out.sort();
}
