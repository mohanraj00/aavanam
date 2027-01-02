// Run the test of the named stores in headless Chrome (test/stores_page.mjs), and look for the content of a sealed user
// store in each file of the browser profile. Exit 1 if a check fails.
//
//   AAVANAM_SQLITE_DIR=<folder> node reference/browser/test/stores.mjs

import { readdirSync, readFileSync } from 'node:fs';
import path from 'node:path';
import { start } from './chrome.mjs';

// The number of files of the profile that have one of the values.
function holders(profile, ...wanted) {
  return readdirSync(profile, { recursive: true, withFileTypes: true }).filter((entry) => {
    if (!entry.isFile()) return false;
    try {
      const content = readFileSync(path.join(entry.parentPath, entry.name));
      return wanted.some((w) => content.includes(w));
    } catch {
      return false; // Chrome removed the file
    }
  }).length;
}

const forms = (text) => [text, btoa(text)]; // as it is and in base64

const browser = await start();
let failed = false;
try {
  const checks = await browser.evaluate('window.storesTest()');
  const check = (name, good) => checks.push({ name, good });
  const { texts, statuses } = await browser.evaluate('window.profileTest()');
  check('a commit of a plain store and of a sealed store, and a restore of a backup', statuses.join() === 'ok,ok,ok,ok');
  check('the profile has the content of a plain store', holders(browser.profile, ...forms(texts.plain)) > 0); // the search works
  check('the profile does not have the content of a sealed store', holders(browser.profile, ...forms(texts.sealed)) === 0);
  check('the profile does not have the key of a backup', holders(browser.profile, texts.key, Buffer.from(texts.key, 'base64')) === 0);
  check('an erase in the two stores', (await browser.evaluate('window.profileErase()')).join() === 'ok,ok');
  check('the profile does not have the content of a sealed store after an erase', holders(browser.profile, ...forms(texts.sealed)) === 0);
  for (const c of checks) console.log(`${c.good ? 'ok  ' : 'FAIL'} ${c.name}`);
  failed = checks.some((c) => !c.good);
} catch (e) {
  console.log(`FAIL ${e.message}`);
  failed = true;
} finally {
  await browser.close();
}
process.exit(failed ? 1 : 0);
