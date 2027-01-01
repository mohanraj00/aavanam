// A user store of document 28 for a web browser: the changed records of one user, with an erase. It is separate from
// the device store of store.mjs: a different file, different operations and no shared table (USR-PRF-1, USR-ISO-3).
//
// The store has one SQLite connection, and it runs one call at a time. A grant loses the writer role only at its
// release or at the end of its life: the store does not see the end of a holder (USR-WRT-5).

import { canonical, isObject, parse, validString } from './jsontext.mjs';
import { Failure, firstStatus, fromB64, item, ok, reason, REASON_STATUS, RESERVED, toB64, Unparsed } from './common.mjs';
import { has, isInt } from './descriptors.mjs';
import { USER_PROFILE } from './kinds.mjs';
import { OPERATIONS, USER_FORM } from './store.mjs';

// The reason table of the profile (USR-PRF-2)
export const USER_REASONS = {
  unknown_user_key: 'not_found', unknown_revision: 'not_found', record_erased: 'not_found', unknown_request: 'not_found',
  request_erased: 'not_found', intent_missing: 'not_found', receipt_missing: 'not_found', source_missing: 'not_found',
  source_erased: 'incompatible', request_conflict: 'incompatible', revision_moved: 'incompatible', number_moved: 'incompatible',
  writer_busy: 'incompatible', writer_lost: 'incompatible', repeated_key: 'failed',
  store_not_empty: 'incompatible', store_mismatch: 'incompatible', backup_too_large: 'failed', backup_invalid: 'failed',
};
const STATUS = { ...REASON_STATUS, ...USER_REASONS };
const STATES = ['open', 'committed', 'acknowledged', 'erased'];

// A key, a type and a request key are UTF-8 bytes in a BLOB, because the SQLite build reads a text column only up to
// its first NUL. The order of the bytes is the order of USR-REC-5. Each other text column has JSON or a fixed word.
const SCHEMA = `
CREATE TABLE store (one INTEGER PRIMARY KEY CHECK (one = 1), store_id TEXT NOT NULL, generation INTEGER NOT NULL,
  generation_id TEXT NOT NULL, sequence INTEGER NOT NULL, last_number INTEGER NOT NULL, writer TEXT, writer_start REAL, writer_life INTEGER,
  content_form TEXT NOT NULL);
CREATE TABLE revisions (key BLOB NOT NULL, revision INTEGER NOT NULL, state TEXT NOT NULL, type BLOB, value BLOB,
  sources TEXT, request BLOB, PRIMARY KEY (key, revision));
CREATE TABLE requests (request BLOB PRIMARY KEY, number INTEGER UNIQUE, state TEXT NOT NULL, intent_type BLOB, input BLOB,
  affects TEXT, intent_sources TEXT, type BLOB, decision BLOB, sources TEXT, writes TEXT, erases TEXT, sequence INTEGER,
  generation TEXT);
CREATE TABLE erases (sequence INTEGER NOT NULL, position INTEGER NOT NULL, key BLOB NOT NULL, revision INTEGER NOT NULL,
  generation TEXT NOT NULL, PRIMARY KEY (sequence, position));
`;

// The one form of the content that this version has. The form does not change after the store exists.
const PLAIN = 'plain';

const utf8 = new TextEncoder();
const bytes = (s) => utf8.encode(s);
const decoder = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true });
const str = (b) => decoder.decode(b);
const json = (value) => canonical(value);

// The content: the type and the value of a revision, the type and the input of an intent, and the type and the decision
// of a receipt. Each write of content calls stored, and each read calls loaded, so a sealed form changes this pair (#367).
const stored = (content) => content;
const loaded = (column) => column;

// This version has only the plain form, so each key gives this error, and never a plain store.
export class KeyRefusal extends Error {
  constructor() {
    super('this version has no user store with a key');
    this.name = 'KeyRefusal';
  }
}

// Check the key before the open of a file.
export function checkKey(key) {
  if (key !== undefined && key !== null) throw new KeyRefusal();
}

function randomId() {
  return [...crypto.getRandomValues(new Uint8Array(16))].map((b) => b.toString(16).padStart(2, '0')).join('');
}

