// A user store of document 28 for a web browser: the changed records of one user, with an erase. It is separate from
// the device store of store.mjs: a different file, different operations and no shared table (USR-PRF-1, USR-ISO-3).
//
// The store has one SQLite connection, and it runs one call at a time. Web Crypto is asynchronous and SQLite is not, so a
// transaction stays open while a call waits for a seal, and the next call waits for the end of this transaction. A grant loses the writer role only at its
// release or at the end of its life: the store does not see the end of a holder (USR-WRT-5).

import { canonical, isObject, parse } from './jsontext.mjs';
import { Failure, firstStatus, fromB64, item, ok, reason, RESERVED, toB64, Unparsed } from './common.mjs';
import { has } from './descriptors.mjs';
import { USER_PROFILE } from './kinds.mjs';
import { OPERATIONS, READ_ONLY_USER_FORM, USER_FORM } from './store.mjs';
import { BACKUP_LIMIT, exported, restore } from './userbackup.mjs';
import { anyText, atLeast, below, check, data, Entries, ERASE, GENERATION, oneOf, refuse, sized, SOURCES, STATUS, text, textSet } from './userform.mjs';
import { copyKey, keyOf, KeyRefused, MOST_SEALS, Seal } from './userseal.mjs';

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

// The wrapped data key and the number of its seals. Only a sealed store has this table.
const SEAL_SCHEMA = 'CREATE TABLE seal (one INTEGER PRIMARY KEY CHECK (one = 1), wrapped BLOB NOT NULL, seals INTEGER NOT NULL)';

// The newest generation that a read-only store got (USR-WRT-7). The file of such a store also has a different form version,
// so an earlier release does not open it.
const SUPERSEDED_SCHEMA = `CREATE TABLE superseded (one INTEGER PRIMARY KEY CHECK (one = 1), generation INTEGER NOT NULL,
  generation_id TEXT NOT NULL)`;

// The form of the content. It does not change after the store exists (USR-SEA-1).
const PLAIN = 'plain';
const SEALED = 'sealed';

const utf8 = new TextEncoder();
const bytes = (s) => utf8.encode(s);
const decoder = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true });
const str = (b) => decoder.decode(b);
const json = (value) => canonical(value);

const SEALED_TYPE = bytes(SEALED); // in the type column of a sealed content. The type itself is in the sealed bytes.

// The place of each content in the authenticated data (USR-SEA-4). The links are the values that the row has.
const revisionPlace = (key, revision, { request, sources }) => ({ part: 'revision', name: key, number: revision, links: { request, sources } });
const intentPlace = (request, number, { affects, sources }) => ({ part: 'intent', name: request, number, links: { affects, sources } });
const receiptPlace = (request, number, { erases, generation, sequence, sources, writes }) =>
  ({ part: 'receipt', name: request, number, links: { erases, generation, sequence, sources, writes } });

function randomId() {
  return [...crypto.getRandomValues(new Uint8Array(16))].map((b) => b.toString(16).padStart(2, '0')).join('');
}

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
  user_export: [{ key: sized(32) }, { file_id: sized(16) }],
  user_restore: [{ key: sized(32), file: data, expected_store_id: text, erase_list: new Entries(() => [{ store_id: text, ...ERASE }]),
    newest_generation: below(0) }],
  user_supersede: [{ store_id: text, generation: GENERATION }],
};
const WRITES = ['user_acquire', 'user_release', 'user_intent', 'user_commit', 'user_ack', 'user_restore', 'user_supersede'];
const ENDS_LIFE = ['user_acquire', 'user_release', 'user_commit', 'user_ack', 'user_restore']; // and `user_intent` with a grant (USR-WRT-5)
const NEEDS_NEWEST = ['user_acquire', 'user_intent', 'user_commit', 'user_ack']; // a read-only store refuses them (USR-WRT-7)
const CLEANUP = ['user_info', 'user_commit', 'user_restore']; // the operations with the field `cleanup`

// The name of a source in the walk of an erase. A revision and a request have different names.
const nameOf = (s) => has(s, 'request') ? json([s.request]) : json([s.key, s.revision]);
const sameSet = (a, b) => a.length === b.length && json(a.map(json).sort()) === json(b.map(json).sort());

