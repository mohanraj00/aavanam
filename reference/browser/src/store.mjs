// A device store of document 11 for a web browser: import, the active set, the trust state, read contexts and
// the reads of document 20. It has no local output store, so it has no lock, export or publication operation.
//
// The store has one SQLite connection, and it runs one call at a time. The caller gives the connection
// (db.mjs) and the bytes. The store makes no network call, and it has no signing key.

import { canonical, detached, digest, FormError, hex, isDigest, isObject, obj, parse, revision } from './jsontext.mjs';
import { sha256Chunks } from './sha.mjs';
import * as d from './descriptors.mjs';
import { INDEX_PROFILE, LAYER_PROFILE, PROFILES, SIGNED_PROFILE } from './kinds.mjs';
import {
  base64Chunks, base64Size, envelope, fail, failList, Failure, firstStatus, Pending, form, isCount, isRefs, isStr,
  isMismatch, isText, item, ok, reason,
  refused, RESERVED, strict, summary, TEXT_V1, TEXT_V2, Unparsed, validSurrogates,
} from './common.mjs';

const { has } = d;

// The `user_version` of the file of a user store (user.mjs). The file of a device store has 0.
export const USER_FORM = 28101;
export const READ_ONLY_USER_FORM = 28105; // a user store that a newer generation made read only (USR-WRT-7)

const SCHEMA = `
CREATE TABLE IF NOT EXISTS objects (ref TEXT PRIMARY KEY, kind TEXT NOT NULL, descriptor TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS edges (source TEXT NOT NULL, target TEXT NOT NULL, PRIMARY KEY (source, target));
CREATE INDEX IF NOT EXISTS edges_target ON edges (target);
CREATE TABLE IF NOT EXISTS blobs (digest TEXT PRIMARY KEY, data BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS deferred (digest TEXT NOT NULL, ref TEXT NOT NULL, PRIMARY KEY (digest, ref));
CREATE INDEX IF NOT EXISTS deferred_ref ON deferred (ref);
CREATE TABLE IF NOT EXISTS contexts (id TEXT PRIMARY KEY, roots TEXT NOT NULL, capabilities TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS context_views (context TEXT PRIMARY KEY, view TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS context_ends (context TEXT PRIMARY KEY, expires TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS context_members (context TEXT NOT NULL, ref TEXT NOT NULL, PRIMARY KEY (context, ref));
CREATE TABLE IF NOT EXISTS imports (seq INTEGER PRIMARY KEY, roots TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS active_set (id INTEGER PRIMARY KEY CHECK (id = 1), set_id TEXT NOT NULL, roots TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS statement_trust (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS requirement_roots (statement TEXT NOT NULL, root TEXT NOT NULL, PRIMARY KEY (statement, root));
CREATE TABLE IF NOT EXISTS required_roots (statement TEXT NOT NULL, required TEXT NOT NULL, PRIMARY KEY (statement, required));
CREATE TABLE IF NOT EXISTS text_docs (digest TEXT PRIMARY KEY);
CREATE VIRTUAL TABLE IF NOT EXISTS text_index USING fts5(words, content='', contentless_delete=1, tokenize='ascii');
CREATE TABLE IF NOT EXISTS word_docs (digest TEXT PRIMARY KEY, same INTEGER NOT NULL);
CREATE VIRTUAL TABLE IF NOT EXISTS word_index USING fts5(words, content='', contentless_delete=1, tokenize='ascii');
`;

// The capability table (CTX-PRJ-1): each capability and the operations that need it
const CAPABILITIES = {
  'aavanam/data/v1': ['query_data'], 'aavanam/lexical/v1': ['search'],
  'aavanam/locks/v1': ['execution_inputs', 'build_inputs'], 'aavanam/export/v1': ['export'],
  [TEXT_V1]: ['search_text'], [TEXT_V2]: ['search_text'],
};
const PROFILE_CAPABILITIES = { [INDEX_PROFILE]: { [INDEX_PROFILE]: ['semantic_search'] } };
const SKEW_POLICIES = ['reject', 'permit'];
// The operations that write to a store, refused on a device store (BUN-IMP-6)
const WRITES = ['put', 'create_snapshot', 'create_candidate', 'publish'];
// The operations of document 11 and 20 that a store has. The reader implements only a part of them (README).
export const OPERATIONS = ['put', 'get', 'read', 'read_many', 'evidence', 'observations', 'compare', 'execution_inputs', 'build_inputs',
  'export', 'import', 'declare_statement_root', 'rotate_statement_keys', 'query_data', 'search', 'search_text',
  'semantic_search', 'context_bundle', 'coverage', 'impact', 'create_snapshot', 'create_candidate', 'publish',
  'publications', 'snapshot_changes', 'item_history', 'list_items', 'remove', 'removals', 'activate_set', 'active_set',
  'gc_collect', 'producer_put', 'producer_get', 'producer_forget', 'producer_removals', 'producer_append', 'producer_keys',
  'producer_logs', 'producer_read', 'render', 'open_context', 'close_context'];
