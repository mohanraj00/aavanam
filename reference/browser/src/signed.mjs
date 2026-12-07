// The signed bundle profile on a device store (document 26): the form of a statement and of a key set, the
// signature check, the trust state and its two operations, and the import checks of SGN-IMP-2 and SGN-IMP-4.

import { canonical, digest, isIjson, isObject, parse, revision } from './jsontext.mjs';
import * as d from './descriptors.mjs';
import {
  encodeUtf8, envelope, fail, failRefs, fromB64, isCount, isDigests, isFilter, isRefs, isText, strict, toB64,
} from './common.mjs';
import { operations, Store } from './store.mjs';
import { keysWithin, signedHooks, unique } from './imports.mjs';
import { validPublicKey, verify } from './ed25519.mjs';

const { has, keysAre } = d;

const STATEMENT_FORMAT = 'aavanam-root-statement/v1'; // SGN-STM-1
const KEYS_FORMAT = 'aavanam-statement-keys/v1'; // SGN-KEY-4
const MAX_VERSION = 2 ** 53 - 1; // the highest version of a key set (SGN-KEY-4)
const TIME = /^([0-9]{4})-([0-9]{2})-([0-9]{2})T([0-9]{2}):([0-9]{2}):([0-9]{2})Z$/;

// A UTC time `YYYY-MM-DDTHH:MM:SSZ`: a valid date and time, with a year from 0001 and a second to 59 (SGN-STM-1).
function isTime(value) {
  const m = typeof value === 'string' ? TIME.exec(value) : null;
  if (!m) return false;
  const [y, mo, da, h, mi, s] = m.slice(1).map(Number);
  if (y < 1 || mo < 1 || mo > 12 || da < 1 || h > 23 || mi > 59 || s > 59) return false;
  const leap = (y % 4 === 0 && y % 100 !== 0) || y % 400 === 0;
  return da <= [31, leap ? 29 : 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31][mo - 1];
}

// The bytes of a value that is the base64 encoding of `size` bytes, or null. The text is the encoding of its
// bytes, so a text with unused bits that are not 0 gives null (SGN-SIG-3).
function coded(value, size) {
  if (typeof value !== 'string' || value.length !== 4 * Math.ceil(size / 3)) return null;
  const data = fromB64(value);
  return data !== null && data.length === size && toB64(data) === value ? data : null;
}

export const isPublicKey = (value) => {
  const data = coded(value, 32);
  return data !== null && validPublicKey(data);
};
const isSignature = (value) => coded(value, 64) !== null;
const isKeyId = (value) => isText(value) && [...value].length >= 1 && [...value].length <= 128; // SGN-KEY-1

// The form of a statement (SGN-STM-1).
function isStatement(value) {
  return isObject(value) && keysWithin(value, ['format', 'roots', 'time', 'key_id', 'signature'], ['base', 'filter', 'withheld', 'requires'])
    && isIjson(value) && value.format === STATEMENT_FORMAT && isRefs(value.roots)
    && (!has(value, 'base') || isRefs(value.base)) && (!has(value, 'filter') || isFilter(value.filter))
    && (!has(value, 'withheld') || isDigests(value.withheld)) && (!has(value, 'requires') || isDigests(value.requires))
    && isTime(value.time) && isKeyId(value.key_id) && isSignature(value.signature);
}

// The form of a key set document (SGN-KEY-4).
function isKeySet(value) {
  if (!(isObject(value) && keysWithin(value, ['format', 'version', 'keys', 'signature'], ['compromised', 'root']) && isIjson(value)
    && value.format === KEYS_FORMAT && isCount(value.version, 1) && value.version <= MAX_VERSION
    && Array.isArray(value.keys) && isSignature(value.signature) && (!has(value, 'root') || isPublicKey(value.root)))) return false;
  if (!value.keys.every((k) => keysAre(k, ['key_id', 'public_key']) && isKeyId(k.key_id) && isPublicKey(k.public_key))) return false;
  const ids = value.keys.map((k) => k.key_id);
  if (!unique(ids)) return false;
  if (!has(value, 'compromised')) return true;
  const marks = value.compromised;
  return Array.isArray(marks) && marks.length > 0 && marks.every(isKeyId) && unique(marks) && !marks.some((m) => ids.includes(m));
}

// The signed bytes: the `format`, one line feed byte, then the RFC 8785 form of the object without `signature`
// (SGN-SIG-1).
function signedBytes(value) {
  const rest = Object.create(null);
  for (const k of Object.keys(value)) if (k !== 'signature') rest[k] = value[k];
  return encodeUtf8(value.format + '\n' + canonical(rest));
}

// The check of SGN-SIG-2 for a signed object and the text of a public key.
export function signaturePasses(value, publicKey) {
  const key = coded(publicKey, 32);
  const signature = coded(value.signature, 64);
  return key !== null && signature !== null && verify(key, signedBytes(value), signature);
}

const sameList = (a, b) => a === b || (Array.isArray(a) && Array.isArray(b) && a.length === b.length && a.every((x, i) => x === b[i]));

