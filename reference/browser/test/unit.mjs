// Unit tests: SHA-256 against node:crypto, the JSON form checks, the kind
// table against the table of the Python reference store, and the Ed25519 checks with each case of
// conformance/signature-cases.json. Exit 1 if a test fails.
//
//   node reference/browser/test/unit.mjs

import { execFileSync } from 'node:child_process';
import fs, { readFileSync } from 'node:fs';
import os from 'node:os';
import { DatabaseSync } from 'node:sqlite';
import crypto from 'node:crypto';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { sha256, sha256Chunks } from '../src/sha.mjs';
import { canonical, digest, isIjson, parse, revision } from '../src/jsontext.mjs';
import { failList, TEXT_V2, words } from '../src/common.mjs';
import { isSeparator, RANGES } from '../src/separators.mjs';
import { BASE_PROFILE, COMMON, HASHED_TERMS, INDEX_PROFILE, KINDS, LAYER_PROFILE, SIGNED_PROFILE, SUPPLIED_VECTORS } from '../src/kinds.mjs';
import { cpCompare } from '../src/descriptors.mjs';
import { Unchecked, validPublicKey, verify } from '../src/ed25519.mjs';
import { isPublicKey, signaturePasses } from '../src/signed.mjs';
import { Pending } from '../src/common.mjs';
import { NodeConnection } from '../src/db.mjs';
import { Store, UserStore } from '../src/index.mjs';
import { USER_REASONS } from '../src/userform.mjs';
import { KeyRefused, Seal, sealAad, wrapAad } from '../src/userseal.mjs';
import { BACKUP_LIMIT, checked, closeFile, openFile } from '../src/userbackup.mjs';
import { indexText } from '../src/reads.mjs';
import { stepPayloads } from '../src/store.mjs';
import { rawForm } from '../src/imports.mjs';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../..');
let failed = 0;
let checks = 0;
const check = (name, good) => {
  checks++;
  if (!good) {
    failed++;
    console.log(`FAIL ${name}`);
  }
};
const hex = (b) => Buffer.from(b).toString('hex');

// The test vectors of FIPS 180-4 (the examples of NIST CSRC): the empty input, "abc" and the 448-bit message.
const known = [
  ['', 'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855'],
  ['abc', 'ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad'],
  ['abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq', '248d6a61d20638b8e5c026930c3e6039a33ce45964ff2167f6ecedd419db06c1'],
];
for (const [text, want] of known) check(`sha256 of "${text.slice(0, 8)}"`, hex(sha256(new TextEncoder().encode(text))) === want);

for (const n of [0, 1, 55, 56, 63, 64, 111, 112, 127, 128, 129, 1000, 70000]) {
  const data = crypto.randomBytes(n);
  const expected = crypto.createHash('sha256').update(data).digest('hex');
  check(`sha256 of ${n} bytes`, hex(sha256(data)) === expected);
  check(`sha256 of ${n} bytes in chunks`, hex(sha256Chunks([data.subarray(0, 17), data.subarray(17, 65), data.subarray(65)])) === expected);
}

const codes = (text) => {
  try {
    parse(text);
    return 'ok';
  } catch (e) {
    return e.codes.join(',');
  }
};
check('a duplicate key', codes('{"a":1,"a":2}') === 'duplicate_key');
// A long array is a valid value: no check spreads it into the arguments of a function.
const long = parse(JSON.stringify({ ext: { values: Array(200000).fill(0) } }));
check('a long array is I-JSON', isIjson(long));
check('a long list of reasons', failList(Array(200000).fill('field_type')).reasons.length === 200000);
check('a lone surrogate', codes('"\\ud800"') === 'non_ijson_value');
check('a noncharacter', codes('"\\ufdd0"') === 'non_ijson_value');
check('an integer outside I-JSON', codes('[9007199254740993]') === 'non_ijson_value');
check('an infinite number', codes('[1e400]') === 'non_ijson_value');
check('a byte order mark', codes('﻿{}') === 'malformed_json');
check('a trailing comma', codes('[1,]') === 'malformed_json');
check('deep nesting', codes('['.repeat(100000) + ']'.repeat(100000)) === 'ok');
check('__proto__ is a member', Object.hasOwn(parse('{"__proto__":{"x":1}}'), '__proto__'));
check('the canonical form', canonical(parse('{"b":1,"a":[1e21,0.1,-0,1.5e-7,"\\u001f"]}')) === '{"a":[1e+21,0.1,0,1.5e-7,"\\u001f"],"b":1}');
check('the key order is by UTF-16 code unit', canonical(parse('{"\\ud83d\\ude00":1,"\\ue000":2}')) === '{"😀":1,"":2}');
check('the sort order is by code point', cpCompare('', '😀') < 0);

const python = execFileSync('python3', ['-B', '-c', `import json,sys; sys.path.insert(0, 'src'); from aavanam import kinds as k
print(json.dumps({'common': {f: [t, c, list(g)] for f, (t, c, g) in k.COMMON.items()},
                  'kinds': {n: {f: [t, c, list(g)] for f, (t, c, g) in v.items()} for n, v in k.KINDS.items()}}))`], { cwd: ROOT });
const table = JSON.parse(python);
check('the common fields agree with the Python table', JSON.stringify(table.common) === JSON.stringify(COMMON));
check('the kind table agrees with the Python table', JSON.stringify(table.kinds) === JSON.stringify(KINDS));

// A check of SGN-SIG-2 can need a step of the Web Crypto API first (Store.prototype.callChecked).
async function settled(run) {
  for (;;) {
    try {
      return run();
    } catch (e) {
      if (!(e instanceof Unchecked)) throw e;
      await e.resolve();
    }
  }
}

const cases = JSON.parse(readFileSync(path.join(ROOT, 'conformance/signature-cases.json'), 'utf8'));
const bytes = (text) => Uint8Array.from(Buffer.from(text, 'hex'));
for (const c of cases.keys) check(`key: ${c.name}`, isPublicKey(c.public_key) === c.valid);
for (const c of cases.raw) {
  const got = await settled(() => verify(bytes(c.public_key), bytes(c.message), bytes(c.signature)));
  check(`raw: ${c.name}`, got === c.passes);
}
for (const c of cases.documents) {
  const document = parse(JSON.stringify(c.document));
  check(`document: ${c.name}`, (await settled(() => signaturePasses(document, c.public_key))) === c.passes);
}
check('the identity point is not a valid public key', !validPublicKey(Uint8Array.from([1, ...Array(31).fill(0)])));
check('a short key is not valid', !validPublicKey(new Uint8Array(31)));
for (let k = 0; k < 4; k++) {
  const { publicKey, privateKey } = crypto.generateKeyPairSync('ed25519');
  const key = Uint8Array.from(publicKey.export({ format: 'der', type: 'spki' }).subarray(12));
  const message = Uint8Array.from(crypto.randomBytes(40 + k));
  const signature = Uint8Array.from(crypto.sign(null, message, privateKey));
  check('a key of node:crypto is valid', validPublicKey(key));
  check('a signature of node:crypto passes', await settled(() => verify(key, message, signature)));
  const other = Uint8Array.from(message);
  other[0] ^= 1;
  check('a signature of other bytes fails', !(await settled(() => verify(key, other, signature))));
  const high = Uint8Array.from(signature);
  high[63] |= 0xf0; // S is more than L
  check('a signature with a high S fails', !verify(key, message, high));
}

// callChecked stops a call that always needs one more step.
class Looping extends Store {
  call() {
    this.runs = (this.runs ?? 0) + 1;
    throw new (class extends Pending {
      async resolve() {}
    })();
  }
}
const looping = new Looping(new NodeConnection(new DatabaseSync(':memory:')));
const stopped = await looping.callChecked('get', {});
check('callChecked stops after four runs', looping.runs === 4 && stopped.status === 'failed' && stopped.reasons[0].code === 'storage_error');

// gc_collect removes the bytes that no object names, with their rows of the search_text filter (DEV-RMV-3).
const gcStore = new Store(new NodeConnection(new DatabaseSync(':memory:')));
const loose = 'sha256:' + '0'.repeat(64);
gcStore.db.run('INSERT INTO blobs (digest, data) VALUES (?, ?)', [loose, new TextEncoder().encode('river bank')]);
indexText(gcStore, loose, new TextEncoder().encode('river bank'));
const collected = gcStore.call('gc_collect', {});
const rows = (table) => gcStore.db.get(`SELECT count(*) FROM ${table}`)[0];
check('gc_collect removes loose bytes', collected.status === 'ok' && JSON.stringify(collected.payloads) === JSON.stringify([loose]));
check('gc_collect removes the text rows', rows('blobs') === 0 && rows('text_docs') === 0 && rows('text_index') === 0);
check('gc_collect refuses an absent root', gcStore.call('gc_collect', { roots: [loose] }).status === 'not_found');

// The word rule aavanam/text/v2. The list is the list of the document (CRD-TXT-12). The matches of a query of one word
// are the matches of the vectors, which the search of a device store in the conformance run does not use.
const clauses = readFileSync(path.join(ROOT, 'docs/contracts/20-content-reads-and-text-search.md'), 'utf8');
const listed = clauses.slice(clauses.indexOf('**CRD-TXT-12.**')).split('```text\n')[1].split('```')[0];
check('the separator list is the list of CRD-TXT-12', listed.trim() === RANGES.trim());
check('the ends of a range are separators', isSeparator(0x80) && isSeparator(0xa9) && !isSeparator(0xaa) && isSeparator(0xe0001) && !isSeparator(0x10ffff));
const reads = path.join(ROOT, 'conformance/vectors/reads');
let searches = 0;
for (const file of fs.readdirSync(reads).filter((f) => f.startsWith('search-rule-') && f.endsWith('.json'))) {
  const vector = JSON.parse(readFileSync(path.join(reads, file), 'utf8'));
  const payload = vector.payloads.d5;
  if (!payload) continue;
  const bytes = new Uint8Array(Buffer.from(payload.text ?? payload.base64, payload.text === undefined ? 'base64' : 'utf8'));
  for (const { operation, request, expect } of vector.steps) {
    if (operation !== 'search_text' || request.word_rule !== TEXT_V2 || expect.status !== 'ok') continue;
    const query = words(new TextEncoder().encode(request.query), TEXT_V2).map((w) => w[2]);
    const found = words(bytes, TEXT_V2);
    const got = found.slice(0, Math.max(0, found.length - query.length + 1))
      .map((w, i) => [w[0], found[i + query.length - 1][1], query.every((q, k) => found[i + k][2] === q)])
      .filter((m) => m[2]).map((m) => m.slice(0, 2));
    const want = expect.items.map((i) => [i.fields.selector.start, i.fields.selector.end]);
    check(`${file}: ${request.query}`, JSON.stringify(got) === JSON.stringify(want));
    searches++;
  }
}
check('the vectors have searches with aavanam/text/v2', searches > 10);

