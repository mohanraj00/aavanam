// The backup file of a user store, the erase list and the restore (document 28, USR-BAK-1 to USR-BAK-15), with the HMAC,
// the HKDF and the AES-256-GCM of Web Crypto. The body is in plain form, so this module gives it only to a test.

import { canonical, decode, FormError, isObject, parse } from './jsontext.mjs';
import { Failure, fromB64, toB64 } from './common.mjs';
import { cpCompare, has } from './descriptors.mjs';
import { inOrder, joined, random, u32 } from './userseal.mjs';
import { atLeast, below, check, data, Entries, ERASE, GENERATION, nested, oneOf, refuse, SOURCES, text, textSet } from './userform.mjs';

export const BACKUP_LIMIT = 268435456; // the bytes of a body (USR-BAK-4)
const BODY_FORMAT = 'aavanam-user-backup-body/v1';
const PAGE = 256; // the records that an export reads at one time

const encoder = new TextEncoder();
const utf8 = (s) => encoder.encode(s);
const FILE_FORMAT = utf8('aavanam-user-backup/v1'); // the first bytes of a file (USR-BAK-11)
const ID_SIZE = 16;
const HEADER_SIZE = FILE_FORMAT.length + ID_SIZE;
const S_SIZE = 32;
const START = HEADER_SIZE + S_SIZE; // of the ciphertext
const TAG_SIZE = 16;
const AROUND = START + TAG_SIZE; // the bytes of a file that are not of the body

// The cipher (USR-BAK-12)

const MAC_INFO = utf8('aavanam-user-backup/v1 mac');
const FILE_INFO = utf8('aavanam-user-backup/v1 file');
const MAC = { name: 'HMAC', hash: 'SHA-256', length: 256 };
const derived = (base, salt, info, algorithm, uses) =>
  crypto.subtle.deriveKey({ name: 'HKDF', hash: 'SHA-256', salt, info }, base, algorithm, false, uses);
const macKey = (base) => derived(base, new Uint8Array(0), MAC_INFO, MAC, ['sign', 'verify']);
const fileKey = (base, s) => derived(base, s, FILE_INFO, { name: 'AES-GCM', length: 256 }, ['encrypt', 'decrypt']);
// The key of each file is different, so the nonce is constant.
const cipher = (header, s) => ({ name: 'AES-GCM', iv: new Uint8Array(12), additionalData: joined([header, s]) });

// The key of a backup, which no script can export. `raw` is a copy, and this removes its bytes.
async function baseKey(raw) {
  try {
    return await crypto.subtle.importKey('raw', raw, 'HKDF', false, ['deriveKey']);
  } finally {
    raw.fill(0);
  }
}

// The input of the synthetic value. `parts` are the parts of the body.
const macInput = (header, parts) => joined([u32(header.length), header, u32(parts.reduce((n, p) => n + p.length, 0)), ...parts]);

// The file of a body
export async function closeFile(key, fileId, parts) {
  const base = await baseKey(key);
  const header = joined([FILE_FORMAT, fileId]);
  const input = macInput(header, parts);
  const s = new Uint8Array(await crypto.subtle.sign('HMAC', await macKey(base), input));
  const body = input.subarray(HEADER_SIZE + 8);
  return joined([header, s, new Uint8Array(await crypto.subtle.encrypt(cipher(header, s), await fileKey(base, s), body))]);
}

// The body of a file, after the checks of the file (USR-BAK-7, steps 3 to 5)
export async function openFile(key, file, most = BACKUP_LIMIT) {
  const base = await baseKey(key);
  if (!FILE_FORMAT.every((b, n) => file[n] === b)) throw refuse('unknown_backup_format');
  if (file.length > most + AROUND) throw refuse('backup_too_large');
  if (file.length < AROUND) throw refuse('backup_refused');
  const header = file.subarray(0, HEADER_SIZE);
  const s = file.subarray(HEADER_SIZE, START);
  const plain = await crypto.subtle.decrypt(cipher(header, s), await fileKey(base, s), file.subarray(START)).catch(() => null);
  const body = plain && new Uint8Array(plain);
  // `verify` compares in constant time.
  if (!body || !await crypto.subtle.verify('HMAC', await macKey(base), s, macInput(header, [body]))) throw refuse('backup_refused');
  return body;
}

// The body (USR-BAK-2, USR-BAK-3)

const withSets = (value) => value && Object.fromEntries(Object.entries(value).map(([k, v]) => [k, k === 'sources' || k === 'affects' ? inOrder(v) : v]));