export class UserStore {
  // Use `UserStore.open`. `seal` is null for a plain store.
  constructor(db, clock, seal) {
    this.db = db;
    this.clock = clock;
    this.seal = seal;
    this.mostBody = BACKUP_LIMIT; // only a test changes it
    this.later = 0; // seconds that the conformance clock added
    this.broken = false;
    this.closed = false;
    this.last = Promise.resolve(); // the end of the last step that waits
  }

  // Open the user store of a file, or make it in an empty file. `db` is a connection of db.mjs, and `clock` gives the
  // time in ms. `key`, a Uint8Array of 32 bytes, selects the sealed form at the create, and each later open needs it.
  // Use a different key for each store (USR-SEA-3). A refused open does not change the store, and the caller then closes
  // the connection.
  static async open(db, options = {}) {
    const key = keyOf(options);
    const [version] = db.get('PRAGMA user_version');
    const empty = version === 0 && !db.get('SELECT 1 FROM sqlite_master LIMIT 1');
    if (version !== USER_FORM && version !== READ_ONLY_USER_FORM && !empty) throw new Error('the file is not a user store of this form');
    let seal = null;
    if (!empty) {
      const [form, storeId, number, id] = db.get('SELECT content_form, store_id, generation, generation_id FROM store');
      if (form !== PLAIN && form !== SEALED) throw new Error('the content of the user store has a different form');
      if ((form === SEALED) !== (key !== null)) throw new KeyRefused(`the content of the user store is ${form}`);
      if (key) seal = await Seal.open(key, db.get('SELECT wrapped FROM seal')[0], storeId, { number, id });
    }
    db.exec('PRAGMA secure_delete = ON'); // an erased value leaves no bytes in the file (USR-ERS-3)
    db.exec('PRAGMA temp_store = MEMORY');
    // The end of a commit then deletes the journal, so it keeps no erased value (USR-SEA-7). A database in memory has no file.
    if (!['delete', 'memory'].includes(db.get('PRAGMA journal_mode = DELETE')[0])) throw new Error('the file does not permit the journal mode DELETE');
    if (empty) seal = await UserStore.fill(db, key);
    return new UserStore(db, options.clock ?? (() => Date.now()), seal);
  }

  // Make the tables and the identity of a new store.
  static async fill(db, key) {
    const [storeId, id] = [randomId(), randomId()];
    const made = key && await Seal.create(key, storeId, { number: 1, id });
    db.exec('BEGIN IMMEDIATE');
    try {
      for (const statement of SCHEMA.split(';').slice(0, -1)) db.run(statement);
      db.run('INSERT INTO store VALUES (1, ?, 1, ?, 0, 0, NULL, NULL, NULL, ?)', [storeId, id, made ? SEALED : PLAIN]);
      if (made) {
        db.run(SEAL_SCHEMA);
        db.run('INSERT INTO seal VALUES (1, ?, 0)', [made.wrapped]);
      }
      db.run(`PRAGMA user_version = ${USER_FORM}`);
      db.exec('COMMIT');
    } catch (e) {
      db.exec('ROLLBACK');
      throw e;
    }
    return made ? made.seal : null;
  }

  // Run one step after the end of each earlier step.
  next(step) {
    const out = this.last.then(step);
    this.last = out.catch(() => {});
    return out;
  }

  // Close the store after the calls that came before. Each later call gives storage_error (USR-SEA-9).
  close() {
    return this.next(() => {
      if (this.closed) return;
      this.closed = true;
      this.seal = null;
      this.db.close();
    });
  }

  // Protect the data key with a different key of the application, which no other store has. The content does not change.
  // A person who has the earlier key and an earlier copy of the file can still open the content, also content that the
  // store seals later. If a different person can have the earlier key, this change is not sufficient (USR-SEA-3).
  async changeKey(key) {
    const copy = copyKey(key); // before the wait, so the caller can clear its key
    return this.next(async () => {
      if (this.closed) throw new Error('the user store is closed');
      if (!this.seal) throw new KeyRefused('only a sealed store has a key');
      try {
        this.db.exec('BEGIN IMMEDIATE');
        const { seal, wrapped } = await this.seal.change(copy, this.db.get('SELECT wrapped FROM seal')[0]);
        this.db.run('UPDATE seal SET wrapped = ?', [wrapped]); // `secure_delete` removes the earlier bytes (USR-SEA-7)
        this.db.exec('COMMIT');
        this.seal = seal;
      } catch (e) {
        this.rollback();
        throw e;
      }
    });
  }