// The filter for aavanam/text/v2 uses text_index for bytes with the same words, and word_index for other bytes. A file of
// an earlier version has no row for a digest, and gc_collect removes the rows (DEV-RMV-3).
indexText(gcStore, loose, new TextEncoder().encode('river bank'));
check('the same words have one row', rows('text_index') === 1 && rows('word_docs') === 1 && rows('word_index') === 0);
gcStore.db.run('INSERT INTO blobs (digest, data) VALUES (?, ?)', [loose, new TextEncoder().encode('river bank')]);
gcStore.call('gc_collect', {});
const quoted = new TextEncoder().encode('the \u201criver\u201d');
indexText(gcStore, loose, quoted);
indexText(gcStore, loose, quoted);
check('other words have a row in each filter', rows('text_index') === 1 && rows('word_docs') === 1 && rows('word_index') === 1);
check('the filter has the word', gcStore.db.all('SELECT rowid FROM word_index WHERE word_index MATCH ?', ['"river"']).length === 1);
gcStore.db.run('INSERT INTO blobs (digest, data) VALUES (?, ?)', [loose, quoted]);
gcStore.call('gc_collect', {});
check('gc_collect removes the rows of aavanam/text/v2', rows('word_docs') === 0 && rows('word_index') === 0);

// stepPayloads computes the digest of a key one time for each batch (the Map `hashes`).
const abc = new TextEncoder().encode('abc');
const abcKey = 'sha256:' + crypto.createHash('sha256').update(abc).digest('hex');
const abcDesc = { kind: 'artifact', payload: { digest: abcKey, media_type: 'text/plain', size: 3 } };
const hashes = new Map();
const refusedWith = (run) => {
  try {
    run();
    return null;
  } catch (e) {
    return e.codes?.join(',') ?? String(e);
  }
};
check('stepPayloads passes good bytes', refusedWith(() => stepPayloads(abcDesc, () => null, () => abc, false, new Set(), hashes)) === null);
check('stepPayloads keeps the digest of the key', hashes.size === 1 && hashes.get(abcKey) === abcKey);
check('stepPayloads uses the kept digest', refusedWith(() => stepPayloads(abcDesc, () => null, () => abc, false, new Set(), new Map([[abcKey, 'sha256:x']]))) === 'digest_mismatch');

// A call in a read context reads the members of the context one time (contextOf).
const ctxStore = new Store(new NodeConnection(new DatabaseSync(':memory:')));
ctxStore.db.run('INSERT INTO contexts VALUES (?, ?, ?)', ['ctx:a', '[]', '[]']);
ctxStore.db.run('INSERT INTO context_members VALUES (?, ?)', ['ctx:a', abcKey]);
const first = ctxStore.contextOf({ context: 'ctx:a' })[1];
ctxStore.db.run('DELETE FROM context_members');
check('contextOf keeps the members of a context', first.has(abcKey) && ctxStore.contextOf({ context: 'ctx:a' })[1] === first);
ctxStore.transaction(() => ctxStore.endContexts(['ctx:a']));
check('an ended context gives context_expired', refusedWith(() => ctxStore.contextOf({ context: 'ctx:a' })) !== null && !ctxStore.contexts.has('ctx:a'));

// CTX-CHK-1 to CTX-CHK-5 and CRD-READ-6: a stored descriptor that does not agree with its reference.
{
  const made = (kind, rest) => ({ __proto__: null, descriptor_profile: BASE_PROFILE, kind, ...rest });
  const set = made('binding-set', {});
  const [one, two] = ['one', 'two'].map((n) => made('knowledge-unit', { logical_id: n, binding_set: revision(set) }));
  const root = made('snapshot', { collection: 'notes', units: [revision(one), revision(two)].sort() });
  const make = () => {
    const s = new Store(new NodeConnection(new DatabaseSync(':memory:')));
    const imported = s.call('import', { bundle: { format: 'aavanam-bundle/v1', roots: [revision(root)], payloads: {},
      descriptors: [set, one, two, root].map((v) => JSON.stringify(v)) } });
    check('the bundle for the context check imports', imported.status === 'ok');
    return [s, s.call('open_context', { roots: [revision(root)] }).context];
  };
  const code = (r) => (r.reasons.length ? r.reasons[0].code : r.status);
  const [s, context] = make();
  s.db.run('UPDATE objects SET descriptor = replace(descriptor, ?, ?) WHERE ref = ?', ['base/v1', 'base/v2', revision(two)]);
  s.cache.clear();
  check('a listing finds a damaged descriptor', code(s.call('list_items', { context })) === 'descriptor_mismatch');
  check('the outcome stays', code(s.call('list_items', { context })) === 'descriptor_mismatch' && s.checks.size === 1);
  check('a read of a different member', code(s.call('read', { context, ref: revision(one) })) === 'ok');
  check('a read of the damaged member', code(s.call('read', { context, ref: revision(two) })) === 'descriptor_mismatch');
  const many = s.call('read_many', { context, refs: [revision(one), revision(two), revision(one)] });
  check('read_many has one item for each entry', many.status === 'partial' && many.items.map(code).join() === 'ok,descriptor_mismatch,ok');
  check('the end of a context removes the outcome', s.call('close_context', { context }).status === 'ok' && s.checks.size === 0);
  const [t, open] = make();
  t.db.run('DELETE FROM objects WHERE ref = ?', [revision(two)]);
  t.cache.clear();
  check('a listing finds an absent member', code(t.call('list_items', { context: open })) === 'descriptor_mismatch');
  check('a read of an absent member', code(t.call('read', { context: open, ref: revision(two) })) === 'descriptor_mismatch');
  const [u, short] = make();
  u.db.run('DELETE FROM context_members WHERE ref = ?', [revision(two)]);
  check('a listing finds a member that the context lost', code(u.call('list_items', { context: short })) === 'descriptor_mismatch');
  const [x] = make();
  const brief = x.call('open_context', { roots: [revision(root)], life: 60 }).context;
  const agrees = x.agrees.bind(x);
  x.agrees = (...a) => { x.later += 61; return agrees(...a); };
  check('a life that ends during the check gives no outcome', code(x.call('list_items', { context: brief })) === 'context_expired' && x.checks.size === 0);
  // CRD-MANY-4 limit 3: one unit whose canonical descriptor has more than 1 MiB and less than 1.05 MiB.
  const large = made('knowledge-unit', { logical_id: 'n'.repeat(1 << 20), binding_set: revision(set) });
  const top = made('snapshot', { collection: 'notes', units: [revision(large)] });
  const w = new Store(new NodeConnection(new DatabaseSync(':memory:')));
  w.call('import', { bundle: { format: 'aavanam-bundle/v1', roots: [revision(top)], payloads: {},
    descriptors: [set, large, top].map((v) => JSON.stringify(v)) } });
  const wide = w.call('open_context', { roots: [revision(top)] }).context;
  for (const only of [true, false]) {
    const read = (count) => w.call('read_many', { context: wide, refs: Array(count).fill(revision(large)), descriptors_only: only });
    check(`15 entries are in the descriptor sum (${only})`, read(15).status === 'ok');
    const above = read(16);
    check(`16 entries are above the descriptor sum (${only})`, code(above) === 'incomplete_result' && above.items.length === 0);
  }
}

// IDX-VEC-1 to IDX-VEC-6. The vectors have two signed elements. The keys are the fixture references.
const newStore = (...profiles) => new Store(new NodeConnection(new DatabaseSync(':memory:')), { profiles });
const value = (kind, fields = {}) => ({ __proto__: null, descriptor_profile: BASE_PROFILE, kind, ...fields });
const binding = value('binding-set');
const makeUnit = (id, fields) => value('knowledge-unit', { binding_set: revision(binding), logical_id: id, ...fields });
const a = makeUnit('a');
const b = makeUnit('b');
const c = makeUnit('c');
const z = makeUnit('z');
const byRef = new Map([[revision(a), [-128, 127]], [revision(b), [-128, 127]], [revision(c), [127, -128]], [revision(z), [0, 0]]]);
const keys = [...byRef.keys()].sort();
const snapshot = value('snapshot', { collection: 'notes', units: keys });
const base = revision(snapshot);
const supports = [binding, a, b, c, z, snapshot];
const record = (key, vector = byRef.get(key)) => Buffer.concat([Buffer.from(key.slice(7), 'hex'), Buffer.from(vector)]);
const records = keys.map((key) => record(key));
const good = Buffer.concat(records);
const payload = (data) => ({ digest: digest(data), size: data.length, media_type: 'application/octet-stream' });
const model = { name: 'synthetic', digest: ' V1-é ' };
const parameters = { model, dimensions: 2, element: 'int8', similarity: 'dot' };
const vectorIndex = (data, fields) => value('retrieval-index', {
  snapshot: base, method: SUPPLIED_VECTORS, parameters, vectors: payload(data), ...fields,
});
const bundleFor = (descriptors, roots, data = [], extra) => ({
  format: 'aavanam-bundle/v1', roots, descriptors: descriptors.map((v) => JSON.stringify(v)),
  payloads: Object.fromEntries(data.map((bytes) => [digest(bytes), bytes.toString('base64')])), ...extra,
});
const withIndex = (index, data = [], extra) => bundleFor([...supports, index], [base], data, extra);
const importBundle = (s, bundle) => s.call('import', { bundle });
function gives(result, status, ...reasons) {
  return result.status === status && JSON.stringify(result.reasons.map((r) => r.code)) === JSON.stringify(reasons);
}
async function pairedImport(name, bad, valid, code, run = importBundle, store = newStore(INDEX_PROFILE)) {
  const before = store.fingerprint();
  const imports = store.db.get('SELECT count(*) FROM imports')[0];
  const result = await run(store, bad);
  check(name + ' refuses the import', gives(result, 'failed', code) && result.items.length === 0);
  check(name + ' writes nothing', store.fingerprint() === before && store.db.get('SELECT count(*) FROM imports')[0] === imports);
  check(name + ' accepts the valid pair', gives(await run(store, valid), 'ok'));
  store.close();
}

const goodIndex = vectorIndex(good);
const goodBundle = withIndex(goodIndex, [good]);
const foreign = record(loose, [1, 2]);
const badForms = [
  ['short by one byte', good.subarray(0, -1)],
  ['extra byte', Buffer.concat([good, Buffer.from([0])])],
  ['missing record', Buffer.concat(records.slice(1))],
  ['extra record', Buffer.concat([good, foreign])],
  ['duplicate key', Buffer.concat([records[0], records[0], ...records.slice(2)])],
  ['foreign key', Buffer.concat([foreign, ...records.slice(1)])],
  ['wrong key order', Buffer.concat([records[1], records[0], ...records.slice(2)])],
];
for (const [name, data] of badForms) {
  await pairedImport(name, withIndex(vectorIndex(data), [data]), goodBundle, 'payload_form');
}
const wrongOrder = badForms.at(-1)[1];
const badIndex = vectorIndex(wrongOrder);
await pairedImport('raw vector form', withIndex(badIndex, [wrongOrder]), goodBundle, 'payload_form',
  (store, bundle) => store.call('import', rawForm(bundle)));
const deltaStore = newStore(INDEX_PROFILE);
check('the base for a vector delta imports', gives(importBundle(deltaStore, bundleFor(supports, [base])), 'ok'));
await pairedImport('vector delta form',
  bundleFor([badIndex], [revision(badIndex)], [wrongOrder], { base: [base] }),
  bundleFor([goodIndex], [revision(goodIndex)], [good], { base: [base] }),
  'payload_form', importBundle, deltaStore);