// One line. The entries of a set are in the order of the bytes of their encoding.
function line(record) {
  const out = withSets(record);
  for (const name of ['intent', 'receipt']) if (has(out, name)) out[name] = withSets(out[name]);
  return utf8(`${canonical(out)}\n`);
}

// The lines of one state of the store
async function bodyOf(store) {
  const { storeId, generation, sequence, lastNumber } = store.head;
  const count = (table) => store.db.get(`SELECT count(*) FROM ${table}`)[0];
  const lines = [];
  let size = 0;
  const add = (record) => {
    const bytes = line(record);
    size += bytes.length;
    if (size > store.mostBody) throw refuse('backup_too_large');
    lines.push(bytes);
  };
  add({ format: BODY_FORMAT, store_id: storeId, generation, sequence, last_number: lastNumber,
    revisions: count('revisions'), requests: count('requests'), erases: count('erases') });
  for await (const record of store.everything(PAGE)) add(record);
  return lines;
}

// The item of `user_export` (USR-BAK-14)
export async function exported(store, request) {
  const fileId = has(request, 'file_id') ? fromB64(request.file_id) : random(ID_SIZE);
  const file = await closeFile(fromB64(request.key), fileId, await bodyOf(store));
  return { file_id: toB64(fileId), file: toB64(file) };
}

// The check of a body (USR-BAK-5)

const CHANGES = new Entries(() => [{ key: text, revision: atLeast(1) }]);
const orNull = (test) => (v) => v === null || test(v);
const HEAD = [{ format: oneOf(BODY_FORMAT), store_id: text, generation: GENERATION, sequence: below(0), last_number: atLeast(0),
  revisions: atLeast(0), requests: atLeast(0), erases: atLeast(0) }];
const LIVE = [{ key: text, revision: atLeast(1), state: oneOf('live'), type: text, value: data, sources: SOURCES, request: text }];
const ERASED = [{ key: text, revision: atLeast(1), state: oneOf('erased') }];
const INTENT = [{ type: text, input: data, affects: textSet(0, text), sources: SOURCES }];
const RECEIPT = [{ type: text, decision: data, sources: SOURCES, writes: CHANGES, erases: CHANGES, sequence: atLeast(1), generation: GENERATION }];
const REQUEST = [{ request: text, number: orNull(atLeast(1)), state: oneOf('open', 'committed', 'acknowledged'),
  intent: orNull(nested(INTENT)), receipt: orNull(nested(RECEIPT)) }];
const ERASED_REQUEST = [{ request: text, number: orNull(atLeast(1)), state: oneOf('erased') }];

function demand(fact) {
  if (!fact) throw refuse('backup_invalid');
}

const nameOf = (s) => has(s, 'request') ? canonical([s.request]) : canonical([s.key, s.revision]);

// The highest revision of each key in a list of erase entries
function highest(entries) {
  const out = new Map();
  for (const e of entries) out.set(e.key, Math.max(e.revision, out.get(e.key) ?? 0));
  return out;
}

// The records of the lines. Each line must have the one encoding of its record.
function records(body) {
  const read = (at, form) => {
    const end = body.indexOf(10, at);
    demand(end >= 0);
    const bytes = body.subarray(at, end + 1);
    const record = parse(decode(bytes.subarray(0, -1)));
    demand(isObject(record));
    check(record, form(record));
    const same = line(record);
    demand(same.length === bytes.length && same.every((b, n) => b === bytes[n]));
    return [record, end + 1];
  };
  try {
    let [head, at] = read(0, () => HEAD);
    const group = (count, form) => {
      const out = [];
      while (out.length < count) {
        const [record, next] = read(at, form);
        out.push(record);
        at = next;
      }
      return out;
    };
    const either = (live, erased) => (r) => r.state === 'erased' ? erased : live;
    const revisions = group(head.revisions, either(LIVE, ERASED));
    const requests = group(head.requests, either(REQUEST, ERASED_REQUEST));
    const erases = group(head.erases, () => [ERASE]);
    demand(at === body.length);
    return { head, revisions, requests, erases };
  } catch (e) {
    // A RangeError is a value with too many levels.
    if (e instanceof Failure || e instanceof FormError || e instanceof RangeError) throw refuse('backup_invalid');
    throw e;
  }
}