function refuse(code) {
  return new Failure(STATUS[code], [reason(code)]);
}

// The form of a request (USR-PRF-7)

const text = (v) => typeof v === 'string' && v !== '' && validString(v);
const anyText = (v) => typeof v === 'string' && validString(v);
const atLeast = (least) => (v) => isInt(v) && v >= least && v <= Number.MAX_SAFE_INTEGER;
const oneOf = (...values) => (v) => typeof v === 'string' && values.includes(v);
const textSet = (least, entry) => (v) => Array.isArray(v) && v.length >= least && v.every(entry) && new Set(v).size === v.length;

function data(v) {
  const decoded = typeof v === 'string' ? fromB64(v) : null;
  return decoded !== null && toB64(decoded) === v; // the one canonical encoding
}

// A list of objects. `form` gives the required and the optional fields of one entry.
class Entries {
  constructor(form, { least = 0, set = false } = {}) {
    this.form = form;
    this.least = least;
    this.set = set;
  }
}

const SOURCES = new Entries((entry) => [has(entry, 'request') ? { request: text } : { key: text, revision: atLeast(1) }], { set: true });
const LIMIT = { limit: atLeast(1) };
const FORMS = {
  user_info: [{}],
  user_acquire: [{ life: atLeast(1) }, { grant: text }],
  user_release: [{ grant: text }],
  user_intent: [{ request: text, type: text, input: data, affects: textSet(0, text), sources: SOURCES }, { number: atLeast(1), grant: text }],
  user_commit: [{
    grant: text, request: text, intent: oneOf('stored', 'none'), type: text, decision: data, sources: SOURCES,
    writes: new Entries(() => [{ key: text, expected: atLeast(0), type: text, value: data, sources: SOURCES }]),
    erases: new Entries(() => [{ key: text, expected: atLeast(0) }]),
  }],
  user_ack: [{ grant: text, request: text }],
  user_get: [{ reads: new Entries(() => [{ key: text }, { revision: atLeast(1) }], { least: 1 }) }],
  user_list: [{}, { prefix: anyText, after: anyText, ...LIMIT }],
  user_request: [{}, { request: text, number: atLeast(1) }],
  user_requests: [{}, { states: textSet(1, oneOf(...STATES)), after: atLeast(0), ...LIMIT }],
  user_erases: [{}, { after: atLeast(0), ...LIMIT }],
};
const WRITES = ['user_acquire', 'user_release', 'user_intent', 'user_commit', 'user_ack'];
const CLEANUP = ['user_info', 'user_commit']; // the operations with the field `cleanup`

function check(value, [required, optional = {}]) {
  const fields = { ...required, ...optional };
  if (Object.keys(value).some((k) => !has(fields, k))) throw refuse('unknown_field');
  if (Object.keys(required).some((k) => !has(value, k))) throw refuse('field_count');
  const given = Object.entries(fields).filter(([name]) => has(value, name));
  for (const [name, want] of given) {
    const got = value[name];
    const fits = want instanceof Entries ? Array.isArray(got) && got.length >= want.least && got.every(isObject) : want(got);
    if (!fits) throw refuse('field_type');
  }
  for (const [name, want] of given) {
    if (!(want instanceof Entries)) continue;
    for (const entry of value[name]) check(entry, want.form(entry));
    if (want.set && new Set(value[name].map(json)).size < value[name].length) throw refuse('field_type');
  }
}

// The name of a source in the walk of an erase. A revision and a request have different names.
const nameOf = (s) => has(s, 'request') ? json([s.request]) : json([s.key, s.revision]);
const sameSet = (a, b) => a.length === b.length && json(a.map(json).sort()) === json(b.map(json).sort());