// The member fields of a snapshot (PUB-ACT-2)
export const MEMBER_FIELDS = ['units', 'schemas', 'relation_sets', 'overlay_sets', 'observations', 'native_mappings'];

// The content of a read context: a set of references, with the view of a layered context.
class Members extends Set {
  constructor(values) {
    super(values);
    this.view = null;
  }
}

// The extension points: other modules add operations and helpers to the Store prototype.
export const operations = obj();

// The most runs of one call in callChecked. An import checks the signature of one statement, and
// rotate_statement_keys checks one key set, so a call needs at most two runs. The limit stops a loop.
const MAX_RUNS = 4;

export class Store {
  // `db` is a connection of db.mjs. `profiles` are the declared profiles (LYR-PRF-1). `clock` gives the time in ms.
  constructor(db, { profiles = [], clock = () => Date.now() } = {}) {
    if (profiles.some((p) => !PROFILES.includes(p))) throw new Error(`a store declares only these profiles: ${PROFILES.join(', ')}`);
    if (profiles.includes(SIGNED_PROFILE) && !operations.declare_statement_root) {
      throw new Error('this build of the reader has no signed bundle profile (signed.mjs)');
    }
    if ([USER_FORM, READ_ONLY_USER_FORM].includes(db.get('PRAGMA user_version')[0])) throw new Error('the file is a user store (USR-ISO-3)');
    this.db = db;
    this.profiles = [...profiles];
    this.capabilities = { ...CAPABILITIES };
    for (const p of this.profiles) Object.assign(this.capabilities, PROFILE_CAPABILITIES[p] ?? {});
    this.needs = obj();
    for (const [cap, ops] of Object.entries(this.capabilities)) for (const op of ops) if (cap !== TEXT_V2) this.needs[op] = cap;
    this.clock = clock;
    this.later = 0; // seconds that the conformance clock added (CTX-LIF-2)
    this.cache = new Map(); // descriptors do not change (IDN-CAN-1)
    this.contexts = new Map(); // the members and the capabilities of each read context that a call read
    this.checks = new Map(); // the outcome of the check of each read context (CTX-CHK-5)
    this.broken = false;
    db.exec(SCHEMA);
  }

  close() {
    this.db.close();
  }

  // Reads of stored content

  // The cache keeps only descriptors that agree with their reference (CTX-CHK-1, CTX-CHK-2).
  descriptor(ref) {
    if (!this.cache.has(ref)) {
      const row = this.db.get('SELECT descriptor FROM objects WHERE ref = ?', [ref]);
      if (!row) return null;
      if (digest(row[0]) !== ref) throw fail('descriptor_mismatch');
      this.cache.set(ref, parse(row[0]));
    }
    return this.cache.get(ref);
  }

  has(ref) {
    return this.cache.has(ref) || this.db.get('SELECT 1 FROM objects WHERE ref = ?', [ref]) !== null;
  }

  kind(ref) {
    const desc = this.descriptor(ref);
    return desc ? desc.kind : null;
  }

  // Read bytes after the deferred checks of this descriptor pass (BUN-IMP-12).
  blob(key, ref) {
    const data = this.rawBlob(key);
    if (data !== null && this.db.get('SELECT 1 FROM deferred WHERE ref = ? LIMIT 1', [ref])) {
      const desc = this.descriptor(ref);
      const lookup = (r) => this.descriptor(r);
      const dataOf = (k) => k === key ? data : this.rawBlob(k);
      try {
        stepPayloads(desc, lookup, dataOf, false);
        stepContent(desc, lookup, dataOf, false);
      } catch (e) {
        if (e instanceof d.Refusal) return null; // failed and incomplete checks use the absent-byte read rules
        throw e;
      }
    }
    return data;
  }

  rawBlob(key) {
    const row = this.db.get('SELECT data FROM blobs WHERE digest = ?', [key]);
    return row ? row[0] : null;
  }