const signedStore = newStore(INDEX_PROFILE, SIGNED_PROFILE);
const signer = crypto.generateKeyPairSync('ed25519');
const publicKey = signer.publicKey.export({ format: 'der', type: 'spki' }).subarray(12).toString('base64');
const sign = (document) => ({
  ...document, signature: crypto.sign(null, Buffer.from(document.format + '\n' + canonical(document)), signer.privateKey).toString('base64'),
});
check('the root key for the vector bundle is accepted', gives(signedStore.call('declare_statement_root', { root_key: publicKey }), 'ok'));
const keySet = sign({
  format: 'aavanam-statement-keys/v1', version: 1, keys: [{ key_id: 'key', public_key: publicKey }],
});
check('the key set for the vector bundle is accepted', gives(await signedStore.callChecked('rotate_statement_keys', { key_set: keySet }), 'ok'));
const signedImport = (store, bundle) => store.callChecked('import', { bundle: {
  ...bundle, statement: sign({ format: 'aavanam-root-statement/v1', roots: bundle.roots, time: '2026-01-01T00:00:00Z', key_id: 'key' }),
} });
await pairedImport('signed vector form',
  bundleFor([...supports, badIndex], [revision(badIndex)], [wrongOrder]),
  bundleFor([...supports, goodIndex], [revision(goodIndex)], [good]), 'payload_form', signedImport, signedStore);

const { vectors: omittedVectors, parameters: omittedParameters, ...indexFields } = goodIndex;
const { digest: omittedDigest, ...vectorFields } = omittedVectors;
for (const [name, desc, code] of [
  ['missing vectors', { ...indexFields, parameters }, 'field_count'],
  ['vectors with hashed terms', { ...goodIndex, method: HASHED_TERMS, parameters: { dimensions: 2 } }, 'field_count'],
  ['vectors with an external method', { ...goodIndex, method: 'test/external/v1', parameters: null }, 'field_count'],
  ['vectors without a digest', { ...goodIndex, vectors: vectorFields }, 'field_type'],
  ['wrong media type', { ...goodIndex, vectors: { ...omittedVectors, media_type: 'text/plain' } }, 'field_type'],
  ['size over the limit', { ...goodIndex, vectors: { ...omittedVectors, size: 67108865 } }, 'field_type'],
  ['size at the limit without its bytes', { ...goodIndex, vectors: { ...omittedVectors, size: 67108864 } }, 'bundle_incomplete'],
  ['missing parameters', { ...indexFields, vectors: omittedVectors }, 'field_count'],
  ['extra parameter', vectorIndex(good, { parameters: { ...parameters, extra: 1 } }), 'field_type'],
  ['dimensions below the limit', vectorIndex(good, { parameters: { ...parameters, dimensions: 0 } }), 'field_type'],
  ['dimensions above the limit', vectorIndex(good, { parameters: { ...parameters, dimensions: 4097 } }), 'field_type'],
  ['wrong element type', vectorIndex(good, { parameters: { ...parameters, element: 'uint8' } }), 'field_type'],
  ['wrong similarity', vectorIndex(good, { parameters: { ...parameters, similarity: 'cosine' } }), 'field_type'],
  ['model is a string', vectorIndex(good, { parameters: { ...parameters, model: 'v1' } }), 'field_type'],
  ['model has an extra field', vectorIndex(good, { parameters: { ...parameters, model: { ...model, extra: 0 } } }), 'field_type'],
  ['model name is empty', vectorIndex(good, { parameters: { ...parameters, model: { ...model, name: '' } } }), 'field_type'],
  ['model digest is too long', vectorIndex(good, { parameters: { ...parameters, model: { ...model, digest: 'x'.repeat(257) } } }), 'field_type'],
  ['descriptor lone surrogate', vectorIndex(good, { parameters: { ...parameters, model: { ...model, name: '\ud800' } } }), 'non_ijson_value'],
  ['descriptor noncharacter', vectorIndex(good, { parameters: { ...parameters, model: { ...model, digest: '\ufdd0' } } }), 'non_ijson_value'],
  ['hashed dimensions too large', { ...indexFields, method: HASHED_TERMS, parameters: { dimensions: 65537 } }, 'field_type'],
]) {
  await pairedImport(name, withIndex(desc), goodBundle, code);
}
await pairedImport('digest takes precedence over size and form', withIndex(vectorIndex(wrongOrder, {
  vectors: { ...payload(wrongOrder), size: 1, digest: digest(good) },
}), [], { payloads: { [digest(good)]: wrongOrder.toString('base64') } }), goodBundle, 'digest_mismatch');
await pairedImport('size takes precedence over form', withIndex(vectorIndex(wrongOrder, {
  vectors: { ...payload(wrongOrder), size: 1 },
}), [wrongOrder]), goodBundle, 'size_mismatch');

const openIndex = (store, index) => store.call('open_context', { roots: [revision(index)] }).context;
const search = (store, context, index, options) => store.call('semantic_search', parse(JSON.stringify({
  context, index: revision(index), vector: [-128, 127], model: model.digest, ...options,
}), { lenient: true }));
for (const [label, data, index, expectedStatus, codes] of [
  ['valid', good, goodIndex, 'ok', []],
  ['invalid', wrongOrder, badIndex, 'failed', ['payload_form']],
]) {
  const store = newStore(INDEX_PROFILE);
  const carrier = value('artifact', { artifact_type: 'test', payload: payload(data) });
  const carried = bundleFor([carrier], [revision(carrier)], [data]);
  const withheld = withIndex(index, [], { withheld: [digest(data)] });
  check(label + ' withheld vectors import', gives(importBundle(store, withheld), 'ok'));
  const context = openIndex(store, index);
  check(label + ' search without bytes', gives(search(store, context, index), 'not_found', 'payload_missing'));
  check(label + ' query mismatch precedes absent bytes',
    gives(search(store, context, index, { model: 'different' }), 'incompatible', 'index_query_mismatch'));
  check(label + ' bytes can arrive through a different descriptor', gives(importBundle(store, carried), 'ok'));
  const result = search(store, context, index);
  check(label + ' form is checked in the open context', gives(result, expectedStatus, ...codes));
  check(label + ' reimport checks the bytes already in the store', gives(importBundle(store, withheld), expectedStatus, ...codes));
  store.close();
}

const scoringStore = newStore(INDEX_PROFILE);
check('import the vectors for scoring', gives(importBundle(scoringStore, goodBundle), 'ok'));
const vectorContext = openIndex(scoringStore, goodIndex);
const pairs = (result) => JSON.stringify(result.items.map((i) => [i.logical_id, i.score]));
const expectedScores = JSON.stringify([['a', 32513], ['b', 32513], ['z', 0], ['c', -32512]]);
const beforeSearch = scoringStore.fingerprint();
const scores = search(scoringStore, vectorContext, goodIndex);
check('signed extremes, zero, a negative score, and equal scores', gives(scores, 'ok') && pairs(scores) === expectedScores);
check('search items have no prototype', scores.items.every((i) => Object.getPrototypeOf(i) === null));
// IDX-SRC-10 and IDX-SRC-11.
check('search gives the location and score of each candidate', scores.items.length === 4
  && scores.items.every((item, i) => gives(item, 'ok') && item.ref === revision([a, b, z, c][i])
    && item.kind === 'knowledge-unit' && item.snapshot === base && item.index === revision(goodIndex)
    && Object.keys(item).sort().join() === 'index,kind,logical_id,reasons,ref,score,snapshot,status'));
const page = search(scoringStore, vectorContext, goodIndex, { offset: 1, limit: 2 });
check('a page stops at its bound', gives(page, 'partial', 'bounds_reached') && pairs(page) === JSON.stringify([['b', 32513], ['z', 0]]));
for (const [name, options, want] of [
  ['offset without a limit', { offset: 2 }, [['z', 0], ['c', -32512]]],
  ['limit at the end of the result', { offset: 2, limit: 2 }, [['z', 0], ['c', -32512]]],
  ['offset at the end of the result', { offset: 4 }, []],
]) {
  const result = search(scoringStore, vectorContext, goodIndex, options);
  check(name, gives(result, 'ok') && pairs(result) === JSON.stringify(want));
}
check('a repeated search gives the same items and leaves the store unchanged',
  JSON.stringify(search(scoringStore, vectorContext, goodIndex).items) === JSON.stringify(scores.items)
  && scoringStore.fingerprint() === beforeSearch);

// IDX-SRC-8 and IDX-SRC-9. The defaults give a valid request to the vector index.
for (const [name, options, code, status = 'failed'] of [
  ['no context', { context: undefined }, 'field_count'],
  ['no index', { index: undefined }, 'field_count'],
  ['no query', { vector: undefined, model: undefined }, 'field_count'],
  ['vector with no model', { model: undefined }, 'field_count'],
  ['model with no vector', { vector: undefined }, 'field_count'],
  ['query with model', { vector: undefined, query: 'river' }, 'field_count'],
  ['query with vector and model', { query: 'river' }, 'field_count'],
  ['context is not a string', { context: false }, 'field_type'],
  ['index is not a reference', { index: 'index' }, 'field_type'],
  ['vector is not a list', { vector: 1 }, 'field_type'],
  ['vector has a boolean element', { vector: [true, 1] }, 'field_type'],
  ['vector has a fractional element', { vector: [1.5, 1] }, 'field_type'],
  ['vector element above 127', { vector: [128, 1] }, 'field_type'],
  ['vector element below -128', { vector: [-129, 1] }, 'field_type'],
  ['empty vector', { vector: [] }, 'field_type'],
  ['vector above 4096 elements', { vector: Array(4097).fill(0) }, 'field_type'],
  ['model is not a string', { model: 1 }, 'field_type'],
  ['negative offset', { offset: -1 }, 'field_type'],
  ['fractional offset', { offset: 1.5 }, 'field_type'],
  ['zero limit', { limit: 0 }, 'field_type'],
  ['boolean limit', { limit: true }, 'field_type'],
  ['filter with an unknown field', { filter: { extra: true } }, 'field_type'],
  ['vector shorter than the index dimensions', { vector: [1] }, 'index_query_mismatch', 'incompatible'],
  ['vector longer than the index dimensions', { vector: [1, 1, 1] }, 'index_query_mismatch', 'incompatible'],
  ['text query on the vector index', { vector: undefined, model: undefined, query: 'river' }, 'index_query_mismatch', 'incompatible'],
]) {
  const result = search(scoringStore, vectorContext, goodIndex, options);
  check(name, gives(result, status, code) && result.items.length === 0
    && (status === 'failed' || result.reasons[0].refs.join() === revision(goodIndex)));
}
for (const text of [' v1-é ', ' V1-e\u0301 ', 'V1-é', '\ufdd0', '\u{10ffff}', '\ufffd']) {
  check('an exact model comparison ' + JSON.stringify(text),
    gives(search(scoringStore, vectorContext, goodIndex, { model: text }), 'incompatible', 'index_query_mismatch'));
}
for (const text of ['', '\ud800', '\udc00', 'x'.repeat(257)]) {
  check('invalid request model ' + JSON.stringify(text), gives(search(scoringStore, vectorContext, goodIndex, { model: text }), 'failed', 'field_type'));
}
const astral = 'x'.repeat(255) + '\u{1f642}';
const astralIndex = vectorIndex(good, { parameters: { ...parameters, model: { name: astral, digest: astral } } });
check('an astral scalar at position 256 in a descriptor', gives(importBundle(scoringStore, withIndex(astralIndex, [good])), 'ok'));
const astralContext = openIndex(scoringStore, astralIndex);
check('an astral scalar at position 256 in a request', gives(search(scoringStore, astralContext, astralIndex, { model: astral }), 'ok'));
check('an astral scalar at position 257 in a request',
  gives(search(scoringStore, astralContext, astralIndex, { model: astral + 'x' }), 'failed', 'field_type'));

