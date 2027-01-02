// A conformance driver of the reader logic in Node.js, with node:sqlite in memory. It is for fast local runs
// only. The browser run (browser_driver.mjs) is the check of the reader on the SQLite WebAssembly build.
//
//   AAVANAM_WRITER=reference AAVANAM_DEVICE_BIN="node reference/browser/test/node_driver.mjs" \
//     python3 -B conformance/runner.py --adapter backend_adapter:BackendAdapter --expect reference/browser/passing.txt

import { DatabaseSync } from 'node:sqlite';
import readline from 'node:readline';
import { NodeConnection } from '../src/db.mjs';
import { Handler } from './handler.mjs';

const handler = new Handler(() => new NodeConnection(new DatabaseSync(':memory:')), undefined,
  process.env.AAVANAM_USER_FORM === 'sealed');
await handler.renew();
const write = (value) => process.stdout.write(JSON.stringify(value) + '\n');
write({ ready: true });
for await (const line of readline.createInterface({ input: process.stdin })) {
  if (!line.trim()) continue;
  try {
    write(await handler.handle(line));
  } catch (e) {
    process.stderr.write(`${e.stack}\n`);
    write({ error: String(e.message) });
  }
}