  targets(ref) {
    return new Set(this.db.all('SELECT target FROM edges WHERE source = ?', [ref]).map((r) => r[0]));
  }

  sources(ref) {
    return new Set(this.db.all('SELECT source FROM edges WHERE target = ?', [ref]).map((r) => r[0]));
  }

  // The roots and each object that their references reach (KND-DEP-3). A device store has no removal record.
  closure(roots) {
    const seen = new Set(roots);
    const todo = [...roots];
    for (let i = 0; i < todo.length; i++) { // an index, not shift(), so that the walk is linear
      for (const t of this.targets(todo[i])) {
        if (!seen.has(t)) {
          seen.add(t);
          todo.push(t);
        }
      }
    }
    return seen;
  }

  // A number that changes at each change of the stored rows (the fingerprint of the conformance driver).
  fingerprint() {
    const lines = [];
    const tables = [['objects', 'ref'], ['blobs', 'digest'], ['deferred', "digest || ' ' || ref"],
      ['active_set', "set_id || ' ' || roots"], ['statement_trust', "key || ' ' || value"],
      ['requirement_roots', "statement || ' ' || root"], ['required_roots', "statement || ' ' || required"]];
    for (const [table, key] of tables) {
      for (const [value] of this.db.all(`SELECT ${key} FROM ${table} ORDER BY ${key}`)) lines.push(`${table}:${value}\n`);
    }
    return digest(lines.join('')).slice(7);
  }

  // The API

  // The envelope of one call. No raw exception crosses the API (STS-MAL-1). `request` is a JSON value, the
  // bytes of a raw bundle for `import` (BUN-RAW-4), or an `Unparsed` request.
  call(operation, request) {
    if (typeof operation !== 'string') return envelope(null, 'unsupported', [reason('unsupported_operation')]);
    if (has(RESERVED, operation) && !this.profiles.includes(RESERVED[operation])) {
      return envelope(operation, 'unsupported', [reason('reserved_profile', [], [RESERVED[operation]])]);
    }
    if (!OPERATIONS.includes(operation)) return envelope(operation, 'unsupported', [reason('unsupported_operation')]);
    const context = isObject(request) && typeof request.context === 'string' ? request.context : null;
    try {
      if (this.broken) throw new Error('the connection is not usable');
      const refusal = this.refusal(operation);
      if (refusal) throw fail(refusal);
      const method = operations[operation];
      if (!method) throw new Failure('unsupported', [reason('unsupported_operation')]);
      if (request instanceof Unparsed) throw fail(...request.codes);
      const raw = request instanceof Uint8Array;
      if (!isObject(request) && !(operation === 'import' && raw)) throw fail('field_type');
      return detached(method.call(this, request));
    } catch (e) {
      if (e instanceof Failure) return envelope(operation, e.status, e.reasons, [], context);
      this.rollback();
      if (e instanceof Pending) throw e;
      if (globalThis.AAVANAM_DEBUG) throw e;
      return envelope(operation, 'failed', [reason('storage_error')], [], context);
    }
  }

  // Run a call. If a check needs an asynchronous step (a Pending error), do the step and run the call again.
  // Each step keeps a result, so each run gets further. The store did not change in a run that stopped. A call
  // with one signature check runs twice. After MAX_RUNS runs, the call gives storage_error.
  async callChecked(operation, request) {
    for (let run = 0; run < MAX_RUNS; run++) {
      try {
        return this.call(operation, request);
      } catch (e) {
        if (!(e instanceof Pending)) throw e;
        await e.resolve();
      }
    }
    return envelope(operation, 'failed', [reason('storage_error')]);
  }

  // The reason of a check of the role, after STS-MAL-5 and before the request, or null.
  refusal(operation) {
    if (WRITES.includes(operation)) return 'read_only_store'; // BUN-IMP-6
    if (operation.startsWith('producer_')) return 'producer_section_absent'; // PRD-SEC-1
    if (operation === 'remove' || operation === 'removals') return 'unsupported_role'; // REL-RMV-1
    return null;
  }

  // Run one change in one transaction: all or none (STS-MAL-2).
  transaction(change) {
    this.db.exec('BEGIN IMMEDIATE');
    try {
      const out = change();
      this.db.exec('COMMIT');
      return out;
    } catch (e) {
      this.rollback();
      throw e;
    }
  }

  rollback() {
    this.cache.clear(); // the rolled back transaction can have added a cached descriptor
    this.contexts.clear(); // or it can have rolled back the end of a context
    try {
      if (this.db.inTransaction()) this.db.exec('ROLLBACK');
    } catch {
      this.broken = true; // each later call gives storage_error (STS-MAL-2)
    }
  }