// IDX-SRC-8 and IDX-SRC-9. Each request has a later check that could also fail.
const external = value('retrieval-index', { snapshot: base, method: 'test/external/v1', parameters: null });
const later = value('snapshot', { collection: 'notes', ext: { note: 'later' } });
check('import an external index and a later snapshot', gives(importBundle(scoringStore,
  bundleFor([external, later], [revision(external), revision(later)])), 'ok'));
const staleView = scoringStore.call('open_context', { roots: [revision(later), revision(external)] }).context;
const staleVectors = scoringStore.call('open_context', { roots: [revision(later), revision(goodIndex)] }).context;
const noCapability = scoringStore.call('open_context', { roots: [revision(goodIndex)], capabilities: [] }).context;
const projected = scoringStore.call('open_context', { roots: [revision(goodIndex)], capabilities: [INDEX_PROFILE] }).context;
const permitted = search(scoringStore, projected, goodIndex);
check('the index capability alone permits search', gives(permitted, 'ok') && pairs(permitted) === expectedScores);
for (const [name, result, status, code, refs, capabilities = []] of [
  ['unknown field precedes query form', search(scoringStore, 'expired', goodIndex, { query: 'x', extra: true }),
    'failed', 'unknown_field', []],
  ['query type precedes expiration', search(scoringStore, 'expired', goodIndex, { model: '\ud800' }),
    'failed', 'field_type', []],
  ['query form precedes an unknown index', search(scoringStore, vectorContext, goodIndex, { index: loose, model: undefined }),
    'failed', 'field_count', []],
  ['expiration precedes membership', search(scoringStore, 'expired', external),
    'failed', 'context_expired', []],
  ['capability precedes membership', search(scoringStore, noCapability, external),
    'unsupported', 'capability_unavailable', [], [INDEX_PROFILE]],
  ['membership precedes method', search(scoringStore, vectorContext, external),
    'not_found', 'not_in_context', [revision(external)]],
  ['unknown index', search(scoringStore, vectorContext, goodIndex, { index: loose }),
    'not_found', 'unknown_ref', [loose]],
  ['wrong kind', scoringStore.call('semantic_search', { context: vectorContext, index: revision(a), query: 'x' }),
    'unsupported', 'unsupported_target_kind', [revision(a)]],
  ['stale precedes method', search(scoringStore, staleView, external),
    'incompatible', 'index_stale', [revision(external), revision(later)]],
  ['stale vector index precedes model mismatch', search(scoringStore, staleVectors, goodIndex, { model: 'other' }),
    'incompatible', 'index_stale', [revision(goodIndex), revision(later)]],
  ['method precedes query mismatch', search(scoringStore, openIndex(scoringStore, external), external),
    'unsupported', 'unsupported_profile', [revision(external)], [external.method]],
]) {
  check(name, gives(result, status, code) && !result.items.length && result.reasons[0].refs.join() === refs.join()
    && result.reasons[0].capabilities.join() === capabilities.join());
}

// IDX-DEF-3, IDX-VEC-3, IDX-VEC-6 and IDX-SRC-6. The later snapshot has no units.
const emptyIndex = vectorIndex(Buffer.alloc(0), { snapshot: revision(later) });
const otherModel = { name: 'synthetic', digest: 'v2' };
const oneDimension = Buffer.concat(keys.map((ref) => record(ref, [-1])));
const otherIndex = vectorIndex(oneDimension, { parameters: { ...parameters, dimensions: 1, model: otherModel } });
check('import an empty index and a second model', gives(importBundle(scoringStore, bundleFor(
  [emptyIndex, otherIndex], [revision(emptyIndex), revision(otherIndex)], [Buffer.alloc(0), oneDimension],
)), 'ok'));
const emptyResult = search(scoringStore, openIndex(scoringStore, emptyIndex), emptyIndex);
check('an index with no units gives no items', gives(emptyResult, 'ok') && emptyResult.items.length === 0);
const twoModels = scoringStore.call('open_context', { roots: [revision(goodIndex), revision(otherIndex)] }).context;
const firstModel = search(scoringStore, twoModels, goodIndex);
const secondModel = search(scoringStore, twoModels, otherIndex, { model: otherModel.digest, vector: [1] });
check('two indexes of one snapshot use their own model and dimensions',
  gives(firstModel, 'ok') && pairs(firstModel) === expectedScores && gives(secondModel, 'ok')
  && pairs(secondModel) === JSON.stringify([['a', -1], ['b', -1], ['c', -1], ['z', -1]]));
check('one model cannot query the other index at matching dimensions',
  gives(search(scoringStore, twoModels, otherIndex, { vector: [1] }), 'incompatible', 'index_query_mismatch'));

// IDX-VEC-6 and IDX-SRC-6. Each score is 4096 times (-128) squared.
const unnamed = ['one', 'two'].map((note) => value('knowledge-unit', { binding_set: revision(binding), ext: { note } }));
const unnamedRefs = unnamed.map((unit) => revision(unit)).sort();
const otherSnapshot = value('snapshot', { collection: 'other', units: [revision(a), ...unnamedRefs].sort() });
const extreme = Array(4096).fill(-128);
const extremeData = Buffer.concat(otherSnapshot.units.map((ref) => record(ref, extreme)));
const extremeIndex = vectorIndex(extremeData, {
  snapshot: revision(otherSnapshot), parameters: { ...parameters, dimensions: 4096 },
});
check('import the index with 4096 dimensions', gives(importBundle(scoringStore, bundleFor(
  [...unnamed, otherSnapshot, extremeIndex], [revision(extremeIndex)], [extremeData],
)), 'ok'));
const twoCollections = scoringStore.call('open_context', {
  roots: [base, revision(goodIndex), revision(otherSnapshot), revision(extremeIndex)],
}).context;
const extremeResult = search(scoringStore, twoCollections, extremeIndex, { vector: extreme });
const firstCollection = search(scoringStore, twoCollections, goodIndex);
check('a search uses only its index in a context with two collections',
  gives(extremeResult, 'ok') && extremeResult.items.map((i) => i.ref).join() === [revision(a), ...unnamedRefs].join()
  && gives(firstCollection, 'ok') && pairs(firstCollection) === expectedScores);
check('4096 extreme elements give exact scores, with missing IDs last and tied by reference',
  pairs(extremeResult) === JSON.stringify([['a', 67108864], [null, 67108864], [null, 67108864]]));
scoringStore.close();

// IDX-LAY-1 to IDX-LAY-4 and CTX-LIF-6. The layer replaces a and adds y.
const layeredStore = newStore(INDEX_PROFILE, LAYER_PROFILE);
const replacement = makeUnit('a', { ext: { note: 'layer' } });
const added = makeUnit('y');
const overlay = value('overlay', { subject: revision(b), origin: 'layer', values: { color: 'blue' } });
const overlays = value('overlay-set', { members: [revision(overlay)] });
const layer = value('layer', { base: 'notes', scope: 'test', units: [revision(replacement), revision(added)].sort(),
  overlay_sets: [revision(overlays)] });
const hashedIndex = value('retrieval-index', { snapshot: base, method: HASHED_TERMS, parameters: { dimensions: 1 } });
check('import the layer and indexes', gives(importBundle(layeredStore, bundleFor(
  [...supports, goodIndex, hashedIndex, replacement, added, overlay, overlays, layer], [base, revision(layer), revision(goodIndex)], [good],
)), 'ok'));
const layerRequest = { roots: [base], layer: { ref: revision(layer), scope: 'test' }, indexes: [revision(goodIndex)] };
const view = layeredStore.call('open_context', layerRequest);
check('the layer and named index follow the base item', gives(view, 'ok') && view.items.map((i) => i.ref).join() === [base, revision(layer), revision(goodIndex)].join());
check('only kept base units score in the layer', pairs(search(layeredStore, view.context, goodIndex)) === JSON.stringify([['b', 32513], ['z', 0], ['c', -32512]]));
check('an unnamed index is absent in the view',
  gives(search(layeredStore, view.context, hashedIndex, { query: 'river', vector: undefined, model: undefined }), 'not_found', 'unknown_ref'));
const filtered = search(layeredStore, view.context, goodIndex, { filter: { equals: { color: 'blue' } } });
check('layer overlay applies to search, and failed filters stay in score order',
  gives(filtered, 'partial', 'items_not_ok') && filtered.items.length === 3 && filtered.items[0].ref === revision(b)
  && filtered.items.slice(1).every((item, i) => gives(item, 'unresolved', 'no_metadata')
    && item.reasons[0].refs[0] === revision([z, c][i]) && Object.keys(item).sort().join() === 'reasons,status'));
// IDX-SRC-5, IDX-SRC-6 and STS-ENV-3.
const blue = { equals: { color: 'blue' } };
const boundedFilter = search(layeredStore, view.context, goodIndex, { filter: blue, limit: 1 });
check('a filter failure after the limit only contributes to the bound',
  gives(boundedFilter, 'partial', 'bounds_reached') && pairs(boundedFilter) === JSON.stringify([['b', 32513]]));
const mixedFilter = search(layeredStore, view.context, goodIndex, { filter: blue, limit: 2 });
check('a filter failure inside the limit adds items_not_ok',
  gives(mixedFilter, 'partial', 'bounds_reached', 'items_not_ok') && mixedFilter.items.length === 2
  && mixedFilter.items[0].ref === revision(b) && gives(mixedFilter.items[1], 'unresolved', 'no_metadata'));
const failedFilter = search(layeredStore, view.context, goodIndex, { filter: blue, offset: 1, limit: 1 });
check('a bounded page with no ok item gives incomplete_result',
  gives(failedFilter, 'failed', 'incomplete_result') && failedFilter.items.length === 0);

const laterOverlays = [z, c].map((unit) => value('overlay', { ...overlay, subject: revision(unit), values: { color: 'green' } }));
const fullOverlays = value('overlay-set', { members: [overlay, ...laterOverlays].map((o) => revision(o)).sort() });
const fullLayer = value('layer', { ...layer, overlay_sets: [revision(fullOverlays)] });
check('import a layer with metadata for each candidate', gives(importBundle(layeredStore,
  bundleFor([...laterOverlays, fullOverlays, fullLayer, later, emptyIndex], [revision(fullLayer), revision(emptyIndex)], [Buffer.alloc(0)])), 'ok'));
const fullView = layeredStore.call('open_context', { ...layerRequest, layer: { ref: revision(fullLayer), scope: 'test' } });
const lowScores = search(layeredStore, fullView.context, goodIndex, { filter: { equals: { color: 'green' } }, limit: 2 });
check('a filter removes nonmatching candidates before the limit and keeps their scores',
  gives(lowScores, 'ok') && pairs(lowScores) === JSON.stringify([['z', 0], ['c', -32512]]));
layeredStore.call('close_context', { context: fullView.context });

check('duplicate indexes fail the count check',
  gives(layeredStore.call('open_context', { ...layerRequest, indexes: [revision(goodIndex), revision(goodIndex)] }), 'failed', 'field_count'));
check('index type is checked before missing layer',
  gives(layeredStore.call('open_context', { roots: [base], indexes: [3] }), 'failed', 'field_type'));
check('layer with no roots or heads gives one field_count',
  gives(layeredStore.call('open_context', { ...layerRequest, roots: [] }), 'failed', 'field_count'));