export class UserStore {
  // `db` is a connection of db.mjs to the file of a user store or to an empty file. `clock` gives the time in ms.
  constructor(db, { clock = () => Date.now(), key } = {}) {
    checkKey(key);
    this.db = db;
    this.clock = clock;
    this.later = 0; // seconds that the conformance clock added
    this.broken = false;
    const [version] = db.get('PRAGMA user_version');
    if (version !== USER_FORM) {
      if (version !== 0 || db.get('SELECT 1 FROM sqlite_master LIMIT 1')) throw new Error('the file is not a user store of this form');
      db.exec('BEGIN IMMEDIATE');
      try {
        for (const statement of SCHEMA.split(';').slice(0, -1)) db.run(statement);
        db.run('INSERT INTO store VALUES (1, ?, 1, ?, 0, 0, NULL, NULL, NULL, ?)', [randomId(), randomId(), PLAIN]);
        db.run(`PRAGMA user_version = ${USER_FORM}`);
        db.exec('COMMIT');
      } catch (e) {
        db.exec('ROLLBACK');
        throw e;
      }
    }
    if (db.get('SELECT content_form FROM store')[0] !== PLAIN) throw new Error('the content of the user store has a different form');
    db.exec('PRAGMA secure_delete = ON'); // an erased value leaves no bytes in the file (USR-ERS-3)
    // The end of a commit then deletes the journal, so it keeps no erased value (USR-SEA-7). A database in memory has no file.
    if (!['delete', 'memory'].includes(db.get('PRAGMA journal_mode = DELETE')[0])) throw new Error('the file does not permit the journal mode DELETE');
  }

  close() {
    this.db.close();
  }

  // The full logical state, for a test that compares it. The writer role is not a part of it (USR-ID-3).
  fingerprint() {
    const rows = ['SELECT store_id, generation, generation_id, sequence, last_number FROM store', 'SELECT * FROM revisions ORDER BY key, revision',
      'SELECT * FROM requests ORDER BY request', 'SELECT * FROM erases ORDER BY sequence, position'].map((q) => this.db.all(q));
    return JSON.stringify(rows, (_, v) => v instanceof Uint8Array ? `bytes:${toB64(v)}` : v);
  }

  // The name that the Worker and the conformance driver use for each store.
  async callChecked(operation, request) {
    return this.call(operation, request);
  }

  // The envelope of one call. No raw exception crosses the API (STS-MAL-1). `request` is a JSON value or `Unparsed`.
  call(operation, request) {
    if (typeof operation !== 'string' || !has(FORMS, operation)) return this.other(operation);
    let out;
    let facts;
    try {
      if (this.broken) throw new Error('the connection is not usable');
      this.db.exec(WRITES.includes(operation) ? 'BEGIN IMMEDIATE' : 'BEGIN');
      this.head = this.readHead();
      if (WRITES.includes(operation) && (operation !== 'user_intent' || isObject(request) && has(request, 'grant'))) this.endLife();
      try {
        if (request instanceof Unparsed) throw new Failure(STATUS[request.codes[0]], request.codes.map((c) => reason(c)));
        if (!isObject(request)) throw refuse('field_type');
        check(request, FORMS[operation]);
        out = this[operation](request);
      } catch (e) {
        // An operation makes each check before its first write. Thus a refusal writes only the end of a life (USR-WRT-5).
        if (!(e instanceof Failure)) throw e;
        out = { status: e.status, reasons: e.reasons, items: [] };
      }
      facts = { store_id: this.head.storeId, generation: this.head.generation, sequence: this.head.sequence };
      // SQLite deletes its rollback journal at the end of the commit, so no cleanup stays after an erase (USR-SEA-7).
      if (CLEANUP.includes(operation)) facts.cleanup = 'complete';
      this.db.exec('COMMIT');
    } catch (e) {
      this.rollback();
      if (globalThis.AAVANAM_DEBUG) throw e;
      out = { status: 'failed', reasons: [reason('storage_error')], items: [] };
      facts = { store_id: null, generation: null, sequence: null, ...(CLEANUP.includes(operation) && { cleanup: null }) };
    }
    const { status, reasons, ...fields } = out;
    return { __proto__: null, status, reasons, operation, operation_profile: USER_PROFILE, context: null, ...facts, ...fields };
  }

  rollback() {
    try {
      if (this.db.inTransaction()) this.db.exec('ROLLBACK');
    } catch {
      this.broken = true; // each later call gives storage_error (STS-MAL-2)
    }
  }

