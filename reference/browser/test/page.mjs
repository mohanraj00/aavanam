// The test page. `window.handle(line)` sends one line of the driver protocol to the driver Worker and gives
// the reply line. `window.storesTest()` runs the test of the named stores through the public Reader API.
// `window.sealed = true` before the first line gives the user store of the driver the sealed form.
// `window.profileTest()` and `window.profileErase()` are the two steps of the test of the browser profile.
// The page starts the driver Worker at the first line only, so the two tests do not share a store.

import { Reader } from '../src/reader.mjs';
import { profileTest, storesTest } from './stores_page.mjs';

const SQLITE = '/sqlite/jswasm/sqlite3.mjs';
let driver = null;
let next = 1;
const waiting = new Map();

function send(message) {
  return new Promise((resolve) => {
    const id = next++;
    waiting.set(id, resolve);
    driver.postMessage({ id, ...message });
  });
}

async function start() {
  driver = new Worker(new URL('./driver_worker.mjs', import.meta.url), { type: 'module' });
  driver.onmessage = (event) => {
    const w = waiting.get(event.data.id);
    waiting.delete(event.data.id);
    w(event.data.reply);
  };
  const started = await send({ start: new URL(SQLITE, location.href).href, sealed: window.sealed === true });
  if (started !== 'ready') throw new Error(started);
}

let starting = null;
window.handle = async (line) => {
  starting ??= start();
  await starting;
  return send({ line });
};
window.storesTest = () => storesTest(() => Reader.start({ sqlite: SQLITE }));
window.profileTest = async () => {
  const test = await profileTest(() => Reader.start({ sqlite: SQLITE }));
  window.profileErase = test.erase;
  return { texts: test.texts, statuses: test.statuses };
};
window.ready = true;