  // The envelope of the items. `bounded` states that a declared bound stopped the operation (STS-ENV-3).
  result(operation, items, context = null, bounded = false, fields = {}) {
    if (bounded && items.some((i) => i.status === 'ok')) {
      const extra = items.some((i) => i.status !== 'ok') ? [reason('items_not_ok')] : [];
      return envelope(operation, 'partial', [reason('bounds_reached'), ...extra], items, context, fields);
    }
    if (bounded) return envelope(operation, 'failed', [reason('incomplete_result')], [], context, fields);
    const [status, reasons] = summary(items, operation);
    return envelope(operation, status, reasons, items, context, fields);
  }

  // Read contexts (document 08)

  // The identity and the content of the read context of the request (CTX-OPN-3, CTX-PRJ-4).
  members(request, operation = null) {
    const [context, members, capabilities] = this.contextOf(request);
    let need = operation !== null && has(this.needs, operation) ? this.needs[operation] : null;
    if (operation === 'search_text' && has(request, 'word_rule')) need = request.word_rule; // CRD-TXT-8 step 5
    if (need !== null && !capabilities.includes(need)) {
      throw new Failure('unsupported', [reason('capability_unavailable', [], [need])]);
    }
    return [context, members];
  }

  // The same as `members`, for a listing operation: the store checks the read context first (CTX-CHK-3, CTX-CHK-4).
  // One tab at a time has the store and a call does not stop at a deadline, so each check has an outcome.
  listing(request, operation) {
    const [context, members] = this.members(request, operation);
    if (!this.checks.has(context)) {
      const agrees = this.agrees(context, members);
      this.contextOf(request); // a life that ended during the check gives no outcome (CTX-CHK-5)
      this.checks.set(context, agrees);
    }
    if (!this.checks.get(context)) throw fail('descriptor_mismatch');
    return [context, members];
  }

  // Tell if each member has a descriptor that agrees with its reference, and if each root and each reference of a
  // member is a member or a replaced base member (CTX-CHK-3). A device store has no removal record.
  agrees(context, members) {
    const named = new Set(this.contextRoots(context));
    let replaced = new Set();
    try {
      for (const ref of members) {
        const desc = this.descriptor(ref);
        if (desc === null) return false;
        for (const [, r] of d.references(desc)) named.add(r);
      }
      if (members.view) {
        for (const ref of members.view) named.add(ref);
        replaced = this.replaced(...members.view);
      }
    } catch (e) {
      if (isMismatch(e)) return false;
      throw e;
    }
    return [...named].every((r) => members.has(r) || replaced.has(r));
  }

  contextOf(request) {
    const context = request.context;
    if (typeof context !== 'string') throw fail('field_type');
    if (!validSurrogates(context) || context.includes('\0')) throw fail('context_expired');
    // The members of a context do not change after the open (CTX-OPN-2, BUN-UPD-3, CTX-LIF-6), so one read is
    // enough. endContexts and a rollback remove the entry.
    let entry = this.contexts.get(context);
    if (entry === undefined) {
      const row = this.db.get('SELECT capabilities FROM contexts WHERE id = ?', [context]);
      if (!row) throw fail('context_expired'); // CTX-LIF-5
      const end = this.db.get('SELECT expires FROM context_ends WHERE context = ?', [context]);
      const members = new Members(this.db.all('SELECT ref FROM context_members WHERE context = ?', [context]).map((r) => r[0]));
      const view = this.db.get('SELECT view FROM context_views WHERE context = ?', [context]);
      members.view = view ? JSON.parse(view[0]) : null;
      entry = { members, capabilities: JSON.parse(row[0]), expires: end ? end[0] : null };
      this.contexts.set(context, entry);
    }
    if (entry.expires !== null && this.now() >= entry.expires) throw fail('context_expired'); // CTX-LIF-2
    return [context, entry.members, entry.capabilities];
  }

  // The reason code of a reference that is not in the read context (QRY-GET-2, CTX-OPN-4, LYR-ISO-2).
  locate(ref, members) {
    if (members.has(ref)) return null;
    return members.view === null && this.has(ref) ? 'not_in_context' : 'unknown_ref';
  }

  contextRoots(context) {
    return JSON.parse(this.db.get('SELECT roots FROM contexts WHERE id = ?', [context])[0]);
  }