export function checked(body) {
  const all = records(body);
  const { head, revisions, requests, erases } = all;
  const ordered = (list, compare) => list.every((r, n) => n === 0 || compare(list[n - 1], r) < 0);
  demand(ordered(revisions, (a, b) => cpCompare(a.key, b.key) || a.revision - b.revision));
  demand(ordered(requests, (a, b) => cpCompare(a.request, b.request)));
  demand(erases.every((e, n) => n === 0 || erases[n - 1].sequence <= e.sequence));
  demand(new Set(erases.map(canonical)).size === erases.length);

  const numbers = new Set(requests.map((r) => r.number).filter((n) => n !== null));
  demand(numbers.size === head.last_number && requests.every((r) => r.number === null || r.number <= head.last_number));
  demand(requests.filter((r) => r.number !== null).length === numbers.size);

  const state = new Map([...revisions.map((r) => [nameOf({ key: r.key, revision: r.revision }), r.state]), ...requests.map((r) => [nameOf(r), r.state])]);
  const sourcesAreThere = (part) => demand(part.sources.every((s) => (state.get(nameOf(s)) ?? 'erased') !== 'erased'));
  for (const r of requests) {
    if (r.state === 'erased') continue;
    demand((r.number === null) === (r.intent === null) && (r.receipt === null) === (r.state === 'open') && (r.intent || r.receipt));
    for (const part of [r.intent, r.receipt]) if (part) sourcesAreThere(part);
  }
  const named = new Set(erases.map(nameOf));
  const top = highest(erases);
  revisions.forEach((r, n) => {
    const before = n > 0 && revisions[n - 1].key === r.key ? revisions[n - 1].revision : 0;
    demand(r.revision === before + 1 || r.state === 'erased' && named.has(nameOf(r)));
    if (r.state === 'erased') return;
    demand((state.get(nameOf({ request: r.request })) ?? 'open') !== 'open' && r.revision > (top.get(r.key) ?? 0));
    sourcesAreThere(r);
  });
  demand(erases.every((e) => e.sequence <= head.sequence && e.generation.number <= head.generation.number));
  demand([...top].every(([key, revision]) => state.has(nameOf({ key, revision }))));
  return all;
}

// The restore (USR-BAK-7, USR-BAK-8). Each check is before the first write.
export async function restore(store, request) {
  const { head: own } = store;
  if (own.sequence !== 0 || own.writer !== null || own.supersededBy) throw refuse('store_not_empty');
  const state = checked(await openFile(fromB64(request.key), fromB64(request.file), store.mostBody));
  const { head, revisions, requests, erases } = state;
  const listed = request.erase_list;
  if ([request.expected_store_id, ...listed.map((e) => e.store_id)].some((id) => id !== head.store_id)) throw refuse('store_mismatch');
  const most = (first, rest) => rest.reduce((a, b) => Math.max(a, b), first); // no spread: a list can be long
  const number = 1 + most(Math.max(head.generation.number, request.newest_generation), listed.map((e) => e.generation.number));
  const sequence = 1 + most(head.sequence, listed.map((e) => e.sequence));
  const seals = revisions.filter((r) => r.state === 'live').length + requests.reduce((n, r) => n + Boolean(r.intent) + Boolean(r.receipt), 0);
  await store.become({ storeId: head.store_id, number, sequence, lastNumber: head.last_number }, seals);

  for (const r of revisions) await (r.state === 'live' ? store.putRevision(r.key, r.revision, r) : store.putErased(r));
  for (const r of requests) await store.putRequest(r);
  for (const e of erases) store.putErase(e);

  const done = highest(erases);
  const last = new Map([...highest(listed)].filter(([key, revision]) => (done.get(key) ?? 0) < revision)); // steps 2 and 3
  const short = [...last].filter(([key, revision]) => store.current(key) < revision).map(([key, revision]) => ({ key, revision }));
  store.erase(store.walk(last), new Set(short.map((e) => e.key))); // steps 4 and 6
  short.forEach((e) => store.putErased(e)); // step 5

  const have = new Set(erases.map(canonical));
  const added = new Map(listed.map(({ key, revision, sequence: at, generation }) => ({ key, revision, sequence: at, generation }))
    .map((e) => [canonical(e), e]).filter(([name]) => !have.has(name)));
  const order = (a, b) => a.sequence - b.sequence || a.generation.number - b.generation.number || cpCompare(a.generation.id, b.generation.id)
    || cpCompare(a.key, b.key) || a.revision - b.revision;
  [...added.values()].sort(order).forEach((e) => store.putErase(e)); // step 7
}