  // The result of an operation that is not in the table of the profile (USR-PRF-4).
  other(operation) {
    let why = reason('unsupported_role');
    if (typeof operation !== 'string') {
      why = reason('unsupported_operation');
      operation = null;
    } else if (has(RESERVED, operation)) why = reason('reserved_profile', [], [RESERVED[operation]]);
    else if (!OPERATIONS.includes(operation)) why = reason('unsupported_operation');
    else if (operation.startsWith('producer_')) why = reason('producer_section_absent');
    return { __proto__: null, status: 'unsupported', reasons: [why], operation, operation_profile: USER_PROFILE, context: null, items: [] };
  }

  readHead() {
    const [storeId, number, id, sequence, lastNumber, writer, start, life] = this.db.get(
      'SELECT store_id, generation, generation_id, sequence, last_number, writer, writer_start, writer_life FROM store');
    return { storeId, generation: { __proto__: null, number, id }, sequence, lastNumber, writer, start, life };
  }

  writeHead() {
    const h = this.head;
    this.db.run('UPDATE store SET sequence = ?, last_number = ?, writer = ?, writer_start = ?, writer_life = ?',
      [h.sequence, h.lastNumber, h.writer, h.start, h.life]);
  }

  // The writer role

  setWriter(writer, start, life) {
    Object.assign(this.head, { writer, start, life });
    this.writeHead();
  }

  // Record the end of a life. If the clock is before the start of the life, the life starts again (USR-WRT-5).
  endLife() {
    this.now = this.clock() / 1000 + this.later;
    const { writer, start, life } = this.head;
    if (writer === null) return;
    if (start + life <= this.now) this.setWriter(null, null, null);
    else if (start > this.now) this.setWriter(writer, this.now, life);
  }

  hold(grant) {
    if (this.head.writer === null || this.head.writer !== grant) throw refuse('writer_lost'); // USR-WRT-4
  }

  user_acquire(request) {
    let { grant } = request;
    if (grant !== undefined) this.hold(grant); // USR-WRT-3
    else if (this.head.writer !== null) throw refuse('writer_busy');
    else grant = randomId();
    this.setWriter(grant, this.now, request.life);
    return { status: 'ok', reasons: [], grant, items: [] };
  }

  user_release(request) {
    this.hold(request.grant);
    this.setWriter(null, null, null);
    return this.done([]);
  }

  // The reads

  done(items) {
    return { status: 'ok', reasons: [], items };
  }

  page(items, limit) {
    if (limit === undefined || items.length <= limit) return this.done(items);
    return { status: 'partial', reasons: [reason('bounds_reached')], items: items.slice(0, limit) };
  }

  user_info() {
    return { status: 'ok', reasons: [], last_number: this.head.lastNumber, items: [] };
  }

  static REVISION = 'SELECT key, revision, state, type, value, sources, request FROM revisions';

  record([key, revision, state, type, value, sources, request]) {
    const out = { __proto__: null, key: str(key), revision, state };
    if (state === 'erased') return out; // USR-REC-1
    return Object.assign(out, { type: str(loaded(type)), value: toB64(loaded(value)), sources: parse(sources), request: str(request) });
  }

  current(key) {
    return this.db.get('SELECT coalesce(max(revision), 0) FROM revisions WHERE key = ?', [bytes(key)])[0];
  }

  revision(key, number) {
    const row = this.db.get(`${UserStore.REVISION} WHERE key = ? AND revision = ?`, [bytes(key), number]);
    return row && this.record(row);
  }

  user_get(request) {
    const items = request.reads.map((read) => {
      const last = this.current(read.key);
      const found = this.revision(read.key, read.revision ?? last);
      const code = last === 0 ? 'unknown_user_key' : !found ? 'unknown_revision' : found.state === 'erased' ? 'record_erased' : null;
      return code ? item(STATUS[code], [reason(code)]) : ok(found);
    });
    const bad = items.filter((i) => i.status !== 'ok');
    if (bad.length === 0) return this.done(items);
    if (bad.length < items.length) return { status: 'partial', reasons: [reason('items_not_ok')], items };
    const [status, reasons] = firstStatus(bad);
    return { status, reasons, items };
  }

