// Unit tests of the modules that need no SQLite: SHA-256 against node:crypto, the JSON form checks, and the
// kind table against the table of the Python reference store. Exit 1 if a test fails.
//
//   node reference/browser/test/unit.mjs

import { execFileSync } from 'node:child_process';
import crypto from 'node:crypto';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { sha256 } from '../src/sha.mjs';
import { canonical, isIjson, parse } from '../src/jsontext.mjs';
import { failList } from '../src/common.mjs';
import { COMMON, KINDS } from '../src/kinds.mjs';
import { cpCompare } from '../src/descriptors.mjs';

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

console.log(failed ? `${failed} failed` : 'all unit tests passed');
process.exit(failed ? 1 : 0);
