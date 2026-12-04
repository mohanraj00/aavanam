// The size and speed bench of the browser reader and the Go device reader on one bundle (README.md of this folder).
// It sends the same lines of the conformance protocol to each driver and measures the time of each reply. It
// measures the size of the browser store with the same store logic on a node:sqlite file.
//
//   AAVANAM_SQLITE_DIR=<folder> node reference/browser/bench/bench.mjs <bundle.json> <Go aavanam-device binary>

import { spawn } from 'node:child_process';
import { mkdtempSync, readFileSync, readdirSync, rmSync, statSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import readline from 'node:readline';
import { DatabaseSync } from 'node:sqlite';
import { fileURLToPath } from 'node:url';
import { NodeConnection } from '../src/db.mjs';
import { Store } from '../src/index.mjs';

const HERE = path.dirname(fileURLToPath(import.meta.url));
const [bundleFile, goDriver] = process.argv.slice(2);
if (!bundleFile || !goDriver) {
  console.error('usage: node bench.mjs <bundle.json> <Go aavanam-device binary>');
  process.exit(2);
}
const { bundle, snapshot, doc } = JSON.parse(readFileSync(bundleFile, 'utf8'));
const REPEATS = 25;

// One driver process. `send` gives the reply and the time in ms from the write of the line to the reply.
async function driver(command, args) {
  const child = spawn(command, args, { stdio: ['pipe', 'pipe', 'inherit'] });
  const lines = readline.createInterface({ input: child.stdout })[Symbol.asyncIterator]();
  const next = async () => JSON.parse((await lines.next()).value);
  if ((await next()).ready !== true) throw new Error(`${command}: no ready line`);
  return {
    async send(value) {
      const start = performance.now();
      child.stdin.write(JSON.stringify(value) + '\n');
      const reply = await next();
      const ms = performance.now() - start;
      if (reply.error || (reply.result && !['ok', 'partial'].includes(reply.result.status))) throw new Error(`${value.op ?? value.cmd}: ${reply.error ?? reply.result.status} ${JSON.stringify(reply.result?.reasons ?? [])}`);
      return [reply, ms];
    },
    async close() {
      child.stdin.end();
      await new Promise((resolve) => child.on('exit', resolve));
    },
  };
}

const median = (values) => [...values].sort((a, b) => a - b)[Math.floor(values.length / 2)];
const call = (op, request) => ({ cmd: 'call', store: 'device', op, request });

// The times of one driver: the import of the bundle into an empty store, and the median of REPEATS reads.
async function measure(d) {
  const times = {};
  const imports = [];
  for (let i = 0; i < 3; i++) {
    await d.send({ cmd: 'reset' });
    imports.push((await d.send(call('import', { bundle })))[1]);
  }
  times.import_ms = median(imports);
  const [opened, openMs] = await d.send(call('open_context', { roots: [snapshot] }));
  times.open_context_ms = openMs;
  const context = opened.result.context;
  const reads = {
    active_set_ms: call('active_set', {}),
    get_ms: call('get', { context, refs: [doc] }),
    list_items_ms: call('list_items', { context, limit: 100 }),
    search_text_ms: call('search_text', { context, query: 'amber harbor', limit: 100 }),
  };
  for (const [name, line] of Object.entries(reads)) {
    const all = [];
    for (let i = 0; i < REPEATS; i++) all.push((await d.send(line))[1]);
    times[name] = median(all);
  }
  const [found] = await d.send(reads.search_text_ms);
  times.search_text_items = found.result.items.length;
  return times;
}

const round = (value) => (typeof value === 'number' ? Math.round(value * 10) / 10 : value);
const roundAll = (o) => Object.fromEntries(Object.entries(o).map(([k, v]) => [k, round(v)]));
// The size of the SQLite files of a folder, after a checkpoint moves the write-ahead log into each file.
function sizeOf(dir) {
  const files = readdirSync(dir).filter((f) => f.endsWith('.sqlite'));
  for (const f of files) {
    const db = new DatabaseSync(path.join(dir, f));
    db.exec('PRAGMA wal_checkpoint(TRUNCATE)');
    db.close();
  }
  return files.reduce((sum, f) => sum + statSync(path.join(dir, f)).size, 0);
}

// The Go device reader: the two SQLite files of DEV-LAY-1 in a folder of this run.
const goDir = mkdtempSync(path.join(tmpdir(), 'aavanam-bench-go-'));
const go = await driver(goDriver, ['-dir', goDir]);
const goTimes = await measure(go);
await go.close();
const goBytes = sizeOf(goDir);
rmSync(goDir, { recursive: true, force: true });

// The browser reader in headless Chrome, with its store on OPFS.
const browser = await driver(process.execPath, [path.join(HERE, '../test/browser_driver.mjs')]);
const browserTimes = await measure(browser);
await browser.close();

// The size of the browser store: the same store logic and schema on a SQLite file of node:sqlite.
const nodeDir = mkdtempSync(path.join(tmpdir(), 'aavanam-bench-node-'));
const file = path.join(nodeDir, 'store.sqlite');
const store = new Store(new NodeConnection(new DatabaseSync(file)));
const imported = store.call('import', { bundle });
if (imported.status !== 'ok') throw new Error(`import: ${imported.status}`);
store.close();
const browserBytes = sizeOf(nodeDir);
rmSync(nodeDir, { recursive: true, force: true });

console.log(JSON.stringify({
  bundle_bytes: statSync(bundleFile).size,
  descriptors: Object.keys(bundle.descriptors).length,
  payloads: Object.keys(bundle.payloads).length,
  go: { ...roundAll(goTimes), store_bytes: goBytes },
  browser: { ...roundAll(browserTimes), store_bytes: browserBytes },
}, null, 2));