  user_list(request) {
    const { prefix = '', after = '', limit } = request;
    const start = bytes(prefix);
    const rows = this.db.all(`${UserStore.REVISION} r WHERE key > ? AND key >= ? AND substr(key, 1, ?) = ?
      AND revision = (SELECT max(revision) FROM revisions WHERE key = r.key) ORDER BY key LIMIT ?`,
    [bytes(after), start, start.length, start, limit === undefined ? -1 : limit + 1]);
    return this.page(rows.map((r) => ok(this.record(r))), limit);
  }

  static REQUEST = `SELECT request, number, state, intent_type, input, affects, intent_sources, type, decision, sources, writes, erases,
    sequence, generation FROM requests`;

  content([request, number, state, intentType, input, affects, intentSources, type, decision, sources, writes, erases, sequence, generation]) {
    const out = { __proto__: null, request: str(request), number, state };
    if (state === 'erased') return out; // USR-REQ-5
    out.intent = intentType === null ? null
      : { type: str(loaded(intentType)), input: toB64(loaded(input)), affects: parse(affects), sources: parse(intentSources) };
    out.receipt = type === null ? null
      : { type: str(loaded(type)), decision: toB64(loaded(decision)), sources: parse(sources), writes: parse(writes), erases: parse(erases),
        sequence, generation: parse(generation) };
    return out;
  }

  find(request) {
    const row = this.db.get(`${UserStore.REQUEST} WHERE request = ?`, [bytes(request)]);
    return row && this.content(row);
  }

  user_request(request) {
    if (Object.keys(request).length !== 1) throw refuse('field_count'); // USR-REQ-6
    const row = has(request, 'request') ? null : this.db.get(`${UserStore.REQUEST} WHERE number = ?`, [request.number]);
    const found = has(request, 'request') ? this.find(request.request) : row && this.content(row);
    if (found && found.state !== 'erased') return this.done([ok(found)]);
    const code = found ? 'request_erased' : 'unknown_request';
    return { status: STATUS[code], reasons: [reason(code)], items: [item(STATUS[code], [reason(code)])] };
  }

  user_requests(request) {
    const { states = STATES, after = 0, limit } = request;
    const rows = this.db.all(`${UserStore.REQUEST} WHERE number > ? AND state IN (${states.map(() => '?').join(', ')}) ORDER BY number LIMIT ?`,
      [after, ...states, limit === undefined ? -1 : limit + 1]);
    return this.page(rows.map((r) => ok(this.content(r))), limit);
  }

  user_erases(request) {
    const rows = this.db.all('SELECT key, revision, sequence, generation FROM erases WHERE sequence > ? ORDER BY sequence, position',
      [request.after ?? 0]);
    let limit = request.limit ?? rows.length;
    while (limit < rows.length && rows[limit][2] === rows[limit - 1][2]) limit++; // the full last sequence (USR-ERS-8)
    return this.page(rows.map(([key, revision, sequence, generation]) => ok({ key: str(key), revision, sequence, generation: parse(generation) })), limit);
  }

  // The requests

  user_intent(request) {
    if (has(request, 'grant')) this.hold(request.grant); // USR-REQ-10
    const { type, input, affects, sources } = request;
    const found = this.find(request.request);
    if (!found) {
      const number = this.head.lastNumber + 1;
      if ((request.number ?? number) !== number) throw refuse('number_moved'); // USR-REQ-9
      this.checkSources(sources);
      this.head.lastNumber = number;
      this.head.sequence++;
      this.writeHead();
      this.putRequest({ request: request.request, number, state: 'open', intent: { type, input, affects, sources }, receipt: null });
      return this.done([ok({ request: request.request, number, state: 'open', repeated: false })]);
    }
    if (found.state === 'erased') throw refuse('request_erased');
    const old = found.intent;
    if (!old || (request.number ?? found.number) !== found.number || old.type !== type || old.input !== input
        || !sameSet(old.affects, affects) || !sameSet(old.sources, sources)) throw refuse('request_conflict');
    return this.done([ok({ request: request.request, number: found.number, state: found.state, repeated: true })]);
  }