// IDX-LAY-1 and IDX-LAY-2.
for (const [name, request, code] of [
  ['indexes without a layer', { roots: [base], indexes: [revision(goodIndex)] }, 'field_count'],
  ['indexes is not a list', { ...layerRequest, indexes: revision(goodIndex) }, 'field_type'],
]) {
  const result = layeredStore.call('open_context', request);
  check(name, gives(result, 'failed', code) && result.items.length === 0);
}
for (const [name, ref, status, code, refs] of [
  ['wrong kind in indexes', base, 'unsupported', 'unsupported_target_kind', [base]],
  ['unknown reference in indexes', loose, 'not_found', 'unknown_ref', [loose]],
  ['index from a different snapshot', revision(emptyIndex), 'incompatible', 'index_stale', [revision(emptyIndex), base]],
]) {
  const result = layeredStore.call('open_context', { ...layerRequest, indexes: [ref] });
  check(name, gives(result, status, code) && result.context === null && result.items.length === 3
    && result.items[0].ref === base && result.items[1].ref === revision(layer)
    && gives(result.items[2], status, code) && result.items[2].reasons[0].refs.join() === refs.join());
}
const noIndexes = layeredStore.call('open_context', { ...layerRequest, indexes: [] });
check('empty indexes adds no item or member', gives(noIndexes, 'ok') && noIndexes.items.length === 2
  && gives(search(layeredStore, noIndexes.context, goodIndex), 'not_found', 'unknown_ref'));
layeredStore.call('close_context', { context: noIndexes.context });
const twoIndexes = layeredStore.call('open_context', { ...layerRequest, indexes: [revision(hashedIndex), revision(goodIndex)] });
check('two index items follow the layer in request order', gives(twoIndexes, 'ok')
  && twoIndexes.items.map((item) => item.ref).join() === [base, revision(layer), revision(hashedIndex), revision(goodIndex)].join());
layeredStore.call('close_context', { context: twoIndexes.context });
const missingBase = layeredStore.call('open_context', { ...layerRequest, roots: [loose], indexes: [revision(emptyIndex)] });
check('the index snapshot check needs an ok base item', gives(missingBase, 'not_found', 'unknown_ref')
  && missingBase.items.length === 3 && gives(missingBase.items[2], 'ok') && missingBase.items[2].ref === revision(emptyIndex));

check('gc_collect keeps the index and its vector bytes while the view is open',
  gives(layeredStore.call('gc_collect', { roots: [] }), 'ok')
  && pairs(search(layeredStore, view.context, goodIndex)) === JSON.stringify([['b', 32513], ['z', 0], ['c', -32512]]));
check('gc_collect does not add replaced or layer-only units to search',
  gives(layeredStore.call('get', { context: view.context, refs: [revision(a)] }), 'not_found', 'unknown_ref'));
layeredStore.call('close_context', { context: view.context });
const afterView = layeredStore.call('gc_collect', { roots: [] });
check('an ended view gives no retained index or vector bytes', gives(afterView, 'ok')
  && afterView.items.some((i) => i.ref === revision(goodIndex)) && afterView.payloads.includes(digest(good)));
layeredStore.close();

for (const [profile, request] of [
  [LAYER_PROFILE, layerRequest],
  [INDEX_PROFILE, { roots: [base], indexes: layerRequest.indexes }],
]) {
  const store = newStore(profile);
  const result = store.call('open_context', request);
  check('indexes needs both profiles, with only ' + profile, gives(result, 'failed', 'unknown_field')
    && result.reasons.length === 1 && result.items.length === 0);
  if (profile === LAYER_PROFILE) {
    const reserved = search(store, 'unused', goodIndex);
    check('semantic_search without the index profile is reserved', gives(reserved, 'unsupported', 'reserved_profile')
      && reserved.reasons[0].capabilities.join() === INDEX_PROFILE && reserved.reasons[0].refs.length === 0);
  }
  store.close();
}

// IDX-MTH-3 to IDX-MTH-5 and IDX-SRC-4. The two query buckets are distinct at dimensions 65536.
const text = Buffer.from('RIVER river Élan');
const withheldText = Buffer.from('river');
const narrative = (data) => value('artifact', {
  artifact_type: 'note', payload: { ...payload(data), media_type: 'Text/Plain; charset=utf-8' },
});
const note = narrative(text);
const absentNote = narrative(withheldText);
const textUnit = makeUnit('text', { narratives: [revision(note)] });
const absentUnit = makeUnit('absent', { narratives: [revision(note), revision(absentNote)].sort() });
const textSnapshot = value('snapshot', { collection: 'terms', units: [revision(textUnit), revision(absentUnit)].sort() });
const termsIndex = value('retrieval-index', { snapshot: revision(textSnapshot), method: HASHED_TERMS, parameters: { dimensions: 65536 } });
const termsStore = newStore(INDEX_PROFILE, LAYER_PROFILE);
check('import the text index with a withheld text', gives(importBundle(termsStore, bundleFor(
  [binding, note, absentNote, textUnit, absentUnit, textSnapshot, termsIndex], [revision(termsIndex)], [text],
  { withheld: [digest(withheldText)] },
)), 'ok'));
const termContext = openIndex(termsStore, termsIndex);
const termResult = search(termsStore, termContext, termsIndex, { query: 'river Élan', vector: undefined, model: undefined });
check('hashed search folds ASCII, hashes the original UTF-8, and reports missing texts after scores',
  gives(termResult, 'partial', 'items_not_ok') && termResult.items.length === 2
  && termResult.items[0].score === 2 && termResult.items[0].ref === revision(textUnit)
  && gives(termResult.items[1], 'not_found', 'payload_missing') && termResult.items[1].reasons[0].refs[0] === revision(absentUnit));
for (const [name, query] of [
  ['query is not a string', 1],
  ['empty text query', ''],
  ['text query with no word', '?!'],
  ['text query with 33 words', Array(33).fill('river').join(' ')],
  ['text query with 1025 scalars', '\u{1f642}'.repeat(1025)],
  ['text query with a lone surrogate', 'river\ud800'],
]) {
  const result = search(termsStore, termContext, termsIndex, { query, vector: undefined, model: undefined });
  check(name, gives(result, 'failed', 'field_type') && result.items.length === 0);
}
const vectorOnTerms = search(termsStore, termContext, termsIndex);
check('a query vector on a hashed index gives index_query_mismatch',
  gives(vectorOnTerms, 'incompatible', 'index_query_mismatch') && vectorOnTerms.items.length === 0
  && vectorOnTerms.reasons[0].refs.join() === revision(termsIndex));

// IDX-MTH-3 to IDX-MTH-5 and IDX-LAY-4. The link reaches "year" through its binding set
// and "bearing" through the overlay subject. The layer replaces that subject.
const bearingBytes = Buffer.from('BEARING');
const yearBytes = Buffer.from('year');
const binaryBytes = Buffer.from('unused');
const bearing = narrative(bearingBytes);
const year = narrative(yearBytes);
const binary = value('artifact', { artifact_type: 'note', payload: payload(binaryBytes) });
const source = makeUnit('source', { narratives: [revision(bearing)] });
const sourceOverlay = value('overlay', { subject: revision(source), origin: 'test', values: { color: 'red' } });
const sourceOverlays = value('overlay-set', { members: [revision(sourceOverlay)] });
const textBinding = value('binding-set', { bindings: { note: revision(year) } });
const link = makeUnit('link', {
  binding_set: revision(textBinding), narratives: [revision(binary)], overlay_sets: [revision(sourceOverlays)],
});
const linkOverlay = value('overlay', { subject: revision(link), origin: 'test', values: { color: 'blue' } });
const linkOverlays = value('overlay-set', { members: [revision(linkOverlay)] });
const laterTerms = value('snapshot', {
  collection: 'terms', units: [revision(link), revision(source)].sort(), overlay_sets: [revision(linkOverlays)],
});
const laterTermsIndex = value('retrieval-index', { ...termsIndex, snapshot: revision(laterTerms) });
const oneBucketIndex = value('retrieval-index', { ...laterTermsIndex, parameters: { dimensions: 1 } });
const newSource = makeUnit('source', { ext: { note: 'layer' } });
const textLayer = value('layer', { base: 'terms', scope: 'test', units: [revision(newSource)] });
check('import a later text snapshot with a binding, a binary artifact and a layer', gives(importBundle(termsStore, bundleFor(
  [bearing, year, binary, source, sourceOverlay, sourceOverlays, textBinding, link, linkOverlay, linkOverlays,
    laterTerms, laterTermsIndex, oneBucketIndex, newSource, textLayer],
  [revision(laterTermsIndex), revision(oneBucketIndex), revision(textLayer)], [bearingBytes, yearBytes, binaryBytes],
)), 'ok'));
const laterTermContext = termsStore.call('open_context', { roots: [revision(laterTerms), revision(laterTermsIndex)] }).context;
const termSearch = (context, index, query, options) =>
  search(termsStore, context, index, { vector: undefined, model: undefined, query, ...options });
for (const [name, context, index, query, options, status, reasons, want] of [
  ['the later text index folds ASCII and scores a text in the binding closure', laterTermContext, laterTermsIndex, 'bearing YEAR', {},
    'ok', [], [['link', 2], ['source', 1]]],
  ['text with 32 words is accepted', laterTermContext, laterTermsIndex, Array(32).fill('year').join(' '), {},
    'ok', [], [['link', 1]]],
  ['text with 1024 scalars is accepted', laterTermContext, laterTermsIndex, 'year' + ' '.repeat(1019) + '\u{1f642}', {},
    'ok', [], [['link', 1]]],
  ['a nontext artifact supplies no terms', laterTermContext, laterTermsIndex, 'unused', {},
    'ok', [], []],
  ['one bucket gives score one to each matching unit', openIndex(termsStore, oneBucketIndex), oneBucketIndex, 'bearing year', {},
    'ok', [], [['link', 1], ['source', 1]]],
  ['a hashed search filter preserves the score', laterTermContext, laterTermsIndex, 'bearing year',
    { filter: { equals: { color: 'blue' } } }, 'ok', [], [['link', 2]]],
  ['a hashed search limit gives bounds_reached', laterTermContext, laterTermsIndex, 'bearing year', { limit: 1 },
    'partial', ['bounds_reached'], [['link', 2]]],
  ['a hashed search offset selects the last item', laterTermContext, laterTermsIndex, 'bearing year', { offset: 1, limit: 1 },
    'ok', [], [['source', 1]]],
]) {
  const result = termSearch(context, index, query, options);
  check(name, gives(result, status, ...reasons) && pairs(result) === JSON.stringify(want));
}
const termFilterFailure = termSearch(laterTermContext, laterTermsIndex, 'bearing year', { filter: { equals: { color: 'red' } } });
const noTermMetadata = termSearch(laterTermContext, laterTermsIndex, 'bearing year', { filter: { equals: { area: 'north' } } });
check('a hashed search with missing metadata gives one failure at each candidate position',
  gives(noTermMetadata, 'unresolved', 'no_metadata', 'no_metadata') && noTermMetadata.items.length === 2
  && noTermMetadata.items.every((item, i) => gives(item, 'unresolved', 'no_metadata')
    && item.reasons[0].refs.join() === revision([link, source][i])));
check('a hashed search can keep a lower score after the filter', gives(termFilterFailure, 'ok')
  && pairs(termFilterFailure) === JSON.stringify([['source', 1]]));
const staleTerms = termsStore.call('open_context', { roots: [revision(laterTerms), revision(termsIndex)] }).context;
const staleTermResult = termSearch(staleTerms, termsIndex, 'river');
check('a later snapshot root makes the earlier hashed index stale',
  gives(staleTermResult, 'incompatible', 'index_stale') && staleTermResult.items.length === 0
  && staleTermResult.reasons[0].refs.join() === [revision(termsIndex), revision(laterTerms)].join());