  // The time of the store clock plus a number of seconds, in a form whose string order is the time order.
  now(later = 0) {
    const t = new Date(this.clock() + (this.later + later) * 1000).toISOString(); // YYYY-MM-DDTHH:MM:SS.mmmZ
    return t.slice(0, 23) + '000Z';
  }

  // The members of a snapshot (PUB-ACT-2). No snapshot has no members.
  membersOf(snapshot, fields = MEMBER_FIELDS) {
    const desc = snapshot ? this.descriptor(snapshot) : {};
    const out = new Set();
    for (const f of fields) for (const r of desc[f] ?? []) out.add(r);
    return out;
  }

  layerItem(layer, root) {
    const ref = layer.ref;
    const desc = this.descriptor(ref);
    if (!desc) return refused(['unknown_ref'], [ref]);
    if (desc.kind !== 'layer') return refused(['unsupported_target_kind'], [ref]);
    if (desc.scope !== layer.scope) return refused(['layer_scope_mismatch'], [ref]);
    const base = root.status === 'ok' ? this.descriptor(root.ref) : null;
    if (base && (base.kind !== 'snapshot' || base.collection !== desc.base)) return refused(['layer_base_mismatch'], [ref]);
    return ok({ ref });
  }

  // IDX-LAY-2: check the snapshot only after the reference and kind checks.
  indexItem(ref, root) {
    const index = this.descriptor(ref);
    if (index === null) return refused(['unknown_ref'], [ref]);
    if (index.kind !== 'retrieval-index') return refused(['unsupported_target_kind'], [ref]);
    if (root.status === 'ok' && index.snapshot !== root.ref) return refused(['index_stale'], [ref, root.ref]);
    return ok({ ref });
  }

  // The base members that a layer member replaces (LYR-PRE-1).
  replaced(base, layer) {
    const added = this.membersOf(layer);
    const key = (r) => `${this.kind(r)} ${this.descriptor(r).logical_id}`;
    const keys = new Set([...added].filter((r) => has(this.descriptor(r), 'logical_id')).map(key));
    return new Set([...this.membersOf(base)].filter((r) => !added.has(r)
      && has(this.descriptor(r), 'logical_id') && keys.has(key(r))));
  }

  // The members of a layered context (LYR-PRE-2).
  layered(base, layer) {
    const added = this.membersOf(layer);
    const replaced = this.replaced(base, layer);
    const seen = new Set();
    const todo = [...[...this.membersOf(base)].filter((r) => !replaced.has(r)), ...added];
    for (let i = 0; i < todo.length; i++) {
      const ref = todo[i];
      if (!seen.has(ref) && !replaced.has(ref)) {
        seen.add(ref);
        for (const target of this.targets(ref)) todo.push(target);
      }
    }
    seen.add(base);
    seen.add(layer);
    return seen;
  }

  snapshots(items) {
    return items.flatMap((i, n) => (i.status === 'ok' && this.kind(i.ref) === 'snapshot' ? [[n, i.ref]] : []));
  }

  // Two different snapshot roots of one collection give collection_conflict to each (CTX-CMP-1).
  composed(items) {
    const roots = this.snapshots(items);
    const collections = new Map();
    for (const [, ref] of roots) {
      const c = this.descriptor(ref).collection;
      if (!collections.has(c)) collections.set(c, new Set());
      collections.get(c).add(ref);
    }
    for (const [n, ref] of roots) {
      if (collections.get(this.descriptor(ref).collection).size > 1) items[n] = refused(['collection_conflict'], [ref]);
    }
  }

  // The pins of a snapshot root for each logical ID (CTX-SKW-1).
  pins(root) {
    const closure = this.closure([root]);
    const bound = new Set();
    for (const b of closure) {
      if (this.kind(b) !== 'binding-set') continue;
      const desc = this.descriptor(b);
      for (const r of [...Object.values(desc.bindings ?? {}), ...(desc.runtime_profiles ?? [])]) bound.add(r);
    }
    const out = new Map();
    for (const ref of bound) {
      if (!closure.has(ref)) continue;
      const desc = this.descriptor(ref);
      if (!has(desc, 'logical_id')) continue;
      if (!out.has(desc.logical_id)) out.set(desc.logical_id, new Set());
      out.get(desc.logical_id).add(ref);
    }
    return out;
  }