  user_ack(request) {
    this.hold(request.grant);
    const found = this.find(request.request);
    if (!found) throw refuse('unknown_request');
    if (found.state === 'erased') throw refuse('request_erased');
    if (found.state === 'open') throw refuse('receipt_missing');
    const repeated = found.state === 'acknowledged';
    if (!repeated) {
      this.putRequest({ ...found, state: 'acknowledged' });
      this.head.sequence++;
      this.writeHead();
    }
    return this.done([ok({ request: request.request, state: 'acknowledged', repeated })]);
  }

  // Check that the store has each source and that no source is erased (USR-REC-6). `written` has the revisions of the
  // earlier writes of the commit, and `own` is its request key (USR-CMT-7).
  checkSources(sources, written = new Map(), own = null) {
    for (const s of sources) {
      if (has(s, 'request') ? s.request === own : written.get(s.key) === s.revision) continue;
      const found = has(s, 'request') ? this.find(s.request) : this.revision(s.key, s.revision);
      if (!found) throw refuse('source_missing');
      if (found.state === 'erased') throw refuse('source_erased');
    }
  }

  // The one place that writes a request. An erased request has no intent and no receipt.
  putRequest({ request, number, state, intent, receipt }) {
    const i = intent ? [stored(bytes(intent.type)), stored(fromB64(intent.input)), json(intent.affects), json(intent.sources)] : [null, null, null, null];
    const r = receipt ? [stored(bytes(receipt.type)), stored(fromB64(receipt.decision)), json(receipt.sources), json(receipt.writes), json(receipt.erases),
      receipt.sequence, json(receipt.generation)] : [null, null, null, null, null, null, null];
    this.db.run(`INSERT INTO requests (request, number, state, intent_type, input, affects, intent_sources, type, decision, sources, writes,
      erases, sequence, generation) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
      ON CONFLICT (request) DO UPDATE SET number = excluded.number, state = excluded.state, intent_type = excluded.intent_type,
      input = excluded.input, affects = excluded.affects, intent_sources = excluded.intent_sources, type = excluded.type,
      decision = excluded.decision, sources = excluded.sources, writes = excluded.writes, erases = excluded.erases,
      sequence = excluded.sequence, generation = excluded.generation`, [bytes(request), number, state, ...i, ...r]);
  }

  // The one place that writes a revision. `live` is null for an erased revision.
  putRevision(key, revision, live = null) {
    const values = live ? ['live', stored(bytes(live.type)), stored(fromB64(live.value)), json(live.sources), bytes(live.request)] : ['erased', null, null, null, null];
    this.db.run(`INSERT INTO revisions (key, revision, state, type, value, sources, request) VALUES (?, ?, ?, ?, ?, ?, ?)
      ON CONFLICT (key, revision) DO UPDATE SET state = excluded.state, type = excluded.type, value = excluded.value,
      sources = excluded.sources, request = excluded.request`, [bytes(key), revision, ...values]);
  }

  // The commit

  // The steps of USR-CMT-3 in their order, and then the actions of USR-CMT-6.
  user_commit(request) {
    this.hold(request.grant);
    const { request: own, intent, type, decision, sources, writes, erases } = request;
    const found = this.find(own);
    if (found && found.state === 'erased') throw refuse('request_erased');
    if (found && found.receipt) {
      if (!this.sameCommit(request, found)) throw refuse('request_conflict');
      return this.done([ok({ ...found, repeated: true })]); // USR-CMT-4
    }
    if (found && intent === 'none') throw refuse('request_conflict');
    if (!found && intent === 'stored') throw refuse('intent_missing');
    const entries = [...writes, ...erases];
    const keys = new Set(entries.map((e) => e.key));
    if (keys.size < entries.length) throw refuse('repeated_key');
    if (entries.some((e) => this.current(e.key) !== e.expected)) throw refuse('revision_moved'); // USR-CMT-5
    this.checkSources(sources);
    const written = new Map();
    for (const w of writes) {
      this.checkSources(w.sources, written, own);
      written.set(w.key, w.expected + 1);
    }
    if (erases.length) this.erase([{ request: own }, ...sources, ...writes.flatMap((w) => w.sources)], erases, keys);

    this.head.sequence++;
    this.writeHead();
    const { sequence, generation } = this.head;
    for (const w of writes) this.putRevision(w.key, w.expected + 1, { type: w.type, value: w.value, sources: w.sources, request: own });
    erases.forEach((e, n) => {
      this.putRevision(e.key, e.expected + 1);
      this.db.run('INSERT INTO erases VALUES (?, ?, ?, ?, ?)', [sequence, n, bytes(e.key), e.expected + 1, json(generation)]);
    });
    const changed = (list) => list.map((e) => ({ __proto__: null, key: e.key, revision: e.expected + 1 }));
    const done = { __proto__: null, request: own, number: found ? found.number : null, state: 'committed', intent: found ? found.intent : null,
      receipt: { type, decision, sources, writes: changed(writes), erases: changed(erases), sequence, generation } };
    this.putRequest(done);
    return this.done([ok({ ...done, repeated: false })]);
  }

