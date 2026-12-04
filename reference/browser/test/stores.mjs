// Run the test of the named stores in headless Chrome (test/stores_page.mjs). Exit 1 if a check fails.
//
//   AAVANAM_SQLITE_DIR=<folder> node reference/browser/test/stores.mjs

import { start } from './chrome.mjs';

const browser = await start();
let failed = false;
try {
  const checks = await browser.evaluate('window.storesTest()');
  for (const c of checks) console.log(`${c.good ? 'ok  ' : 'FAIL'} ${c.name}`);
} catch (e) {
  console.log(`FAIL ${e.message}`);
  failed = true;
} finally {
  await browser.close();
}
process.exit(failed ? 1 : 0);