  // Under `reject`, each snapshot root with pins for a logical ID with skew is incompatible (CTX-SKW-2, CTX-SKW-4).
  skewed(items) {
    const roots = this.snapshots(items);
    const pins = new Map([...new Set(roots.map(([, r]) => r))].map((r) => [r, this.pins(r)]));
    const ids = new Set([...pins.values()].flatMap((p) => [...p.keys()]));
    const skew = new Set([...ids].filter((lid) => new Set([...pins.values()].filter((p) => p.has(lid))
      .map((p) => d.sortedCp(p.get(lid)).join(' '))).size > 1));
    for (const [n, ref] of roots) {
      const own = pins.get(ref);
      const reasons = d.sortedCp([...skew].filter((lid) => own.has(lid))).map((lid) => reason('binding_skew', d.sortedCp(own.get(lid))));
      if (reasons.length) items[n] = item('incompatible', reasons);
    }
  }

  // The request form of open_context: CTX-OPN-5, in order, with one reason for each affected value.
  openForm(request) {
    const fields = ['roots', 'heads', 'skew_policy', 'capabilities', 'life'];
    if (this.profiles.includes(LAYER_PROFILE)) {
      fields.push('layer');
      if (this.profiles.includes(INDEX_PROFILE)) fields.push('indexes'); // IDX-LAY-1
    }
    const unknown = Object.keys(request).filter((f) => !fields.includes(f));
    if (unknown.length) throw failList(unknown.map(() => 'unknown_field'));
    const types = ['roots', 'heads', 'capabilities', 'indexes'].filter((f) => has(request, f) && !Array.isArray(request[f]));
    if (has(request, 'skew_policy') && !SKEW_POLICIES.includes(request.skew_policy)) types.push('skew_policy');
    if (has(request, 'life') && !isCount(request.life, 1)) types.push('life'); // CTX-LIF-1
    const tests = { __proto__: null, roots: isDigest, heads: isStr, capabilities: isStr, indexes: isDigest };
    for (const [f, test] of Object.entries(tests)) {
      if (Array.isArray(request[f]) && has(request, f)) for (const v of request[f]) if (!test(v)) types.push(v);
    }
    const layer = request.layer;
    if (has(request, 'layer') && !(d.keysAre(layer, ['ref', 'scope']) && isDigest(layer.ref) && isText(layer.scope))) types.push('layer');
    if (types.length) throw failList(types.map(() => 'field_type'));
    const roots = has(request, 'roots') ? request.roots : [];
    const heads = has(request, 'heads') ? request.heads : [];
    const counts = roots.length || heads.length ? [] : ['roots'];
    const caps = has(request, 'capabilities') ? request.capabilities : [];
    const indexes = has(request, 'indexes') ? request.indexes : [];
    const repeats = [heads, caps, indexes].reduce((n, list) => n + list.length - new Set(list).size, 0);
    if (has(request, 'layer') && !counts.length && roots.length + heads.length !== 1) counts.push('layer');
    if (has(request, 'indexes') && !has(request, 'layer')) counts.push('indexes');
    if (counts.length || repeats) throw failList(Array(counts.length + repeats).fill('field_count'));
  }
}

