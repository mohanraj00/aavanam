// The conformance driver of the browser reader: the line protocol of conformance/README.md on stdin and stdout.
// Each command goes to the test page in headless Chrome, and a Worker runs it on the SQLite WebAssembly build
// with the OPFS of the page origin.
//
//   AAVANAM_SQLITE_DIR=<folder> AAVANAM_WRITER=reference \
//   AAVANAM_DEVICE_BIN="node reference/browser/test/browser_driver.mjs" \
//     python3 -B conformance/runner.py --adapter backend_adapter:BackendAdapter --expect reference/browser/passing.txt

import readline from 'node:readline';
import { start } from './chrome.mjs';

const write = (value) => process.stdout.write(JSON.stringify(value) + '\n');
const browser = await start();
if (process.env.AAVANAM_USER_FORM === 'sealed') await browser.evaluate('window.sealed = true');
process.on('exit', () => browser.close());
write({ ready: true });
for await (const line of readline.createInterface({ input: process.stdin })) {
  if (!line.trim()) continue;
  try {
    process.stdout.write(await browser.evaluate(`window.handle(${JSON.stringify(line)})`) + '\n');
  } catch (e) {
    process.stderr.write(`${e.stack}\n`);
    write({ error: String(e.message) });
  }
}
await browser.close();