  // The full logical state, for a test that compares it. The writer role is not a part of it (USR-ID-3).
  fingerprint() {
    const { supersededBy } = this.readHead();
    const rows = ['SELECT store_id, generation, generation_id, sequence, last_number FROM store', 'SELECT * FROM revisions ORDER BY key, revision',
      'SELECT * FROM requests ORDER BY request', 'SELECT * FROM erases ORDER BY sequence, position'].map((q) => this.db.all(q));
    return JSON.stringify([...rows, supersededBy], (_, v) => v instanceof Uint8Array ? `bytes:${toB64(v)}` : v);
  }

  // The name that the Worker and the conformance driver use for each store.
  callChecked(operation, request) {
    return this.call(operation, request);
  }

  // The envelope of one call. `request` is a JSON value or `Unparsed`, and the caller does not change it before the result.
  call(operation, request) {
    return this.next(() => this.run(operation, request));
  }

  // No raw exception crosses the API (STS-MAL-1).
  async run(operation, request) {
    if (typeof operation !== 'string' || !has(FORMS, operation)) return this.other(operation);
    let out;
    let facts;
    const { seal } = this;
    try {
      if (this.broken || this.closed) throw new Error('the connection is not usable');
      this.db.exec(WRITES.includes(operation) ? 'BEGIN IMMEDIATE' : 'BEGIN');
      this.head = this.readHead();
      if (ENDS_LIFE.includes(operation) || operation === 'user_intent' && isObject(request) && has(request, 'grant')) this.endLife();
      try {
        if (request instanceof Unparsed) throw new Failure(STATUS[request.codes[0]], request.codes.map((c) => reason(c)));
        if (!isObject(request)) throw refuse('field_type');
        check(request, FORMS[operation]);
        if (this.head.supersededBy && NEEDS_NEWEST.includes(operation)) throw refuse('store_superseded');
        out = await this[operation](request);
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
      this.seal = seal; // a restore can make a new one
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
    const newest = this.db.get('PRAGMA user_version')[0] === READ_ONLY_USER_FORM ? this.db.get('SELECT generation, generation_id FROM superseded') : null;
    const supersededBy = newest && { __proto__: null, number: newest[0], id: newest[1] };
    return { storeId, generation: { __proto__: null, number, id }, sequence, lastNumber, writer, start, life, supersededBy };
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

  // The content: the type and the value of a revision, the type and the input of an intent, and the type and the decision
  // of a receipt. Each write of content calls `stored`, and each read calls `loaded`. The two columns have the content.

  async stored(place, type, body) {
    return this.seal ? [SEALED_TYPE, await this.seal.close(place, type, body)] : [bytes(type), body];
  }

  async loaded(place, type, body) {
    const content = this.seal ? await this.seal.read(place, body) : { type: str(type), body };
    return [content.type, toB64(content.body)];
  }

  // Count the seals that the operation makes. This is its last check, and it is before each other write (USR-SEA-4).
  countSeals(count) {
    if (!this.seal) return;
    if (this.db.get('SELECT seals FROM seal')[0] + count > MOST_SEALS) throw refuse('seal_limit');
    this.db.run('UPDATE seal SET seals = seals + ?', [count]);
  }

  // The reads

  done(items) {
    return { status: 'ok', reasons: [], items };
  }

  page(items, limit) {
    if (limit === undefined || items.length <= limit) return this.done(items);
    return { status: 'partial', reasons: [reason('bounds_reached')], items: items.slice(0, limit) };
  }

  // The items of a page. The row after the limit only shows that there are more, so its content is not read.
  items(rows, limit, read) {
    return Promise.all(rows.map(async (r, n) => n === limit ? null : ok(await read(r))));
  }

  user_info() {
    return { status: 'ok', reasons: [], last_number: this.head.lastNumber, superseded_by: this.head.supersededBy, items: [] };
  }

  static REVISION = 'SELECT key, revision, state, type, value, sources, request FROM revisions';

  async record([key, revision, state, typeColumn, valueColumn, sourceList, writer]) {
    const out = { __proto__: null, key: str(key), revision, state };
    if (state === 'erased') return out; // USR-REC-1
    const links = { sources: parse(sourceList), request: str(writer) };
    const [type, value] = await this.loaded(revisionPlace(out.key, revision, links), typeColumn, valueColumn);
    return Object.assign(out, { type, value, ...links });
  }

  current(key) {
    return this.db.get('SELECT coalesce(max(revision), 0) FROM revisions WHERE key = ?', [bytes(key)])[0];
  }

  async revision(key, number) {
    const row = this.db.get(`${UserStore.REVISION} WHERE key = ? AND revision = ?`, [bytes(key), number]);
    return row && this.record(row);
  }

  async user_get(request) {
    const items = await Promise.all(request.reads.map(async (read) => {
      const last = this.current(read.key);
      const found = await this.revision(read.key, read.revision ?? last);
      const code = last === 0 ? 'unknown_user_key' : !found ? 'unknown_revision' : found.state === 'erased' ? 'record_erased' : null;
      return code ? item(STATUS[code], [reason(code)]) : ok(found);
    }));
    const bad = items.filter((i) => i.status !== 'ok');
    if (bad.length === 0) return this.done(items);
    if (bad.length < items.length) return { status: 'partial', reasons: [reason('items_not_ok')], items };
    const [status, reasons] = firstStatus(bad);
    return { status, reasons, items };
  }

  async user_list(request) {
    const { prefix = '', after = '', limit } = request;
    const start = bytes(prefix);
    const rows = this.db.all(`${UserStore.REVISION} r WHERE key > ? AND key >= ? AND substr(key, 1, ?) = ?
      AND revision = (SELECT max(revision) FROM revisions WHERE key = r.key) ORDER BY key LIMIT ?`,
    [bytes(after), start, start.length, start, limit === undefined ? -1 : limit + 1]);
    return this.page(await this.items(rows, limit, (r) => this.record(r)), limit);
  }

  static REQUEST = `SELECT request, number, state, intent_type, input, affects, intent_sources, type, decision, sources, writes, erases,
    sequence, generation FROM requests`;

  async content([requestKey, number, state, intentType, input, affects, intentSources, type, decision, sources, writes, erases, sequence, generation]) {
    const request = str(requestKey);
    const out = { __proto__: null, request, number, state };
    if (state === 'erased') return out; // USR-REQ-5
    out.intent = null;
    if (intentType !== null) {
      const links = { affects: parse(affects), sources: parse(intentSources) };
      const [kind, body] = await this.loaded(intentPlace(request, number, links), intentType, input);
      out.intent = { type: kind, input: body, ...links };
    }
    out.receipt = null;
    if (type !== null) {
      const links = { sources: parse(sources), writes: parse(writes), erases: parse(erases), sequence, generation: parse(generation) };
      const [kind, body] = await this.loaded(receiptPlace(request, number, links), type, decision);
      out.receipt = { type: kind, decision: body, ...links };
    }
    return out;
  }

  async find(request) {
    const row = this.db.get(`${UserStore.REQUEST} WHERE request = ?`, [bytes(request)]);
    return row && this.content(row);
  }

  // The state of a source, or undefined. It reads no content.
  stateOf(source) {
    const row = has(source, 'request') ? this.db.get('SELECT state FROM requests WHERE request = ?', [bytes(source.request)])
      : this.db.get('SELECT state FROM revisions WHERE key = ? AND revision = ?', [bytes(source.key), source.revision]);
    return row?.[0];
  }

  async user_request(request) {
    if (Object.keys(request).length !== 1) throw refuse('field_count'); // USR-REQ-6
    const row = has(request, 'request') ? null : this.db.get(`${UserStore.REQUEST} WHERE number = ?`, [request.number]);
    const found = has(request, 'request') ? await this.find(request.request) : row && await this.content(row);
    if (found && found.state !== 'erased') return this.done([ok(found)]);
    const code = found ? 'request_erased' : 'unknown_request';
    return { status: STATUS[code], reasons: [reason(code)], items: [item(STATUS[code], [reason(code)])] };
  }

  async user_requests(request) {
    const { states = STATES, after = 0, limit } = request;
    const rows = this.db.all(`${UserStore.REQUEST} WHERE number > ? AND state IN (${states.map(() => '?').join(', ')}) ORDER BY number LIMIT ?`,
      [after, ...states, limit === undefined ? -1 : limit + 1]);
    return this.page(await this.items(rows, limit, (r) => this.content(r)), limit);
  }

  eraseEntries(after) {
    return this.db.all('SELECT key, revision, sequence, generation FROM erases WHERE sequence > ? ORDER BY sequence, position', [after])
      .map(([key, revision, sequence, generation]) => ({ key: str(key), revision, sequence, generation: parse(generation) }));
  }

  user_erases(request) {
    const rows = this.eraseEntries(request.after ?? 0);
    let limit = request.limit ?? rows.length;
    while (limit < rows.length && rows[limit].sequence === rows[limit - 1].sequence) limit++; // the full last sequence (USR-ERS-8)
    return this.page(rows.map(ok), limit);
  }

  // The requests

  async user_intent(request) {
    if (has(request, 'grant')) this.hold(request.grant); // USR-REQ-10
    const { type, input, affects, sources } = request;
    const found = await this.find(request.request);
    if (!found) {
      const number = this.head.lastNumber + 1;
      if ((request.number ?? number) !== number) throw refuse('number_moved'); // USR-REQ-9
      this.checkSources(sources);
      this.countSeals(1);
      this.head.lastNumber = number;
      this.head.sequence++;
      this.writeHead();
      await this.putIntent(request.request, number, { type, input, affects, sources });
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
    const state = this.stateOf({ request: request.request });
    if (!state) throw refuse('unknown_request');
    if (state === 'erased') throw refuse('request_erased');
    if (state === 'open') throw refuse('receipt_missing');
    const repeated = state === 'acknowledged';
    if (!repeated) {
      this.acknowledge(request.request);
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
      const state = this.stateOf(s);
      if (!state) throw refuse('source_missing');
      if (state === 'erased') throw refuse('source_erased');
    }
  }

  async putIntent(request, number, { type, input, affects, sources }) {
    const columns = await this.stored(intentPlace(request, number, { affects, sources }), type, fromB64(input));
    this.db.run("INSERT INTO requests (request, number, state, intent_type, input, affects, intent_sources) VALUES (?, ?, 'open', ?, ?, ?, ?)",
      [bytes(request), number, ...columns, json(affects), json(sources)]);
  }

  // Write the receipt of a request. An intent that is there stays as it is. `number` is null if there is no intent.
  async putReceipt(request, number, receipt) {
    const { type, decision, sources, writes, erases, sequence, generation } = receipt;
    const columns = await this.stored(receiptPlace(request, number, receipt), type, fromB64(decision));
    this.db.run(`INSERT INTO requests (request, state, type, decision, sources, writes, erases, sequence, generation)
      VALUES (?, 'committed', ?, ?, ?, ?, ?, ?, ?)
      ON CONFLICT (request) DO UPDATE SET state = excluded.state, type = excluded.type, decision = excluded.decision,
      sources = excluded.sources, writes = excluded.writes, erases = excluded.erases, sequence = excluded.sequence,
      generation = excluded.generation`, [bytes(request), ...columns, json(sources), json(writes), json(erases), sequence, json(generation)]);
  }

  async putRevision(key, revision, { type, value, sources, request }) {
    const columns = await this.stored(revisionPlace(key, revision, { request, sources }), type, fromB64(value));
    this.db.run("INSERT INTO revisions (key, revision, state, type, value, sources, request) VALUES (?, ?, 'live', ?, ?, ?, ?)",
      [bytes(key), revision, ...columns, json(sources), bytes(request)]);
  }

  // Write a request of a backup.
  async putRequest({ request, number, state, intent, receipt }) {
    if (intent) await this.putIntent(request, number, intent);
    if (receipt) await this.putReceipt(request, number, receipt);
    if (state === 'erased') this.db.run("INSERT INTO requests (request, number, state) VALUES (?, ?, 'erased')", [bytes(request), number]);
    else if (state === 'acknowledged') this.acknowledge(request);
  }

  acknowledge(request) {
    this.db.run("UPDATE requests SET state = 'acknowledged' WHERE request = ?", [bytes(request)]);
  }

  // Add an erase entry after the entries with the same sequence.
  putErase({ key, revision, sequence, generation }) {
    const [position] = this.db.get('SELECT count(*) FROM erases WHERE sequence = ?', [sequence]);
    this.db.run('INSERT INTO erases VALUES (?, ?, ?, ?, ?)', [sequence, position, bytes(key), revision, json(generation)]);
  }

  // Remove the content of a request or of a revision, or make a new revision with no content (USR-ERS-3).
  putErased(source) {
    if (has(source, 'request')) {
      this.db.run(`UPDATE requests SET state = 'erased', intent_type = NULL, input = NULL, affects = NULL, intent_sources = NULL, type = NULL,
        decision = NULL, sources = NULL, writes = NULL, erases = NULL, sequence = NULL, generation = NULL WHERE request = ?`, [bytes(source.request)]);
    } else {
      this.db.run(`INSERT INTO revisions (key, revision, state) VALUES (?, ?, 'erased') ON CONFLICT (key, revision) DO UPDATE SET
        state = excluded.state, type = NULL, value = NULL, sources = NULL, request = NULL`, [bytes(source.key), source.revision]);
    }
  }

  // The backup (userbackup.mjs)

  async user_export(request) {
    return this.done([ok(await exported(this, request))]);
  }

  async user_restore(request) {
    await restore(this, request);
    const open = this.db.all("SELECT request, number FROM requests WHERE state = 'open' ORDER BY number");
    return this.done(open.map(([key, number]) => ok({ request: str(key), number })));
  }

  // Each record in the order of a backup (USR-BAK-2). It reads `size` rows at one time, so the memory has few of them.
  async* everything(size) {
    let after = [new Uint8Array(0), 0];
    for (let rows; (rows = this.db.all(`${UserStore.REVISION} WHERE (key, revision) > (?, ?) ORDER BY key, revision LIMIT ?`, [...after, size])).length;) {
      yield* await Promise.all(rows.map((row) => this.record(row)));
      after = rows.at(-1).slice(0, 2);
    }
    after = new Uint8Array(0);
    for (let rows; (rows = this.db.all(`${UserStore.REQUEST} WHERE request > ? ORDER BY request LIMIT ?`, [after, size])).length;) {
      yield* await Promise.all(rows.map((row) => this.content(row)));
      [after] = rows.at(-1);
    }
    yield* this.eraseEntries(0);
  }

  // Take the identity of a restored store, with a new ID of its generation (USR-BAK-8). A sealed store gets a new data
  // key for this identity (USR-SEA-3), and `seals` is the number of the seals that the restore makes.
  async become({ storeId, number, sequence, lastNumber }, seals) {
    const generation = { __proto__: null, number, id: randomId() };
    if (this.seal) {
      const { seal, wrapped } = await this.seal.renew(storeId, generation);
      this.db.run('UPDATE seal SET wrapped = ?, seals = ?', [wrapped, seals]);
      this.seal = seal;
    }
    Object.assign(this.head, { storeId, generation, sequence, lastNumber });
    this.db.run('UPDATE store SET store_id = ?, generation = ?, generation_id = ?', [storeId, number, generation.id]);
    this.writeHead();
  }

  // Make the store read only if the application knows a newer generation (USR-WRT-7, USR-WRT-8)
  user_supersede({ store_id: storeId, generation: given }) {
    const { head } = this;
    if (storeId !== head.storeId) throw refuse('store_mismatch');
    const known = head.supersededBy ? [head.generation, head.supersededBy] : [head.generation];
    if (known.some((g) => g.number === given.number && g.id !== given.id)) throw refuse('generation_conflict');
    if (known.every((g) => g.number < given.number)) {
      if (!head.supersededBy) {
        this.db.run(SUPERSEDED_SCHEMA);
        this.db.run(`PRAGMA user_version = ${READ_ONLY_USER_FORM}`);
        this.setWriter(null, null, null);
      }
      this.db.run('INSERT OR REPLACE INTO superseded VALUES (1, ?, ?)', [given.number, given.id]);
      head.supersededBy = given;
    }
    return { status: 'ok', reasons: [], superseded_by: head.supersededBy, items: [] };
  }

  // The commit

  // The steps of USR-CMT-3 in their order, and then the actions of USR-CMT-6.
  async user_commit(request) {
    this.hold(request.grant);
    const { request: own, intent, type, decision, sources, writes, erases } = request;
    const found = await this.find(own);
    if (found && found.state === 'erased') throw refuse('request_erased');
    if (found && found.receipt) {
      if (!await this.sameCommit(request, found)) throw refuse('request_conflict');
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
    const selected = this.walk(new Map(erases.map((e) => [e.key, Infinity])));
    if ([{ request: own }, ...sources, ...writes.flatMap((w) => w.sources)].some((s) => selected.has(nameOf(s)))) throw refuse('source_erased'); // USR-ERS-5
    this.countSeals(writes.length + 1);

    this.erase(selected, keys);
    this.head.sequence++;
    this.writeHead();
    const { sequence, generation } = this.head;
    for (const w of writes) await this.putRevision(w.key, w.expected + 1, { type: w.type, value: w.value, sources: w.sources, request: own });
    for (const e of erases) {
      this.putErased({ key: e.key, revision: e.expected + 1 });
      this.putErase({ key: e.key, revision: e.expected + 1, sequence, generation });
    }
    const changed = (list) => list.map((e) => ({ __proto__: null, key: e.key, revision: e.expected + 1 }));
    const done = { __proto__: null, request: own, number: found ? found.number : null, state: 'committed', intent: found ? found.intent : null,
      receipt: { type, decision, sources, writes: changed(writes), erases: changed(erases), sequence, generation } };
    await this.putReceipt(own, done.number, done.receipt);
    return this.done([ok({ ...done, repeated: false })]);
  }

  // The call is the commit that wrote the receipt (USR-CMT-4). The values of its writes are in the revisions. They are
  // live, because an erase of one of them also erases the request.
  async sameCommit(request, { intent, receipt }) {
    const same = (list, old) => list.length === old.length && list.every((e, n) => e.key === old[n].key && e.expected + 1 === old[n].revision);
    const first = (request.intent === 'stored') === (intent !== null) && receipt.type === request.type && receipt.decision === request.decision
      && sameSet(receipt.sources, request.sources) && same(request.writes, receipt.writes) && same(request.erases, receipt.erases);
    if (!first) return false;
    const written = await Promise.all(request.writes.map((w) => this.revision(w.key, w.expected + 1)));
    return request.writes.every((w, n) => written[n].type === w.type && written[n].value === w.value && sameSet(written[n].sources, w.sources));
  }

  // The erase

  // Remove the content of each selected revision and request. `keys` has each key of the commit.
  erase(selected, keys) {
    const lost = [...selected.values()].filter((s) => !has(s, 'request') && !keys.has(s.key) && this.current(s.key) === s.revision);
    for (const s of selected.values()) this.putErased(s);
    for (const s of lost) this.putErased({ key: s.key, revision: s.revision + 1 }); // an earlier decision gives `revision_moved` (USR-ERS-4)
  }

  // Select the content of USR-ERS-2: a map from the name of each selected revision and request to its source object.
  // `last` has the highest revision to erase of each key. A request that wrote a later revision of its key is not a start
  // of the walk (USR-BAK-8).
  walk(last) {
    if (last.size === 0) return new Map();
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
      if (revision <= last.get(at.key)) todo.push(at);
    }
    for (const [k, affects, writes, ...sources] of this.db.all("SELECT request, affects, writes, intent_sources, sources FROM requests WHERE state <> 'erased'")) {
      const at = { request: str(k) };
      for (const list of sources) for (const s of list === null ? [] : parse(list)) link(nameOf(s), at);
      const written = writes === null ? [] : parse(writes);
      const starts = (key) => last.has(key) && !written.some((w) => w.key === key && w.revision > last.get(key));
      if (affects !== null && parse(affects).some(starts)) todo.push(at);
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