operations.open_context = function openContext(request) {
  this.openForm(request);
  const capabilities = has(request, 'capabilities') ? request.capabilities : Object.keys(this.capabilities); // CTX-PRJ-2
  const unknown = capabilities.filter((c) => !has(this.capabilities, c));
  if (unknown.length) throw new Failure('unsupported', unknown.map((c) => reason('unsupported_profile', [], [c]))); // CTX-PRJ-3
  const roots = has(request, 'roots') ? request.roots : [];
  const heads = has(request, 'heads') ? request.heads : [];
  const items = [];
  for (const root of roots) { // CTX-OPN-1
    const kind = this.kind(root);
    if (kind === null) items.push(refused(['unknown_ref'], [root]));
    else if (kind !== 'knowledge-unit' && kind !== 'snapshot' && !(kind === 'retrieval-index' && this.profiles.includes(INDEX_PROFILE))) {
      items.push(refused(['unsupported_target_kind'], [root]));
    } else items.push(ok({ ref: root }));
  }
  for (const _ of heads) items.push(refused(['no_head'])); // CTX-VIW-2: a device store has no catalog head
  const resolved = items.filter((i) => i.status === 'ok').map((i) => i.ref);
  const layer = has(request, 'layer') ? request.layer : null;
  const indexes = has(request, 'indexes') ? request.indexes : [];
  if (layer) items.push(this.layerItem(layer, items[0])); // LYR-OPN-2
  for (const ref of indexes) items.push(this.indexItem(ref, items[0])); // IDX-LAY-2
  this.composed(items);
  if (items.every((i) => i.status === 'ok') && (request.skew_policy ?? 'reject') === 'reject') this.skewed(items);
  const [status, reasons] = summary(items, 'open_context');
  if (status !== 'ok') return envelope('open_context', status, reasons, items);
  for (const i of items) i.removed = []; // REL-RMV-9: a device store has no removal record
  const context = 'ctx:' + crypto.randomUUID().replaceAll('-', '');
  const view = layer ? [resolved[0], layer.ref] : null;
  const closure = view ? this.layered(...view) : this.closure(resolved);
  for (const ref of indexes) {
    resolved.push(ref); // IDX-LAY-5: each index is a base root for a delta.
    closure.add(ref); // IDX-LAY-3: only the index itself is a member.
  }
  const expires = has(request, 'life') ? this.now(request.life) : null; // CTX-LIF-1
  this.transaction(() => {
    this.db.run('INSERT INTO contexts VALUES (?, ?, ?)', [context, JSON.stringify(resolved), JSON.stringify(d.sortedCp(capabilities))]);
    if (expires) this.db.run('INSERT INTO context_ends VALUES (?, ?)', [context, expires]);
    if (view) this.db.run('INSERT INTO context_views VALUES (?, ?)', [context, JSON.stringify(view)]);
    for (const r of closure) this.db.run('INSERT INTO context_members VALUES (?, ?)', [context, r]);
  });
  return envelope('open_context', 'ok', [], items, context); // CTX-OPN-2
};

operations.close_context = function closeContext(request) {
  strict(request, { context: [true, isStr] }); // CTX-LIF-3
  const [context] = this.contextOf(request); // CTX-LIF-5
  this.transaction(() => this.endContexts([context]));
  return envelope('close_context', 'ok', [], [], context);
};

// Remove the rows of the read contexts. The caller has the transaction.
Store.prototype.endContexts = function endContexts(ids) {
  for (const id of ids) {
    this.contexts.delete(id);
    this.checks.delete(id);
    for (const [table, column] of [['context_members', 'context'], ['context_views', 'context'], ['context_ends', 'context'], ['contexts', 'id']]) {
      this.db.run(`DELETE FROM ${table} WHERE ${column} = ?`, [id]);
    }
  }
};

// Writes (documents 01, 02, 06 and 11)

// STS-MAL-3 step 4 (KND-REF-2, KND-REF-3, REL-RET-2).
export function stepReferences(desc, lookup, dataOf, incomplete) {
  const refs = d.references(desc);
  const missing = refs.filter(([, r]) => lookup(r) === null).map(([, r]) => r);
  if (missing.length) throw new d.Refusal(missing.map(() => (incomplete ? 'bundle_incomplete' : 'missing_target')), missing);
  const wrong = refs.filter(([f, r]) => !d.targets(desc.kind, f).includes(lookup(r).kind)).map(([, r]) => r);
  if (wrong.length) throw new d.Refusal(wrong.map(() => 'unsupported_target_kind'), wrong);
  if (desc.kind === 'supersession' && lookup(desc.target).kind !== lookup(desc.replacement).kind) {
    throw new d.Refusal(['replacement_kind'], [desc.replacement]);
  }
}

// STS-MAL-3 step 5 (KND-OPQ-1). Defer only absent withheld bytes (BUN-IMP-9). `hashes` is a Map that keeps
// the computed digest of each key for one batch, so many descriptors of one payload hash its bytes one time.
export function stepPayloads(desc, lookup, sourceOf, incomplete, withheld = new Set(), hashes = new Map()) {
  const hashOf = (key, data) => {
    if (!hashes.has(key)) {
      // BUN-MAN-1: hash base64 in parts. Allocate the full payload only after the size check.
      hashes.set(key, typeof data === 'string' ? 'sha256:' + hex(sha256Chunks(base64Chunks(data))) : digest(data));
    }
    return hashes.get(key);
  };
  const objects = d.payloads(desc).map((p) => [p, sourceOf(p.digest)])
    .filter(([p, data]) => !withheld.has(p.digest) || data !== null);
  const missing = objects.filter(([, data]) => data === null);
  if (missing.length) throw new d.Refusal(missing.map(() => (incomplete ? 'bundle_incomplete' : 'payload_missing')));
  const wrong = objects.filter(([p, data]) => hashOf(p.digest, data) !== p.digest);
  if (wrong.length) throw new d.Refusal(wrong.map(() => 'digest_mismatch'));
  const sizes = objects.filter(([p, data]) => (typeof data === 'string' ? base64Size(data) : data.length) !== p.size);
  if (sizes.length) throw new d.Refusal(sizes.map(() => 'size_mismatch'));
}

