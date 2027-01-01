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
  let keyed = '';
  await reader.open('user-a', { profiles, key: new Uint8Array(32) }).catch((e) => { keyed = e.message; });
  check('a key gives a refusal and no store', keyed.includes('with a key') && !(await reader.list()).includes('user-a'), keyed);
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
  check('one store after the removal of the user store', JSON.stringify(await reader.list()) === '["person-a"]');

  await reader.remove('person-a');
  reader.terminate();
  return checks;
}