const layeredTerms = termsStore.call('open_context', {
  roots: [revision(laterTerms)], layer: { ref: revision(textLayer), scope: 'test' }, indexes: [revision(laterTermsIndex)],
});
const layeredTermsResult = termSearch(layeredTerms.context, laterTermsIndex, 'bearing year');
check('a text that only a replaced unit reaches supplies no terms in the layer',
  gives(layeredTermsResult, 'ok') && pairs(layeredTermsResult) === JSON.stringify([['link', 1]]));
termsStore.close();

// The user store (document 28): the file form, the clock, a fault and a key with a NUL character.
const userTable = JSON.parse(execFileSync('python3', ['-B', '-c',
  `import json, sys; sys.path[:0] = [${JSON.stringify(path.join(ROOT, 'tools'))}]; import check_spec as c
print(json.dumps({r[0]: r[1] for _, r in c.profile_rows(c.PROFILE_REASONS, 3) if r[0] in ${JSON.stringify(Object.keys(USER_REASONS))}}))`], { encoding: 'utf8' }));
check('the reason table of the user store profile', canonical(userTable) === canonical(USER_REASONS));
const userFolder = fs.mkdtempSync(path.join(os.tmpdir(), 'aavanam-user-'));
try { // USR-SEA-7: a journal that stays after a commit can keep an erased value
  const file = path.join(userFolder, 'user.sqlite');
  const connection = new NodeConnection(new DatabaseSync(file));
  connection.get('PRAGMA journal_mode = PERSIST');
  const store = await UserStore.open(connection);
  const grant = (await store.call('user_acquire', { life: 60 })).grant;
  const erasedText = 'a synthetic value that the erase removes';
  const change = (request, writes, erases) => store.call('user_commit', { grant, request, intent: 'none', type: 't', decision: '', sources: [], writes, erases });
  await change('r1', [{ key: 'k', expected: 0, type: 't', value: Buffer.from(erasedText).toString('base64'), sources: [] }], []);
  const holders = () => fs.readdirSync(userFolder).filter((n) => fs.readFileSync(path.join(userFolder, n)).includes(erasedText));
  const beforeErase = holders().length;
  const result = await change('r2', [], [{ key: 'k', expected: 1 }]);
  check('a store on a connection with the journal mode PERSIST leaves no erased byte',
    beforeErase === 1 && result.status === 'ok' && result.cleanup === 'complete' && holders().length === 0);
  await store.close();
} finally {
  fs.rmSync(userFolder, { recursive: true });
}
const userFile = new NodeConnection(new DatabaseSync(':memory:'));
let userNow = 1e12;
const users = await UserStore.open(userFile, { clock: () => userNow });
const encode = (s) => Buffer.from(s).toString('base64');
const userCode = (result) => result.reasons.length ? result.reasons.map((r) => r.code).join() : result.status;
const userCommit = (grant, request, writes = [], erases = []) => users.call('user_commit', { grant, request, intent: 'none', type: 't',
  decision: '', sources: [], writes: writes.map(([key, expected, value]) => ({ key, expected, type: 't', value: encode(value), sources: [] })),
  erases: erases.map(([key, expected]) => ({ key, expected })) });
const life = async () => (await users.call('user_acquire', { life: 60 })).grant;
let held = await life();
const nulKeys = ['a', 'a\0', 'a\0b', 'b', '\uffee', '\u{1f600}'];
check('a commit of a user store', userCode(await userCommit(held, 'r1', nulKeys.map((k) => [k, 0, '']).reverse())) === 'ok');
const keysOf = async (request) => JSON.stringify((await users.call('user_list', request)).items.map((i) => i.key));
check('the keys are in the order of their bytes', await keysOf({}) === JSON.stringify(nulKeys));
check('a prefix with a NUL character', await keysOf({ prefix: 'a\0' }) === JSON.stringify(nulKeys.slice(1, 3)));
check('an empty value stays', (await users.call('user_get', { reads: [{ key: 'a' }] })).items[0].value === '');
check('a base64 text that is not canonical', userCode(await users.call('user_intent', { request: 'i', type: 't', input: 'QR==', affects: [], sources: [] })) === 'field_type');
userNow += 59999;
check('the life has its last millisecond', userCode(await userCommit(held, 'r2')) === 'ok');
userNow += 1;
check('the life ends at its last second', userCode(await userCommit(held, 'r3')) === 'writer_lost');
userNow -= 60000;
check('a clock that goes back does not give the role back', userCode(await userCommit(held, 'r3')) === 'writer_lost');
held = await life();
userNow -= 1e9;
check('a clock that goes back does not take the role', userCode(await users.call('user_acquire', { life: 60 })) === 'writer_busy');
userNow += 61000;
check('the life started again', userCode(await userCommit(held, 'r3')) === 'writer_lost');
const beforeFault = users.fingerprint();
held = await life();
const putReceipt = users.putReceipt;
users.putReceipt = () => { throw new Error('a planted fault'); };
const faulty = await userCommit(held, 'r4', [['new', 0, 'x']], [['a', 1]]);
check('a fault in a commit changes nothing', userCode(faulty) === 'storage_error' && faulty.store_id === null && faulty.sequence === null
  && users.fingerprint() === beforeFault);
users.putReceipt = putReceipt;
check('the store is usable after a fault', userCode(await userCommit(held, 'r4', [['new', 0, 'x']], [['a', 1]])) === 'ok');
const refusedOpen = async (open) => {
  try {
    await open();
    return false;
  } catch {
    return true;
  }
};
check('a user store does not open as a device store', await refusedOpen(() => new Store(userFile)));
check('the same file opens again', (await UserStore.open(userFile)).fingerprint() === users.fingerprint());
const deviceFile = new NodeConnection(new DatabaseSync(':memory:'));
new Store(deviceFile); // it makes the tables of a device store
check('a device store does not open as a user store', await refusedOpen(() => UserStore.open(deviceFile)));
userFile.close();
deviceFile.close();

// The sealed form of the user store (USR-SEA-1 to USR-SEA-9): the fixed bytes, and then the cases of tests/test_user_seal.py.
const unhex = (s) => new Uint8Array(Buffer.from(s, 'hex'));
const tohex = (b) => Buffer.from(b).toString('hex');
const sealCases = JSON.parse(fs.readFileSync(path.join(ROOT, 'conformance/user-seal/cases.json'), 'utf8'));
const { store_id: fixedStore, generation: fixedGeneration } = sealCases;
check('the authenticated data of the wrap', tohex(wrapAad(fixedStore, fixedGeneration)) === sealCases.wrap.aad);
const fixedOuter = await crypto.subtle.importKey('raw', unhex(sealCases.application_key), 'AES-GCM', false, ['encrypt', 'decrypt']);
const fixedRaw = await Seal.unwrap(fixedOuter, unhex(sealCases.wrap.wrapped), fixedStore, fixedGeneration);
check('the wrapped data key', tohex(fixedRaw) === sealCases.data_key);
const fixedSeal = await Seal.open(unhex(sealCases.application_key), unhex(sealCases.wrap.wrapped), fixedStore, fixedGeneration);
for (const c of sealCases.seals) {
  const place = { part: c.part, name: c.name, number: c.number, links: c.links };
  const sealed = unhex(c.sealed);
  check(`the authenticated data: ${c.title}`, tohex(sealAad(fixedStore, place)) === c.aad);
  check(`the sealed bytes: ${c.title}`, tohex(await fixedSeal.close(place, c.type, unhex(c.body), sealed.slice(0, 12))) === c.sealed);
  const read = await fixedSeal.read(place, sealed);
  check(`the content: ${c.title}`, read.type === c.type && tohex(read.body) === c.body);
}

const appKey = (n) => new Uint8Array(32).fill(n);
const SECRET = 'a synthetic value that no file has';
const sealFolder = fs.mkdtempSync(path.join(os.tmpdir(), 'aavanam-seal-'));
const sealFile = (name) => path.join(sealFolder, name);
const openSealed = (name, options = { key: appKey(1) }) => {
  const db = new NodeConnection(new DatabaseSync(sealFile(name)));
  db.exec('PRAGMA secure_delete = OFF'); // the store must set it (USR-SEA-7)
  return UserStore.open(db, options).catch((e) => {
    db.close();
    throw e;
  });
};
const refusal = (promise) => promise.then(() => 'no error', (e) => e instanceof KeyRefused && e.name);
const inFiles = (what) => fs.readdirSync(sealFolder).some((n) => fs.readFileSync(sealFile(n)).includes(what));
// The parts of the bytes: a part of an erased value can stay when SQLite uses some of its space again.
const partsOf = (b) => Array.from({ length: Math.floor(b.length / 12) }, (_, n) => b.slice(n * 12, n * 12 + 12));
const write = (key, expected, value, sources = []) => ({ key, expected, type: 'sample/text/v1', value: encode(value), sources });
const sealIntent = (request, affects = []) => ({ request, type: 'sample/input/v1', input: encode(SECRET), affects, sources: [] });
const sealCommit = (grant, request, writes, erases = [], intent = 'none') => ({ grant, request, intent, type: 'sample/decision/v1',
  decision: encode(`${SECRET} done`), sources: [], writes, erases: erases.map(([key, expected]) => ({ key, expected })) });