// STS-MAL-3 step 6 (BUN-EXC-3, BUN-EXC-4, IDN-NAT-3).
export function stepContent(desc, lookup, dataOf, incomplete, withheld = new Set()) {
  if (desc.kind === 'excerpt') {
    const parent = lookup(desc.parent).payload;
    if ([parent.digest, desc.payload.digest].some((k) => withheld.has(k) && dataOf(k) === null)) return; // BUN-IMP-9
    const whole = dataOf(parent.digest);
    if (whole === null) throw new d.Refusal([incomplete ? 'bundle_incomplete' : 'payload_missing']);
    const parts = desc.ranges.filter((r) => r.end <= whole.length).map((r) => whole.subarray(r.start, r.end));
    const own = dataOf(desc.payload.digest);
    const joined = parts.reduce((n, p) => n + p.length, 0);
    let same = parts.length === desc.ranges.length && own !== null && joined === own.length;
    if (same) {
      let at = 0;
      for (const p of parts) {
        for (let i = 0; i < p.length && same; i++) if (p[i] !== own[at + i]) same = false;
        at += p.length;
      }
    }
    if (!same) throw new d.Refusal(['excerpt_mismatch']);
  }
  if (desc.kind === 'snapshot' || desc.kind === 'layer') { // IDN-NAT-3, LYR-DEF-4
    const subjects = new Map();
    for (const m of desc.native_mappings ?? []) {
      const mapping = lookup(m);
      const key = JSON.stringify([mapping.native_scheme, mapping.native_id]);
      if (!subjects.has(key)) subjects.set(key, new Set());
      subjects.get(key).add(mapping.subject);
    }
    const conflicts = [...subjects.values()].filter((v) => v.size > 1);
    if (conflicts.length) throw new d.Refusal(conflicts.map(() => 'native_id_conflict'));
  }
}

// IDX-VEC-4 and IDX-VEC-5: step 6 for an import. A later write of the bytes checks the digest
// and size of a withheld payload. The search checks its form when it uses the bytes.
export function stepVectors(desc, lookup, dataOf, sourceOf = dataOf) {
  if (desc.kind !== 'retrieval-index' || !has(desc, 'vectors')) return;
  const key = desc.vectors.digest;
  const source = sourceOf(key);
  if (source === null) return;
  const units = lookup(desc.snapshot).units ?? [];
  const { dimensions } = desc.parameters;
  if (desc.vectors.size !== units.length * (d.VECTOR_KEY_BYTES + dimensions)
      || !d.vectorForm(typeof source === 'string' ? dataOf(key) : source, units, dimensions)) {
    throw new d.Refusal(['payload_form']);
  }
}

// Check each descriptor text in the steps of STS-MAL-3. Return a normal descriptor or a refused item for each.
// A device store has no section, so the step of PUB-SEC-3 does not apply.
Store.prototype.checkBatch = function checkBatch(texts, sourceOf, dataOf, incomplete, withheld = new Set()) {
  const out = [];
  const batch = new Map();
  for (const text of texts) {
    try {
      const desc = d.check(typeof text === 'string' ? parse(text) : text, this.profiles);
      batch.set(revision(desc), desc);
      out.push(desc);
    } catch (e) {
      if (!(e instanceof FormError || e instanceof d.Refusal)) throw e;
      out.push(refused(e.codes));
    }
  }
  const lookup = (ref) => batch.get(ref) ?? this.descriptor(ref);
  const hashes = new Map(); // the bytes of a key do not change in the batch
  out.forEach((desc, n) => {
    if (isResult(desc)) return;
    try {
      stepReferences(desc, lookup, dataOf, incomplete);
      stepPayloads(desc, lookup, sourceOf, incomplete, withheld, hashes);
      stepContent(desc, lookup, dataOf, incomplete, withheld);
      stepVectors(desc, lookup, dataOf, sourceOf);
    } catch (e) {
      if (!(e instanceof d.Refusal)) throw e;
      out[n] = refused(e.codes, e.refs);
    }
  });
  return out;
};

// A refused item of checkBatch, not a descriptor. A descriptor has no `status` field.
export const isResult = (x) => has(x, 'status') && has(x, 'reasons') && !has(x, 'kind');

