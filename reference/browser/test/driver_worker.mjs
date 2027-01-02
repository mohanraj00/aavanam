// The Worker of the conformance driver. Each `reset` and `declare` removes the store of the last vector and
// opens a new named store on OPFS, so each vector starts with an empty device file.

import * as opfs from '../src/opfs.mjs';
import { Handler } from './handler.mjs';

let handler = null;
let count = 0;
let current = null;

async function openNext() {
  current = `conformance-${++count}`;
  return opfs.open(current);
}

async function drop(connection) {
  connection.close();
  await opfs.remove(current);
}

let queue = Promise.resolve();
self.onmessage = (event) => {
  const { id, start, sealed, line } = event.data;
  queue = queue.then(async () => {
    let reply;
    try {
      if (start) {
        await opfs.load(start);
        for (const name of await opfs.list()) await opfs.remove(name); // the stores of an earlier run
        handler = new Handler(openNext, drop, sealed);
        await handler.renew();
        reply = 'ready';
      } else {
        reply = JSON.stringify(await handler.handle(line));
      }
    } catch (e) {
      reply = start ? String(e && e.stack ? e.stack : e) : JSON.stringify({ error: String(e && e.message ? e.message : e) });
    }
    self.postMessage({ id, reply });
  });
};
