// Unit tests: SHA-256 against node:crypto, the JSON form checks, the kind
// table against the table of the Python reference store, and the Ed25519 checks with each case of
// conformance/signature-cases.json. Exit 1 if a test fails.
//
//   node reference/browser/test/unit.mjs

import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { DatabaseSync } from 'node:sqlite';
import crypto from 'node:crypto';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { sha256 } from '../src/sha.mjs';
import { canonical, isIjson, parse } from '../src/jsontext.mjs';
import { failList } from '../src/common.mjs';
import { COMMON, KINDS } from '../src/kinds.mjs';
import { cpCompare } from '../src/descriptors.mjs';
import { Unchecked, validPublicKey, verify } from '../src/ed25519.mjs';
import { isPublicKey, signaturePasses } from '../src/signed.mjs';
import { Pending } from '../src/common.mjs';
import { NodeConnection } from '../src/db.mjs';
import { Store } from '../src/index.mjs';
import { indexText } from '../src/reads.mjs';
import { stepPayloads } from '../src/store.mjs';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../..');
let failed = 0;
const check = (name, good) => {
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
  check(`sha256 of ${n} bytes`, hex(sha256(data)) === crypto.createHash('sha256').update(data).digest('hex'));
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

console.log(failed ? `${failed} failed` : 'all unit tests passed');
process.exit(failed ? 1 : 0);
