// The test of the named stores, in the page: two stores in one origin, the removal of one, and a check that
// the other store is complete and that no file of the removed store stays in OPFS.

import { canonical, digest, revision } from '../src/jsontext.mjs';

const BASE = 'aavanam/base/v1';
const utf8 = new TextEncoder();
const b64 = (bytes) => btoa(String.fromCharCode(...bytes));

// A neutral synthetic bundle: one snapshot, one unit, one binding set and one text artifact.
function bundle(collection, text) {
  const bytes = utf8.encode(text);
  const artifact = { descriptor_profile: BASE, kind: 'artifact', artifact_type: 'note',
    payload: { digest: digest(bytes), media_type: 'text/plain', size: bytes.length } };
  const bindings = { descriptor_profile: BASE, kind: 'binding-set', bindings: { note: revision(artifact) } };
  const unit = { descriptor_profile: BASE, kind: 'knowledge-unit', binding_set: revision(bindings) };
  const snapshot = { descriptor_profile: BASE, kind: 'snapshot', collection, units: [revision(unit)] };
  const all = [artifact, bindings, unit, snapshot];
  return {
    root: revision(snapshot),
    refs: all.map(revision),
    request: { bundle: { format: 'aavanam-bundle/v1', roots: [revision(snapshot)], descriptors: all.map(canonical),
      payloads: { [digest(bytes)]: b64(bytes) } } },
  };
}

async function files(dir, prefix = '') {
  const out = [];
  for await (const [name, handle] of dir.entries()) {
    if (handle.kind === 'directory') out.push(...await files(handle, `${prefix}${name}/`));
    else out.push([prefix + name, handle]);
  }
  return out;
}

async function paths(dir, prefix = '') {
  const out = [];
  for await (const [name, handle] of dir.entries()) {
    out.push(prefix + name);
    if (handle.kind === 'directory') out.push(...await paths(handle, `${prefix}${name}/`));
  }
  return out;
}

// Write one text to a plain store and one text to a sealed store, restore a backup of the sealed store into a second sealed
// store, and later erase the two texts. test/stores.mjs looks for the texts and for the key of the backup in each file of the browser profile. Each text is random, so no cache of a script has it.
export async function profileTest(startReader) {
  const reader = await startReader();
  const profiles = ['aavanam/user-store/v1'];
  const texts = { plain: '', sealed: '' };
  const commit = async (name, request, writes, erases) => {
    const { grant } = await reader.call(name, 'user_acquire', { life: 60 });
    const out = await reader.call(name, 'user_commit', { grant, request, intent: 'none', type: 't', decision: '', sources: [], writes, erases });
    await reader.call(name, 'user_release', { grant });
    return out.status;
  };
  const statuses = [];
  for (const name of Object.keys(texts)) {
    texts[name] = [...crypto.getRandomValues(new Uint8Array(16))].map((b) => b.toString(16).padStart(2, '0')).join('');
    await reader.open(name, name === 'sealed' ? { profiles, key: crypto.getRandomValues(new Uint8Array(32)) } : { profiles });
    statuses.push(await commit(name, 'r1', [{ key: 'k', expected: 0, type: 't', value: btoa(texts[name]), sources: [] }], []));
  }
  const key = b64(crypto.getRandomValues(new Uint8Array(32)));
  const exported = await reader.call('sealed', 'user_export', { key });
  await reader.open('copy', { profiles, key: crypto.getRandomValues(new Uint8Array(32)) });
  const restored = await reader.call('copy', 'user_restore', { key, file: exported.items[0].file, expected_store_id: exported.store_id, erase_list: [], newest_generation: 0 });
  statuses.push(exported.status, restored.status);
  return {
    texts: { ...texts, key },
    statuses,
    async erase() {
      const out = [];
      for (const name of Object.keys(texts)) out.push(await commit(name, 'r2', [], [{ key: 'k', expected: 1 }]));
      reader.terminate();
      return out;
    },
  };
}