// A statement is the statement of a bundle (SGN-STM-2).
function isStatementOf(statement, bundle) {
  return sameList(statement.roots, bundle.roots)
    && ['base', 'filter', 'withheld'].every((f) => has(statement, f) === has(bundle, f))
    && sameList(statement.base, bundle.base) && sameList(statement.withheld, bundle.withheld)
    && (!has(statement, 'filter') || canonical(statement.filter) === canonical(bundle.filter));
}

// The trust state: `root` is the root key, `keys` is the text of the key set document, and `compromised` is the
// text of the list of the key IDs with a compromise mark (SGN-KEY-1).
Store.prototype.trust = function trust() {
  const out = Object.create(null);
  for (const [k, v] of this.db.all('SELECT key, value FROM statement_trust')) out[k] = v;
  return out;
};

// The checks of SGN-IMP-2, in their order. The first check that fails stops the import.
Store.prototype.statementChecks = function statementChecks(bundle) {
  const trust = this.trust();
  if (!has(bundle, 'statement')) {
    if (has(trust, 'root')) throw fail('statement_required'); // rule 2
    return; // rule 1: the import of the base profile
  }
  const statement = bundle.statement;
  if (!has(trust, 'root')) throw fail('trust_root_absent'); // rule 3
  if (parse(trust.compromised ?? '[]').includes(statement.key_id)) throw fail('compromised_key'); // rule 4
  const keys = new Map(has(trust, 'keys') ? parse(trust.keys).keys.map((k) => [k.key_id, k.public_key]) : []);
  if (!keys.has(statement.key_id)) throw fail('unknown_key'); // rule 5
  if (!signaturePasses(statement, keys.get(statement.key_id))) throw fail('signature_invalid'); // rule 6
  if (!isStatementOf(statement, bundle)) throw fail('statement_mismatch'); // rule 7
};

// SGN-IMP-4: each descriptor of the bundle is in the signed set, and a descriptor of the signed set names each
// payload digest of the bundle.
function signedContent(statement, checked, data) {
  const batch = new Map(checked.map((c) => [revision(c), c]));
  const reached = new Set();
  const todo = statement.roots.filter((r) => batch.has(r));
  while (todo.length) {
    const ref = todo.pop();
    if (reached.has(ref)) continue;
    reached.add(ref);
    for (const [, t] of d.references(batch.get(ref))) if (batch.has(t)) todo.push(t);
  }
  const named = new Set([...reached].flatMap((r) => d.payloads(batch.get(r)).map((p) => p.digest)));
  const outside = d.sortedCp([...batch.keys()].filter((r) => !reached.has(r)));
  if (outside.length || [...data.keys()].some((k) => !named.has(k))) throw failRefs(['unsigned_content'], outside);
}

operations.declare_statement_root = function declareStatementRoot(request) {
  strict(request, { root_key: [true, isPublicKey] }); // SGN-KEY-2
  this.transaction(() => {
    const root = this.trust().root; // SGN-KEY-3
    if (root === undefined) this.db.run("INSERT INTO statement_trust VALUES ('root', ?)", [request.root_key]);
    else if (root !== request.root_key) throw fail('root_mismatch');
  });
  return envelope('declare_statement_root', 'ok', [], []);
};

operations.rotate_statement_keys = function rotateStatementKeys(request) {
  strict(request, { key_set: [true, () => true] }); // SGN-KEY-4: unknown_field, then field_count
  const document = request.key_set;
  if (!isKeySet(document)) throw fail('field_type');
  this.transaction(() => { // the checks of SGN-KEY-6, in their order
    const trust = this.trust();
    if (!has(trust, 'root')) throw fail('trust_root_absent'); // rule 1
    const text = canonical(document);
    if (trust.keys === text) return; // rule 2: the store accepted these bytes before
    if (!signaturePasses(document, trust.root)) throw fail('signature_invalid'); // rule 3
    if (document.version <= (has(trust, 'keys') ? parse(trust.keys).version : 0)) throw fail('key_set_version'); // rule 4
    const marks = d.sortedCp(new Set([...parse(trust.compromised ?? '[]'), ...(document.compromised ?? [])]));
    const rows = [['keys', text]];
    if (marks.length) rows.push(['compromised', canonical(marks)]);
    if (has(document, 'root')) rows.push(['root', document.root]);
    for (const row of rows) this.db.run('INSERT OR REPLACE INTO statement_trust VALUES (?, ?)', row); // SGN-KEY-5
  });
  return envelope('rotate_statement_keys', 'ok', [], []);
};

// The entry of a statement with `requires` (SGN-SET-5): its digest, and each value one time and in order.
function requirement(statement) {
  if (!has(statement, 'requires')) return null;
  return [digest(signedBytes(statement)), d.sortedCp(new Set(statement.roots)), d.sortedCp(new Set(statement.requires))];
}

Object.assign(signedHooks, { isStatement, signedContent, requirement });