const writer = async (store) => (await store.call('user_acquire', { life: 600 })).grant;
const raw = (name, statement, ...values) => {
  const db = new DatabaseSync(sealFile(name));
  try {
    return db.prepare(statement).all(...values);
  } finally {
    db.close();
  }
};
try {
  // No plain content in a file, before and after an erase (USR-SEA-1, USR-SEA-7)
  let store = await openSealed('a');
  let grant = await writer(store);
  await store.call('user_intent', sealIntent('r1', ['k']));
  const first = await store.call('user_commit', sealCommit(grant, 'r1', [write('k', 0, SECRET), write('empty', 0, '')], [], 'stored'));
  check('a commit of a sealed store', userCode(first) === 'ok' && first.items[0].intent.input === encode(SECRET));
  const both = await store.call('user_get', { reads: [{ key: 'k' }, { key: 'empty' }] });
  check('a sealed store gives its content', JSON.stringify(both.items.map((i) => [i.type, i.value]))
    === JSON.stringify([['sample/text/v1', encode(SECRET)], ['sample/text/v1', '']]));
  const plainTexts = [SECRET, encode(SECRET), 'sample/', ' done', appKey(1)];
  const columns = raw('a', "SELECT value AS b FROM revisions WHERE key = CAST('k' AS BLOB) UNION ALL SELECT input FROM requests UNION ALL SELECT decision FROM requests").map((r) => r.b);
  check('a sealed file has no plain content', !plainTexts.some(inFiles) && columns.length === 3 && columns.every(inFiles));
  check('each seal is in the count', raw('a', 'SELECT seals FROM seal')[0].seals === 4);
  const gone = await store.call('user_commit', sealCommit(grant, 'r2', [], [['k', 1]]));
  check('an erase removes the sealed bytes', userCode(gone) === 'ok' && gone.cleanup === 'complete' && ![...plainTexts, ...columns.flatMap(partsOf)].some(inFiles));

  // A close during an operation: the operation completes, and each later call fails (USR-SEA-9)
  const during = store.call('user_commit', sealCommit(grant, 'r3', [write('m', 0, SECRET)]));
  const closing = store.close();
  const late = store.call('user_info', {});
  check('an operation before the close completes', userCode(await during) === 'ok');
  await closing;
  check('an operation after the close fails', userCode(await late) === 'storage_error' && (await late).cleanup === null && (await late).store_id === null);
  check('a second close is not an error', await store.close().then(() => true));
  check('a change of the key after the close fails', await refusedOpen(() => store.changeKey(appKey(2))));

  // A key that does not agree (USR-SEA-5)
  const plainStore = await openSealed('plain', {});
  await plainStore.close();
  for (const [name, keys] of [['a', [appKey(2), new Uint8Array(0), new Uint8Array(31), 'k'.repeat(32), null, undefined]], ['plain', [appKey(1)]]]) {
    const before = fs.readFileSync(sealFile(name));
    for (const key of keys) check(`the store ${name} refuses the key ${key}`, await refusal(openSealed(name, { key })) === 'KeyRefused');
    if (name === 'a') check('a sealed store needs a key', await refusal(openSealed(name, {})) === 'KeyRefused');
    check(`a refused open does not change the store ${name}`, before.equals(fs.readFileSync(sealFile(name))));
  }
  store = await openSealed('a');
  check('the correct key opens the store again', (await store.call('user_get', { reads: [{ key: 'm' }] })).items[0].value === encode(SECRET));

  // Two calls at one time do not share a transaction.
  const many = await Promise.all([0, 1, 2, 3].map((n) => store.call('user_intent', sealIntent(`p${n}`))));
  check('calls at one time run one after the other', many.every((m, n) => userCode(m) === 'ok' && m.sequence === many[0].sequence + n));

  // A fault while a seal waits
  const held0 = store.fingerprint();
  const realClose = Seal.prototype.close;
  let seals = 0;
  Seal.prototype.close = function close(...args) { return ++seals === 2 ? Promise.reject(new Error('a planted fault')) : realClose.apply(this, args); };
  const broken = await store.call('user_commit', sealCommit(grant, 'r4', [write('x', 0, SECRET), write('y', 0, SECRET)], [['m', 1]]));
  Seal.prototype.close = realClose;
  check('a fault of a seal changes nothing', userCode(broken) === 'storage_error' && store.fingerprint() === held0);
  check('the sealed store is usable after a fault', userCode(await store.call('user_commit', sealCommit(grant, 'r4', [write('x', 0, SECRET)]))) === 'ok');

  // A change of the key (USR-SEA-3, USR-SEA-7)
  const wrapped = raw('a', 'SELECT wrapped FROM seal')[0].wrapped;
  const beforeChange = store.fingerprint();
  check('a change to a short key gives a refusal', await refusal(store.changeKey(new Uint8Array(31))) === 'KeyRefused');
  check('the wrap is in the file before the change', inFiles(wrapped));
  await store.changeKey(appKey(2));
  check('a change of the key removes the earlier wrap and keeps the content', !partsOf(wrapped).some(inFiles) && store.fingerprint() === beforeChange
    && userCode(await store.call('user_list', {})) === 'ok');
  await store.close();
  check('the earlier key does not open the store', await refusal(openSealed('a')) === 'KeyRefused');
  store = await openSealed('a', { key: appKey(2) });
  check('the new key opens the store', userCode(await store.call('user_list', {})) === 'ok');
  await store.close();
  const noKey = await openSealed('plain', {});
  check('a plain store has no key to change', await refusal(noKey.changeKey(appKey(1))) === 'KeyRefused');
  await noKey.close();

  // The file of a different store, with its own key (USR-SEA-3)
  await (await openSealed('b', { key: appKey(3) })).close();
  fs.copyFileSync(sealFile('b'), sealFile('c'));
  check('the file of a different store does not open', await refusal(openSealed('c', { key: appKey(2) })) === 'KeyRefused');

  // A changed content, and a content of a different row (USR-SEA-4, USR-SEA-6)
  const get = ['user_get', { reads: [{ key: 'a' }] }];
  const request = ['user_request', { request: 'r1' }];
  const changes = [["UPDATE revisions SET value = CAST(substr(value, 1, 20) || x'00' || substr(value, 22) AS BLOB)", get],
    ["UPDATE revisions SET value = x'01'", get], ["UPDATE revisions SET value = (SELECT value FROM revisions WHERE key = CAST('b' AS BLOB))", get],
    ["UPDATE revisions SET sources = '[]'", get], ["UPDATE revisions SET request = CAST('r9' AS BLOB)", get],
    ['UPDATE requests SET decision = input', request], ["UPDATE requests SET affects = '[]'", request],
    ["UPDATE requests SET writes = '[]'", request], ['UPDATE requests SET sequence = 7', request]];
  const fill = async (name, key) => {
    const s = await openSealed(name, { key });
    const g = await writer(s);
    await s.call('user_intent', sealIntent('r1', ['a']));
    await s.call('user_commit', sealCommit(g, 'r1', [write('a', 0, SECRET, [{ request: 'r1' }]), write('b', 0, SECRET)], [], 'stored'));
    return [s, g];
  };
  for (const [n, [statement, call]] of changes.entries()) {
    const [s, g] = await fill(`changed-${n}`, appKey(1));
    const good = userCode(await s.call(...call));
    raw(`changed-${n}`, statement);
    const bad = await s.call(...call);
    check(`a changed file gives storage_error: ${statement}`, good === 'ok' && userCode(bad) === 'storage_error' && !JSON.stringify(bad).includes(encode(SECRET)));
    check('an erase reads no content', userCode(await s.call('user_commit', sealCommit(g, 'r2', [], [['a', 1]]))) === 'ok');
    await s.close();
  }

  // A content of a different store for the same row, also with the same key of the application (USR-SEA-4)
  const [one] = await fill('one', appKey(1));
  const [two] = await fill('two', appKey(1));
  raw('two', "UPDATE revisions SET value = ? WHERE key = CAST('a' AS BLOB)", raw('one', "SELECT value FROM revisions WHERE key = CAST('a' AS BLOB)")[0].value);
  check('a content of a different store gives storage_error', userCode(await one.call(...get)) === 'ok' && userCode(await two.call(...get)) === 'storage_error');
  await one.close();
  await two.close();

  // The limit of the seals (USR-SEA-4)
  const [limited, last] = await fill('limit', appKey(1));
  raw('limit', 'UPDATE seal SET seals = ?', 2 ** 32 - 2);
  const beforeLimit = limited.fingerprint();
  const pair = [write('m', 0, 'a'), write('n', 0, 'a')];
  check('a commit above the limit gives seal_limit', userCode(await limited.call('user_commit', sealCommit(last, 'r2', pair))) === 'seal_limit');
  check('an erase above the limit gives seal_limit', userCode(await limited.call('user_commit', sealCommit(last, 'r2', pair, [['a', 1]]))) === 'seal_limit');
  check('the limit is the last check', userCode(await limited.call('user_commit', sealCommit(last, 'r2', [...pair, write('a', 0, 'a')]))) === 'revision_moved');
  check('a refusal at the limit changes nothing', limited.fingerprint() === beforeLimit && raw('limit', 'SELECT seals FROM seal')[0].seals === 2 ** 32 - 2);
  check('the last two seals', userCode(await limited.call('user_commit', sealCommit(last, 'r2', pair.slice(0, 1)))) === 'ok');
  check('an intent above the limit gives seal_limit', userCode(await limited.call('user_intent', sealIntent('r3'))) === 'seal_limit');
  for (const [operation, value] of [['user_ack', { grant: last, request: 'r1' }], ['user_intent', sealIntent('r1', ['a'])], ['user_list', {}], ['user_release', { grant: last }]]) {
    check(`${operation} continues at the limit`, userCode(await limited.call(operation, value)) === 'ok');
  }
  await limited.close();
} finally {
  fs.rmSync(sealFolder, { recursive: true });
}