export async function storesTest(startReader) {
  const checks = [];
  const check = (name, good, detail = '') => {
    checks.push({ name, good: Boolean(good), detail });
    if (!good) throw new Error(`${name}: ${detail}`);
  };
  let reader = await startReader();
  for (const name of await reader.list()) await reader.remove(name);
  const a = bundle('catalog', 'The river path ends at the old mill.');
  const b = bundle('catalog', 'The lake path ends at the boat house.');
  await reader.open('person-a');
  await reader.open('person-b');
  for (const [name, x] of [['person-a', a], ['person-b', b]]) {
    const out = await reader.call(name, 'import', x.request);
    check(`import into ${name}`, out.status === 'ok' && out.items.length === 4, JSON.stringify(out.reasons));
  }
  check('two stores in the origin', JSON.stringify(await reader.list()) === '["person-a","person-b"]');
  const before = (await paths(await navigator.storage.getDirectory())).filter((p) => p.includes('person-b'));
  check('the store person-b has files', before.length > 0, before.join(', '));

  await reader.remove('person-b');
  check('one store after the removal', JSON.stringify(await reader.list()) === '["person-a"]');
  const left = (await paths(await navigator.storage.getDirectory())).filter((p) => p.includes('person-b'));
  check('no file of person-b stays', left.length === 0, left.join(', '));

  // The other store is complete, also after a close and a new Worker.
  await reader.close('person-a');
  reader.terminate();
  reader = await startReader();
  await reader.open('person-a');
  const opened = await reader.call('person-a', 'open_context', { roots: [a.root] });
  check('open a context on person-a', opened.status === 'ok', JSON.stringify(opened.reasons));
  const got = await reader.call('person-a', 'get', { context: opened.context, refs: a.refs });
  check('each object of person-a is there', got.status === 'ok' && got.items.length === 4, JSON.stringify(got.reasons));
  const found = await reader.call('person-a', 'search_text', { context: opened.context, query: 'river' });
  check('person-a finds "river"', found.status === 'ok' && found.items.length === 1, JSON.stringify(found));
  const none = await reader.call('person-a', 'search_text', { context: opened.context, query: 'lake' });
  check('person-a does not find "lake"', none.status === 'ok' && none.items.length === 0, JSON.stringify(none));
  // A request that is not a JSON value gives an envelope, after the check of the operation (STS-MAL-1, STS-MAL-5).
  const bad = await reader.call('person-a', 'read', '{');
  check('a malformed JSON text gives malformed_json', bad.status === 'failed' &&
    bad.reasons.length === 1 && bad.reasons[0].code === 'malformed_json', JSON.stringify(bad));
  const unknown = await reader.call('person-a', 'no_such_operation', '{');
  check('an unknown operation gives unsupported_operation', unknown.status === 'unsupported' &&
    unknown.reasons[0].code === 'unsupported_operation', JSON.stringify(unknown));
  const writes = await reader.call('person-a', 'put', '{');
  check('a write gives read_only_store', writes.status === 'unsupported' &&
    writes.reasons[0].code === 'read_only_store', JSON.stringify(writes));

  // A user store (document 28) next to the device store of the same origin.
  const profiles = ['aavanam/user-store/v1'];
  await reader.open('user-a', { profiles });
  const { grant } = await reader.call('user-a', 'user_acquire', { life: 600 });
  const text = 'a synthetic value that the erase removes';
  const commit = (request, key, writes, erases) => reader.call('user-a', 'user_commit', { grant: key, request, intent: 'none',
    type: 'sample/decision/v1', decision: '', sources: [], writes, erases });
  const entry = (key, value) => ({ key, expected: 0, type: 'sample/text/v1', value: b64(utf8.encode(value)), sources: [] });
  const keys = ['a', 'a\0', 'a\0b', 'b', '\uffee', '\u{1f600}'];
  const wrote = await commit('r1', grant, [...keys].reverse().map((k) => entry(k, k === 'b' ? text : '')), []);
  check('a commit of 6 records', wrote.status === 'ok' && wrote.sequence === 1, JSON.stringify(wrote));
  await reader.close('user-a');
  reader.terminate();
  reader = await startReader();
  let refused = '';
  await reader.open('user-a').catch((e) => { refused = e.message; });
  check('a user store does not open as a device store', refused.includes('different role'), refused);
  refused = '';
  await reader.close('person-a').catch(() => {});
  await reader.open('person-a', { profiles }).catch((e) => { refused = e.message; });
  check('a device store does not open as a user store', refused.includes('different role'), refused);
  await reader.open('person-a');
  const both = await reader.call('person-a', 'user_info', {});
  check('a device store has no user operation', both.reasons[0].code === 'unsupported_operation', JSON.stringify(both));
  await reader.open('user-a', { profiles });
  const listed = await reader.call('user-a', 'user_list', {});
  check('the records stay after a new Worker, in the order of the bytes', listed.store_id === wrote.store_id
    && JSON.stringify(listed.items.map((i) => i.key)) === JSON.stringify(keys) && listed.items[3].value === b64(utf8.encode(text)), JSON.stringify(listed));
  const prefixed = await reader.call('user-a', 'user_list', { prefix: 'a\0' });
  check('a prefix with a NUL character', JSON.stringify(prefixed.items.map((i) => i.key)) === JSON.stringify(keys.slice(1, 3)), JSON.stringify(prefixed));
  const erased = await commit('r2', grant, [], [{ key: 'b', expected: 1 }]);
  check('an erase with the grant from before the close', erased.status === 'ok', JSON.stringify(erased));
  await reader.close('user-a');
  const holds = [];
  for (const [path, file] of await files(await navigator.storage.getDirectory())) {
    if (path.includes('user-a/') && new TextDecoder('latin1').decode(await (await file.getFile()).arrayBuffer()).includes(text)) holds.push(path);
  }
  check('no file of the user store has the erased value', holds.length === 0, holds.join(', '));
  await reader.remove('user-a');

  // The sealed form of a user store (USR-SEA-1 to USR-SEA-9)
  const key = crypto.getRandomValues(new Uint8Array(32));
  const other = crypto.getRandomValues(new Uint8Array(32));
  const refusal = (promise) => promise.then(() => 'no error', (e) => e.name);
  const refusals = async (title, promises) => {
    const names = await Promise.all(promises);
    check(title, names.every((n) => n === 'KeyRefused'), names.join(', '));
  };
  await refusals('a bad key, or a key of a device store, gives a refusal', [refusal(reader.open('user-s', { profiles, key: undefined })),
    refusal(reader.open('user-s', { profiles, key: new Uint8Array(16) })), refusal(reader.open('user-s', { key }))]);
  check('a refused key makes no store', !(await reader.list()).includes('user-s'));
  await reader.open('user-s', { profiles, key });
  const sealedCall = (operation, request) => reader.call('user-s', operation, request);
  const owner = (await sealedCall('user_acquire', { life: 600 })).grant;
  const sealedCommit = (request, writes, erases) => sealedCall('user_commit', { grant: owner, request, intent: 'none',
    type: 'sample/decision/v1', decision: b64(utf8.encode(text)), sources: [], writes, erases });
  check('a commit of a sealed store', (await sealedCommit('r1', [entry('k1', text)], [])).status === 'ok');
  // The close waits for the calls before it, and a call after it fails.
  const during = sealedCommit('r2', [entry('k2', text)], []);
  const closing = reader.close('user-s');
  const late = sealedCall('user_info', {}).then(() => 'a result', () => 'an error');
  check('a close during an operation', (await during).status === 'ok' && await closing && await late === 'an error');
  const contents = async () => {
    const out = [];
    for (const [path, file] of await files(await navigator.storage.getDirectory())) {
      if (path.includes('user-s/')) out.push(new TextDecoder('latin1').decode(await (await file.getFile()).arrayBuffer()));
    }
    return out.join('');
  };
  // The sealed value is after the key, the state and the marker of the type in the record of SQLite.
  const before1 = await contents();
  const at = before1.indexOf('k1livesealed');
  const sealedBytes = before1.slice(at + 12, at + 12 + 28 + 4 + 14 + text.length);
  const has = (all) => [text, b64(utf8.encode(text)), 'sample/'].filter((t) => all.includes(t));
  check('a sealed store has no plain content in its files', at >= 0 && has(before1).length === 0, has(before1).join(', '));
  await refusals('no key and a wrong key give a refusal', [await refusal(reader.open('user-s', { profiles })),
    await refusal(reader.open('user-s', { profiles, key: other }))]);
  check('a refused open does not change the files', await contents() === before1);
  reader.terminate();
  reader = await startReader();
  await reader.open('person-a');
  await reader.open('user-s', { profiles, key });
  const values = await sealedCall('user_list', {});
  check('the correct key gives the content in a new Worker', JSON.stringify(values.items.map((i) => i.value))
    === JSON.stringify([text, text].map((t) => b64(utf8.encode(t)))), JSON.stringify(values));
  const removed = await sealedCommit('r3', [], [{ key: 'k1', expected: 1 }]);
  check('an erase of a sealed store', removed.status === 'ok' && removed.cleanup === 'complete', JSON.stringify(removed));
  await refusals('a change to a bad key gives a refusal', [refusal(reader.changeKey('user-s', new Uint8Array(1))), refusal(reader.changeKey('person-a', other))]);
  await reader.changeKey('user-s', other);
  await reader.close('user-s');
  const after = await contents();
  check('no file has the sealed bytes after the erase', sealedBytes.length > 60
    && !sealedBytes.match(/[^]{12}/g).some((part) => after.includes(part)) && has(after).length === 0);
  await refusals('the earlier key does not open the store', [refusal(reader.open('user-s', { profiles, key }))]);
  await reader.open('user-s', { profiles, key: other });
  check('the new key opens the store', (await sealedCall('user_get', { reads: [{ key: 'k2' }] })).status === 'ok');
  await reader.open('user-p', { profiles });
  await reader.close('user-p');
  await refusals('a plain store refuses a key', [refusal(reader.open('user-p', { profiles, key }))]);
  await reader.remove('user-p');

  // A backup and the move of the writer (USR-BAK-14, USR-WRT-7)
  const backupKey = b64(crypto.getRandomValues(new Uint8Array(32)));
  const exported = await sealedCall('user_export', { key: backupKey });
  check('an export of a sealed store', exported.status === 'ok' && exported.items.length === 1, JSON.stringify(exported.reasons));
  const inputs = { file: exported.items[0].file, expected_store_id: exported.store_id, erase_list: [], newest_generation: 0 };
  await reader.open('user-r', { profiles, key });
  const wrongKey = await reader.call('user-r', 'user_restore', { key: b64(other), ...inputs });
  check('a restore with a different key gives a refusal', wrongKey.reasons[0]?.code === 'backup_refused', JSON.stringify(wrongKey));
  const restored = await reader.call('user-r', 'user_restore', { key: backupKey, ...inputs });
  check('a restore into a new sealed store', restored.status === 'ok' && restored.store_id === exported.store_id
    && restored.generation.number === exported.generation.number + 1, JSON.stringify(restored));
  const moved = await sealedCall('user_supersede', { store_id: restored.store_id, generation: restored.generation });
  check('the first store gets the newer generation', moved.status === 'ok' && moved.superseded_by.id === restored.generation.id, JSON.stringify(moved));
  const lists = [await sealedCall('user_list', {}), await reader.call('user-r', 'user_list', {})].map((l) => JSON.stringify(l.items));
  reader.terminate();
  reader = await startReader();
  await reader.open('person-a');
  await reader.open('user-s', { profiles, key: other });
  await reader.open('user-r', { profiles, key });
  const again = JSON.stringify((await reader.call('user-r', 'user_list', {})).items);
  check('the restored store has each record, also in a new Worker', lists[0] === lists[1] && again === lists[0] && lists[0].includes('k2'), again);
  const superseded = await sealedCall('user_acquire', { life: 60 });
  check('the first store stays read only in a new Worker', superseded.reasons[0]?.code === 'store_superseded', JSON.stringify(superseded));
  check('the restored store has a writer', (await reader.call('user-r', 'user_acquire', { life: 60 })).status === 'ok');
  await reader.remove('user-r');
  await reader.remove('user-s');
  check('one store after the removal of the user store', JSON.stringify(await reader.list()) === '["person-a"]');

  await reader.remove('person-a');
  reader.terminate();
  return checks;
}