  // The call is the commit that wrote the receipt (USR-CMT-4). The values of its writes are in the revisions. They are
  // live, because an erase of one of them also erases the request.
  sameCommit(request, { intent, receipt }) {
    const same = (list, old) => list.length === old.length && list.every((e, n) => e.key === old[n].key && e.expected + 1 === old[n].revision);
    return (request.intent === 'stored') === (intent !== null) && receipt.type === request.type && receipt.decision === request.decision
      && sameSet(receipt.sources, request.sources) && same(request.writes, receipt.writes) && same(request.erases, receipt.erases)
      && request.writes.every((w) => {
        const r = this.revision(w.key, w.expected + 1);
        return r.type === w.type && r.value === w.value && sameSet(r.sources, w.sources);
      });
  }

  // The erase

  // Remove the content that the declared links connect to the keys of `erases` (USR-ERS-2 to USR-ERS-5). `used` has the
  // content that the commit uses, and `keys` has each key of the commit.
  erase(used, erases, keys) {
    const selected = this.walk(new Set(erases.map((e) => e.key)));
    if (used.some((s) => selected.has(nameOf(s)))) throw refuse('source_erased'); // USR-ERS-5
    const lost = [...selected.values()].filter((s) => !has(s, 'request') && !keys.has(s.key) && this.current(s.key) === s.revision);
    for (const s of selected.values()) {
      if (has(s, 'request')) this.putRequest({ request: s.request, number: this.find(s.request).number, state: 'erased', intent: null, receipt: null });
      else this.putRevision(s.key, s.revision);
    }
    for (const s of lost) this.putRevision(s.key, s.revision + 1); // an earlier decision gives `revision_moved` (USR-ERS-4)
  }

  // Select the content of USR-ERS-2: a map from the name of each selected revision and request to its source object.
  walk(keys) {
    const links = new Map(); // name -> the content that goes with it
    const link = (name, target) => {
      if (!links.has(name)) links.set(name, []);
      links.get(name).push(target);
    };
    const todo = [];
    for (const [k, revision, sources, request] of this.db.all("SELECT key, revision, sources, request FROM revisions WHERE state = 'live'")) {
      const at = { key: str(k), revision };
      link(nameOf(at), { request: str(request) }); // step 3
      for (const s of parse(sources)) link(nameOf(s), at);
      if (keys.has(at.key)) todo.push(at);
    }
    for (const [k, affects, ...sources] of this.db.all("SELECT request, affects, intent_sources, sources FROM requests WHERE state <> 'erased'")) {
      const at = { request: str(k) };
      for (const list of sources) for (const s of list === null ? [] : parse(list)) link(nameOf(s), at);
      if (affects !== null && parse(affects).some((key) => keys.has(key))) todo.push(at);
    }
    const selected = new Map();
    while (todo.length) {
      const at = todo.pop();
      const name = nameOf(at);
      if (selected.has(name)) continue;
      selected.set(name, at);
      for (const next of links.get(name) ?? []) todo.push(next); // no spread: a list can be long
    }
    return selected;
  }
}