// The backup file, the erase list and the restore (USR-BAK-1 to USR-BAK-15), on the fixed files of conformance/user-backup/
// and with the cases of tests/test_user_backup.py.
const backupFolder = path.join(ROOT, 'conformance/user-backup');
const fixedJson = (name) => JSON.parse(fs.readFileSync(path.join(backupFolder, name), 'utf8'));
const fixedBody = (name) => fs.readFileSync(path.join(backupFolder, name), 'utf8');
const { exports: exportCases, restores, invalid, refused: refusedInputs } = fixedJson('cases.json');
const { files: fixedFiles, refused: refusedFiles } = fixedJson('files.json');
const un64 = (s) => new Uint8Array(Buffer.from(s, 'base64'));
const to64 = (b) => Buffer.from(b).toString('base64');
const { key: backupKey, file_id: backupId } = fixedFiles[0];
const fileOf = async (body) => to64(await closeFile(un64(backupKey), un64(backupId), [new Uint8Array(Buffer.from(body))]));
const memoryStore = (options) => UserStore.open(new NodeConnection(new DatabaseSync(':memory:')), options);
const exportedBody = async (store) => Buffer.from(await openFile(un64(backupKey), un64((await store.call('user_export', { key: backupKey })).items[0].file))).toString();
const given = (c = {}) => ({ expected_store_id: 'store-a', erase_list: c.erase_list ?? [], newest_generation: c.newest_generation ?? 0 });
const restoreBody = async (store, body, inputs = given()) => store.call('user_restore', { key: backupKey, file: await fileOf(body), ...inputs });
// The code of a refusal that changed nothing and that gave no item
const refusedCode = async (store, call) => {
  const before = store.fingerprint();
  const result = await call;
  return store.fingerprint() === before && result.items.length === 0 && !store.db.inTransaction() ? userCode(result) : 'a change';
};
for (const form of ['plain', 'sealed']) {
  const options = form === 'sealed' ? { key: appKey(1) } : {};
  for (const c of exportCases) {
    const store = await memoryStore(options);
    const grant = await writer(store);
    const steps = [];
    for (const [operation, request] of c.steps) steps.push(userCode(await store.call(operation, 'grant' in request ? { ...request, grant } : request)));
    const before = store.fingerprint();
    const { store_id: id, generation } = await store.call('user_info', {});
    const body = (await exportedBody(store)).replaceAll(generation.id, 'g1').replaceAll(id, 'store-a');
    check(`an export, ${form}: ${c.title}`, steps.every((x) => x === 'ok') && body === fixedBody(c.body) && store.fingerprint() === before);
    check(`an export has no grant, ${form}: ${c.title}`, !body.includes(grant));
  }
  for (const c of restores) {
    const store = await memoryStore(options);
    const old = (await store.call('user_info', {})).generation.id;
    const result = await restoreBody(store, fixedBody(c.body), given(c));
    const body = await exportedBody(store);
    const { id } = result.generation;
    check(`a restore, ${form}: ${c.title}`, userCode(result) === 'ok' && result.cleanup === 'complete' && ![old, 'g1'].includes(id)
      && body.replaceAll(id, 'new') === fixedBody(c.result));
    if (form === 'sealed') {
      const contents = fixedBody(c.body).match(/"value":|"input":|"decision":/g) ?? []; // each content of the body has one seal
      check(`the count of the seals after a restore: ${c.title}`, store.db.get('SELECT seals FROM seal')[0] === contents.length);
    }
    const again = await memoryStore(options);
    const second = await restoreBody(again, body);
    const tail = (b) => b.slice(b.indexOf('\n'));
    check(`a second restore loses nothing, ${form}: ${c.title}`, tail(await exportedBody(again)) === tail(body) && second.generation.number === result.generation.number + 1);
  }
}
for (const c of invalid) {
  let body = fixedBody(c.body);
  for (let n = 0; n < (c.edit ?? []).length; n += 2) body = body.replace(c.edit[n], () => c.edit[n + 1]);
  const lines = body.split(/(?<=\n)/);
  if (c.cut) lines.splice(-c.cut);
  if (c.swap) [lines[c.swap[0]], lines[c.swap[1]]] = [lines[c.swap[1]], lines[c.swap[0]]];
  body = lines.join('');
  const store = await memoryStore();
  check(`a body with a fault: ${c.title}`, body !== fixedBody(c.body) && await refusedCode(store, restoreBody(store, body)) === 'backup_invalid');
}
for (const [title, body] of [['bytes that are not UTF-8', new Uint8Array([255, 10])], ['too many levels', `${'['.repeat(100000)}\n`], ['no line feed', fixedBody('empty.jsonl').trimEnd()]]) {
  const store = await memoryStore();
  check(`a body with a fault: ${title}`, await refusedCode(store, restoreBody(store, body)) === 'backup_invalid');
}
{ // Each line is one object (USR-BAK-2)
  const lines = fixedBody('before.jsonl').split(/(?<=\n)/);
  for (let n = 0; n < lines.length; n += 1) {
    const codes = [];
    for (const value of ['null', 'true', '1', '"a"', '[]', '[null]']) {
      const store = await memoryStore();
      codes.push(await refusedCode(store, restoreBody(store, lines.with(n, `${value}\n`).join(''))));
    }
    check(`line ${n + 1} of a body is not an object`, codes.every((code) => code === 'backup_invalid'), codes.join());
  }
}
for (const c of refusedInputs) {
  const store = await memoryStore();
  check(`inputs with a fault: ${c.title}`, await refusedCode(store, restoreBody(store, fixedBody('before.jsonl'), c.inputs)) === c.reason);
}
for (const c of fixedFiles) {
  const body = new Uint8Array(Buffer.from(fixedBody(c.body)));
  check(`the bytes of a file: ${c.title}`, to64(await closeFile(un64(c.key), un64(c.file_id), [body.subarray(0, 9), body.subarray(9)])) === c.file);
  check(`the body of a file: ${c.title}`, to64(await openFile(un64(c.key), un64(c.file))) === to64(body));
}
for (const c of refusedFiles) {
  const store = await memoryStore({ key: appKey(1) });
  check(`a file with a fault: ${c.title}`, await refusedCode(store, store.call('user_restore', { key: c.key, file: c.file, ...given() })) === c.reason);
}
{ // A change of each byte (USR-BAK-12)
  const file = un64(fixedFiles.find((c) => c.body === 'empty.jsonl').file);
  const codes = await Promise.all([...file].map((b, n) => {
    const changed = file.slice();
    changed[n] = b ^ 128;
    return openFile(un64(backupKey), changed).then(() => 'no error', (e) => e.reasons[0].code);
  }));
  check('a change of each byte of a file is refused', codes.every((code, n) => code === (n < 22 ? 'unknown_backup_format' : 'backup_refused')));
}
{ // The order of the checks and the limit (USR-BAK-4, USR-BAK-7)
  const body = fixedBody('before.jsonl');
  const wrong = { ...given(), expected_store_id: 'store-b' };
  const held = await memoryStore();
  await writer(held);
  const used = await memoryStore();
  await restoreBody(used, body);
  const readOnly = await memoryStore();
  const own = await readOnly.call('user_info', {});
  await readOnly.call('user_supersede', { store_id: own.store_id, generation: { number: 2, id: 'g' } });
  for (const store of [held, used, readOnly]) {
    store.mostBody = 1;
    check('the form is the first check', await refusedCode(store, restoreBody(store, '', {})) === 'field_count');
    check('a new store is the second check', await refusedCode(store, restoreBody(store, 'xx')) === 'store_not_empty');
  }
  const small = await memoryStore();
  small.mostBody = 1;
  check('the size is before the body', await refusedCode(small, restoreBody(small, 'xx', wrong)) === 'backup_too_large');
  check('the format is before the size', await refusedCode(small, small.call('user_restore', { key: backupKey, file: to64(new Uint8Array(200)), ...wrong })) === 'unknown_backup_format');
  small.mostBody = body.length - 1;
  check('the body is before the store ID', await refusedCode(small, restoreBody(small, 'xx', wrong)) === 'backup_invalid');
  check('a body above the limit', await refusedCode(small, restoreBody(small, body)) === 'backup_too_large');
  small.mostBody = body.length;
  check('a body at the limit', userCode(await restoreBody(small, body)) === 'ok');
  small.mostBody = BACKUP_LIMIT;
  const size = (await exportedBody(small)).length;
  small.mostBody = size;
  check('an export at the limit', userCode(await small.call('user_export', { key: backupKey })) === 'ok');
  small.mostBody = size - 1;
  check('an export above the limit', await refusedCode(small, small.call('user_export', { key: backupKey })) === 'backup_too_large');
  check('the limit of a body', BACKUP_LIMIT === 256 * 1024 * 1024);
}
{ // A restore is not an operation of the writer role, so it does not record the end of a life (USR-WRT-5, USR-BAK-7)
  let now = 1e12;
  const store = await memoryStore({ clock: () => now });
  await store.call('user_acquire', { life: 60 });
  now += 59999;
  check('a writer stops a restore', userCode(await restoreBody(store, fixedBody('before.jsonl'))) === 'store_not_empty');
  now += 1;
  check('a writer stops a restore also after its life', userCode(await restoreBody(store, fixedBody('before.jsonl'))) === 'store_not_empty');
  await store.call('user_acquire', { life: 60 });
  now += 60000;
  check('an operation of the writer role records the end of the life', userCode(await store.call('user_release', { grant: 'g' })) === 'writer_lost');
  check('a restore after the record', userCode(await restoreBody(store, fixedBody('before.jsonl'))) === 'ok');
}
{ // More records than one read of an export, and the file ID (USR-BAK-3, USR-BAK-14)
  const store = await memoryStore({ key: appKey(1) });
  const grant = await writer(store);
  const names = Array.from({ length: 600 }, (_, n) => `k${n}`);
  await store.call('user_commit', sealCommit(grant, 'r', names.map((k) => write(k, 0, k))));
  for (const k of [...names, '\uffee', '\u{1f600}']) await store.call('user_intent', sealIntent(k)); // the last two have a different order in UTF-16
  const all = checked(new Uint8Array(Buffer.from(await exportedBody(store))));
  check('an export of many records', all.revisions.length === 600 && all.requests.length === 603 && userCode(await restoreBody(await memoryStore(), await exportedBody(store), { ...given(), expected_store_id: all.head.store_id })) === 'ok');
  const [one, two] = [await store.call('user_export', { key: backupKey }), await store.call('user_export', { key: backupKey })].map((x) => x.items[0]);
  const same = (await store.call('user_export', { key: backupKey, file_id: one.file_id })).items[0];
  check('a random file ID, and equal files for one file ID', one.file_id !== two.file_id && same.file === one.file);
}
{ // A fault in a restore into a sealed store: the earlier data key stays
  const store = await memoryStore({ key: appKey(1) });
  const before = store.fingerprint();
  const wrapped = to64(store.db.get('SELECT wrapped FROM seal')[0]);
  const { putErase } = store;
  store.putErase = () => { throw new Error('a planted fault'); };
  const broken = await restoreBody(store, fixedBody('erased.jsonl'));
  store.putErase = putErase;
  check('a fault in a restore changes nothing', userCode(broken) === 'storage_error' && broken.cleanup === null && store.fingerprint() === before
    && to64(store.db.get('SELECT wrapped FROM seal')[0]) === wrapped);
  check('the sealed store is usable after the fault', userCode(await store.call('user_intent', sealIntent('r'))) === 'ok'
    && userCode(await store.call('user_request', { request: 'r' })) === 'ok');
  const again = await UserStore.open(store.db, { key: appKey(1) });
  check('the content from after the fault has the data key of the file', userCode(await again.call('user_request', { request: 'r' })) === 'ok');
}
const moveFolder = fs.mkdtempSync(path.join(os.tmpdir(), 'aavanam-backup-'));
try { // The files of a sealed store, and the move of the writer (USR-BAK-1, USR-BAK-13, USR-WRT-7)
  const file = (name) => path.join(moveFolder, name);
  const open = (name, options) => UserStore.open(new NodeConnection(new DatabaseSync(file(name))), options);
  const keys = { first: { key: appKey(1) }, second: { key: appKey(2) }, plain: {} };
  const first = await open('first', keys.first);
  const oldWrap = first.db.get('SELECT wrapped FROM seal')[0];
  const restored = await restoreBody(first, fixedBody('before.jsonl'));
  const moved = (await first.call('user_export', { key: backupKey })).items[0].file;
  const content = Buffer.concat(fs.readdirSync(moveFolder).map((n) => fs.readFileSync(file(n))));
  check('the files have no key, no plain content and no earlier data key', userCode(restored) === 'ok'
    && ![un64(backupKey), 'north', 'weekly', 'sample/text/v1', ...partsOf(oldWrap)].some((x) => content.includes(x)));
  for (const name of ['second', 'plain']) {
    const store = await open(name, keys[name]);
    const result = await store.call('user_restore', { key: backupKey, file: moved, ...given() });
    check(`a file of a sealed store in the store ${name}`, userCode(result) === 'ok' && result.generation.number === restored.generation.number + 1);
    await first.call('user_supersede', { store_id: 'store-a', generation: name === 'second' ? result.generation : { number: 9, id: 'g9' } });
    await store.close();
  }
  await first.close();
  const version = new DatabaseSync(file('first'));
  check('a read-only store has a different form version', version.prepare('PRAGMA user_version').get().user_version === 28105);
  version.close();
  check('a wrong key does not open a read-only store', await refusal(open('first', keys.second)) === 'KeyRefused');
  const again = await open('first', keys.first);
  const info = await again.call('user_info', {});
  check('a read-only store stays read only after an open', info.superseded_by.number === 9 && userCode(await again.call('user_acquire', { life: 60 })) === 'store_superseded');
  check('a read-only store has its content and an export', (await again.call('user_get', { reads: [{ key: 'home-branch' }] })).items[0].value === 'bm9ydGg='
    && userCode(await again.call('user_export', { key: backupKey })) === 'ok');
  check('a read-only store does not open as a device store', await refusedOpen(() => new Store(again.db)));
  await again.close();

  // The Python reference reads a file of this module, and this module reads a file of the Python reference.
  const python389 = (script, input) => JSON.parse(execFileSync('python3', ['-B', '-c', `import json, sys
sys.path[:0] = [${JSON.stringify(path.join(ROOT, 'src'))}]
from aavanam.user import UserStore
given = json.load(sys.stdin)
store = UserStore()
${script}`], { input: JSON.stringify(input), encoding: 'utf8' }));
  const there = python389("one = store.call('user_restore', given)\ntwo = store.call('user_export', {'key': given['key']})\nprint(json.dumps([one, two, store.call('user_list', {})]))",
    { key: backupKey, file: moved, ...given() });
  const here = await memoryStore({ key: appKey(3) });
  const back = await here.call('user_restore', { key: backupKey, file: there[1].items[0].file, ...given() });
  check('the Python reference restores a file of this module', there[0].status === 'ok' && there[0].store_id === 'store-a');
  check('this module restores a file of the Python reference', userCode(back) === 'ok'
    && canonical((await here.call('user_list', {})).items) === canonical(there[2].items));
} finally {
  fs.rmSync(moveFolder, { recursive: true });
}

console.log(`${checks - failed} passed, ${failed} failed`);
process.exit(failed ? 1 : 0);
