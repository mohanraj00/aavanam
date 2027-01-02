// The reads of a read context (documents 09 and 20).

import { canonical, FormError, hex, isDigest, isIjson, isObject, LossyNumber, obj, parseBytes } from './jsontext.mjs';
import {
  BYTES, cpCompare, has, isInt, isModelText, keysAre, MAX_DIMENSIONS, NFC_TEXT, sortedCp, VECTOR_KEY_BYTES, vectorForm,
} from './descriptors.mjs';
import { HASHED_TERMS, registered, SUPPLIED_VECTORS } from './kinds.mjs';
import { sha256 } from './sha.mjs';
import {
  compareTyped, encodeUtf8, fail, failRefs, Failure, form, isCount, isFilter, isQuery, isRangeClause, isReadSelector,
  isMismatch, isRefs, isStr, isTextMedia, isWordRule, ok, reason, refused, ROW, scanWords, strict, TEXT_V1, TEXT_V2, toB64, typed,
  wordBytes, words,
} from './common.mjs';
import { blanked } from './separators.mjs';
import { operations } from './store.mjs';

const TABLE = 'aavanam/table/v1'; // DAT-PRF-2
const strictUtf8 = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true });
const isLimit = (v) => isCount(v, 1);
const isNames = (v) => Array.isArray(v) && v.every(isStr);

// The members of the kinds, with their descriptors, in ascending ref order.
function records(store, members, kinds) {
  return sortedCp(members).filter((r) => kinds.includes(store.kind(r))).map((r) => [r, store.descriptor(r)]);
}

// An object of the columns and the values of one table row.
function zip(columns, row) {
  return obj(columns.map((c, i) => [c, row[i]]));
}

// The entries from `offset`, at most `limit`, and whether a declared bound stopped the operation (STS-ENV-3).
function page(request, entries) {
  const offset = has(request, 'offset') ? request.offset : 0;
  const rest = entries.slice(offset);
  if (!has(request, 'limit')) return [rest, false];
  return [rest.slice(0, request.limit), rest.length > request.limit];
}

// Exact reads (documents 06, 07, 09 and 12)

operations.get = function get(request) {
  form(request, { context: [true, isStr], refs: [true, (v) => isRefs(v)] });
  const [context, members] = this.members(request);
  const items = request.refs.map((r) => {
    const code = this.locate(r, members);
    return code === null ? ok({ ref: r }) : refused([code], [r]);
  });
  return this.result('get', items, context); // QRY-GET-1, QRY-GET-2
};

operations.read = function read(request) {
  strict(request, { context: [true, isStr], ref: [true, isDigest], selector: [false, isReadSelector] }); // CRD-READ-1
  const [context, members] = this.members(request);
  const selector = has(request, 'selector') ? request.selector : null;
  return this.result('read', [readItem(this, request.ref, selector, members)], context);
};

// The limits of `read_many` (CRD-MANY-4)
const READ_MANY_REFS = 1000;
const READ_MANY_PAYLOAD = 16777216;
const READ_MANY_DESCRIPTORS = 16777216;

operations.read_many = function readMany(request) {
  strict(request, { context: [true, isStr], refs: [true, (v) => isRefs(v, true)], descriptors_only: [false, (v) => typeof v === 'boolean'] },
    [], ['refs']); // CRD-MANY-1
  const [context, members] = this.members(request);
  if (request.refs.length > READ_MANY_REFS) throw fail('incomplete_result'); // CRD-MANY-4 limit 1
  const only = has(request, 'descriptors_only') && request.descriptors_only;
  const made = new Map();
  let [payloads, descriptors] = [0, 0];
  const items = request.refs.map((ref) => {
    if (!made.has(ref)) {
      const one = readItem(this, ref, null, members, only);
      made.set(ref, [one, one.status === 'ok' ? encodeUtf8(canonical(one.descriptor)).length : 0]);
    }
    const [one, size] = made.get(ref);
    descriptors += size;
    if (!only && one.status === 'ok' && has(one.descriptor, 'payload')) payloads += one.descriptor.payload.size;
    if (payloads > READ_MANY_PAYLOAD || descriptors > READ_MANY_DESCRIPTORS) {
      throw fail('incomplete_result'); // CRD-MANY-4 limits 2 and 3: no part of the items
    }
    return one;
  });
  return this.result('read_many', items, context);
};

// The checks of CRD-READ-2, in order, and the item of CRD-READ-3. `only` gives the item of CRD-MANY-3. A damaged
// descriptor of `ref` changes only its own item (CRD-READ-6). A different one stops the operation (CTX-CHK-2).
function readItem(store, ref, selector, members, only = false) {
  const code = store.locate(ref, members);
  if (code) return refused([code], [ref]);
  let desc = null;
  try {
    desc = store.descriptor(ref);
  } catch (e) {
    if (!isMismatch(e)) throw e;
  }
  if (desc === null) return refused(['descriptor_mismatch'], [ref]);
  const profile = selector ? selector.selector_profile : null;
  const payload = has(desc, 'payload');
  const target = profile === BYTES ? payload : profile === NFC_TEXT ? desc.kind === 'reading'
    : profile === ROW ? desc.kind === 'data-resource' : profile === null;
  if (!target) return refused(['unsupported_selector'], [ref]); // CRD-SEL-2
  if (profile === ROW && desc.data_profile !== TABLE) return refused(['unsupported_profile'], [ref]); // CRD-SEL-5, DAT-PRF-2
  let data = payload ? store.blob(desc.payload.digest, ref) : null;
  if (payload && data === null) return refused(['payload_missing'], [ref]);
  if (only) return ok({ ref, kind: desc.kind, descriptor: desc });
  const out = ok({ ref, kind: desc.kind, descriptor: desc, selector, data: null, row: null });
  if (profile === ROW) {
    const value = table(store, desc, ref);
    if (value === null) return refused(['payload_form'], [ref]); // DAT-TBL-3
    if (selector.index >= value.rows.length) return refused(['selector_range'], [ref]);
    out.row = zip(value.columns, value.rows[selector.index]); // CRD-SEL-5
    return out;
  }
  if (profile !== null) {
    data = select(store, ref, selector); // CRD-SEL-3, CRD-SEL-4
    if (!ArrayBuffer.isView(data)) return data;
  }
  out.data = data !== null ? toB64(data) : null; // CRD-READ-3, CRD-READ-5
  return out;
}

// Apply a selector to a target: the bytes, or a refused item (REL-SEL-2 to REL-SEL-4, ADP-SEL-4).
function select(store, ref, selector) {
  const desc = store.descriptor(ref);
  const profile = selector.selector_profile;
  if ((profile !== BYTES && profile !== NFC_TEXT) || (profile === NFC_TEXT && desc.kind !== 'reading')) {
    return refused(['unsupported_selector'], [ref]);
  }
  if (!has(desc, 'payload')) return refused(['unsupported_selector'], [ref]);
  const data = store.blob(desc.payload.digest, ref);
  if (data === null) return refused(['payload_missing'], [ref]);
  if (profile === NFC_TEXT) {
    let text;
    try {
      text = strictUtf8.decode(data);
    } catch {
      return refused(['payload_form'], [ref]);
    }
    if (text.normalize('NFC') !== text) return refused(['payload_form'], [ref]);
    const points = Array.from(text); // the coordinates are code points, as a Python str has them
    if (selector.end > points.length) return refused(['selector_range'], [ref]);
    return encodeUtf8(points.slice(selector.start, selector.end).join(''));
  }
  if (selector.end > data.length) return refused(['selector_range'], [ref]);
  return data.subarray(selector.start, selector.end);
}

// Lookup and discovery (document 09)

// The table of a data resource under aavanam/table/v1, or null if the payload does not agree with DAT-TBL-1.
function table(store, desc, ref) {
  const data = store.blob(desc.payload.digest, ref);
  if (data === null) throw new Error('the table has no bytes'); // the callers check the bytes first
  let value;
  try {
    value = parseBytes(data);
  } catch (e) {
    if (e instanceof FormError) return null;
    throw e;
  }
  if (!keysAre(value, ['columns', 'key', 'rows'])) return null;
  const { columns, key, rows } = value;
  if (!(Array.isArray(columns) && columns.length > 0 && columns.every(isStr) && new Set(columns).size === columns.length
    && Array.isArray(key) && key.length > 0 && key.every((k) => isStr(k) && columns.includes(k))
    && new Set(key).size === key.length
    && Array.isArray(rows) && rows.every((r) => Array.isArray(r) && r.length === columns.length))) return null;
  const positions = key.map((k) => columns.indexOf(k));
  const keys = new Set(rows.map((r) => canonical(positions.map((i) => r[i]))));
  return keys.size === rows.length ? value : null;
}

// BND-OVL-3. Return [true, value], or [false, null] for overlay_conflict.
function overlayValue(candidates, key, precedence) {
  const values = new Set(candidates.map((o) => canonical(o.values[key])));
  if (values.size === 1) return [true, candidates[0].values[key]];
  const tier = candidates.map((o) => (has(o, 'precedence') && precedence.includes(o.precedence)
    ? precedence.indexOf(o.precedence) : precedence.length));
  const least = tier.reduce((a, b) => Math.min(a, b));
  const kept = candidates.filter((_, i) => tier[i] === least);
  if (new Set(kept.map((o) => canonical(o.values[key]))).size === 1) return [true, kept[0].values[key]];
  return [false, null];
}

const NO_BOUND = Symbol('no_bound'); // the no-bound value of a range bound (DAT-LIM-1)

// The exact form of DAT-LIM-1: one member `no_bound` with the JSON value true. A JSON number 1 is not true.
function isNoBound(value) {
  return keysAre(value, ['no_bound']) && value.no_bound === true;
}

// A range bound: NO_BOUND, the value in the order of its declared type, or null if it is neither (DAT-RNG-7).
function bound(kind, value) {
  return isNoBound(value) ? NO_BOUND : typed(kind, value);
}

// The half-open match of DAT-RNG-2 and DAT-RNG-3. An empty range or interval gives false (DAT-RNG-4).
// A no-bound lower is less than each value, and a no-bound upper is more than each value (DAT-LIM-4).
function rangeMatches(clause, lower, upper) {
  const kind = clause.type;
  if (clause.match === 'contains') {
    const value = typed(kind, clause.value);
    return (lower === NO_BOUND || compareTyped(lower, value) <= 0) && (upper === NO_BOUND || compareTyped(value, upper) < 0);
  }
  const start = typed(kind, clause.start);
  const end = typed(kind, clause.end);
  const low = lower === NO_BOUND || compareTyped(lower, start) < 0 ? start : lower;
  const high = upper === NO_BOUND || compareTyped(upper, end) > 0 ? end : upper;
  return compareTyped(low, high) < 0;
}

// The JSON type for the membership check (DSC-FLT-9). Integers and fractions share one type.
function jsonType(value) {
  if (value === null) return 'null';
  if (typeof value === 'number' || value instanceof LossyNumber) return 'number';
  if (Array.isArray(value)) return 'list';
  return typeof value; // boolean, string or object
}

// Compare the applied value and its immediate list entries by canonical equality (DSC-FLT-10, DAT-TBL-2).
function containsAnyMatches(applied, requested) {
  const forms = new Set(requested.map(canonical));
  if (Array.isArray(applied) && applied.some((v) => forms.has(canonical(v)))) return true;
  return forms.has(canonical(applied));
}

const repeat = (code, n) => Array(n).fill(code);

// For each reference, return [ref, outcome]: true for a match, false for no match, or the item of a failed check
// (DSC-FLT-2, DSC-FLT-9, DSC-FLT-10).
function filtered(store, flt, refs, members) {
  const equals = has(flt, 'equals') ? flt.equals : obj();
  const ranges = has(flt, 'ranges') ? flt.ranges : [];
  const precedence = has(flt, 'precedence') ? flt.precedence : [];
  const containsAny = has(flt, 'contains_any') ? flt.contains_any : obj();
  const keys = [...new Set([...Object.keys(equals), ...Object.keys(containsAny), ...ranges.flatMap((c) => [c.lower, c.upper])])];
  const about = new Map();
  for (const [, o] of records(store, members, ['overlay'])) { // only the overlays of the read context give a value
    if (!isObject(o.values)) continue;
    if (!about.has(o.subject)) about.set(o.subject, []);
    about.get(o.subject).push(o);
  }
  const out = [];
  for (const ref of refs) {
    const own = about.get(ref) ?? [];
    const found = keys.map((k) => [k, own.filter((o) => has(o.values, k))]);
    const absent = found.filter(([, v]) => v.length === 0).length;
    if (absent) {
      out.push([ref, refused(repeat('no_metadata', absent), [ref])]);
      continue;
    }
    const applied = found.map(([k, v]) => [k, overlayValue(v, k, precedence)]);
    const conflicts = applied.filter(([, [good]]) => !good).length;
    if (conflicts) {
      out.push([ref, refused(repeat('overlay_conflict', conflicts), [ref])]);
      continue;
    }
    const value = new Map(applied.map(([k, [, v]]) => [k, v]));
    const missing = [...value.values()].filter((v) => v === null).length;
    if (missing) {
      out.push([ref, refused(repeat('missing_value', missing), [ref])]); // DAT-MIS-3
      continue;
    }
    let wrong = 0;
    for (const c of ranges) for (const f of ['lower', 'upper']) if (bound(c.type, value.get(c[f])) === null) wrong++;
    for (const [k, requested] of Object.entries(containsAny)) {
      const v = value.get(k);
      if (!Array.isArray(v) && requested.every((r) => jsonType(v) !== jsonType(r))) wrong++;
    }
    if (wrong) {
      out.push([ref, refused(repeat('value_type', wrong), [ref])]); // DSC-FLT-9
      continue;
    }
    out.push([ref, Object.entries(equals).every(([k, v]) => canonical(value.get(k)) === canonical(v))
      && Object.entries(containsAny).every(([k, requested]) => containsAnyMatches(value.get(k), requested))
      && ranges.every((c) => rangeMatches(c, bound(c.type, value.get(c.lower)), bound(c.type, value.get(c.upper))))]);
  }
  return out;
}

// The checks of QRY-DAT-2, in order, and the item of QRY-DAT-3.
function queryItem(store, ref, request, members) {
  const code = store.locate(ref, members);
  if (code) return refused([code], [ref]);
  const desc = store.descriptor(ref);
  if (desc.kind !== 'data-resource') return refused(['unsupported_target_kind'], [ref]);
  if (has(request, 'schema') && desc.schema !== request.schema) return refused(['schema_mismatch'], [ref]);
  if (desc.data_profile !== TABLE) return refused(['unsupported_profile'], [ref]);
  if (store.blob(desc.payload.digest, ref) === null) return refused(['payload_missing'], [ref]);
  const value = table(store, desc, ref);
  if (value === null) return refused(['payload_form'], [ref]);
  const where = has(request, 'where') ? request.where : obj();
  const ranges = has(request, 'ranges') ? request.ranges : [];
  const columns = value.columns;
  const unknown = [...Object.keys(where), ...ranges.flatMap((r) => [r.lower, r.upper])].filter((c) => !columns.includes(c));
  if (unknown.length) return refused(repeat('unknown_column', unknown.length), [ref]);
  let metadata = obj();
  if (has(request, 'metadata')) {
    const overlays = records(store, members, ['overlay']).map(([, o]) => o).filter((o) => o.subject === ref && isObject(o.values));
    const found = request.metadata.map((k) => [k, overlays.filter((o) => has(o.values, k))]);
    const absent = found.filter(([, v]) => v.length === 0).length;
    if (absent) return refused(repeat('no_metadata', absent), [ref]);
    const precedence = has(request, 'precedence') ? request.precedence : [];
    const applied = found.map(([k, v]) => [k, overlayValue(v, k, precedence)]);
    const conflicts = applied.filter(([, [good]]) => !good).length;
    if (conflicts) return refused(repeat('overlay_conflict', conflicts), [ref]);
    metadata = obj(applied.map(([k, [, v]]) => [k, v]));
  }
  const tests = Object.entries(where).map(([c, v]) => [columns.indexOf(c), canonical(v)]);
  let rows = value.rows.filter((r) => tests.every(([i, form]) => canonical(r[i]) === form)).map((r) => zip(columns, r));
  // QRY-DAT-6: the ranges of the rows that match where. A missing value stops before a value type.
  const cells = rows.flatMap((r) => ranges.flatMap((c) => [[r[c.lower], c.type], [r[c.upper], c.type]]));
  const missing = cells.filter(([v]) => v === null).length;
  if (missing) return refused(repeat('missing_value', missing), [ref]); // DAT-MIS-3
  const wrong = cells.filter(([v, kind]) => bound(kind, v) === null).length;
  if (wrong) return refused(repeat('value_type', wrong), [ref]); // DAT-RNG-7
  rows = rows.filter((r) => ranges.every((c) => rangeMatches(c, bound(c.type, r[c.lower]), bound(c.type, r[c.upper]))));
  const offset = has(request, 'offset') ? request.offset : 0;
  const limit = has(request, 'limit') ? request.limit : null;
  const rest = rows.slice(offset);
  const more = limit !== null && rest.length > limit;
  const out = ok({ ref, rows: limit !== null ? rest.slice(0, limit) : rest, next: more ? offset + limit : null });
  if (has(request, 'metadata')) out.metadata = metadata;
  return out;
}

operations.query_data = function queryData(request) {
  form(request, {
    context: [true, isStr], resources: [true, (v) => isRefs(v)],
    where: [false, (v) => isObject(v) && isIjson(v)],
    ranges: [false, (v) => Array.isArray(v) && v.length > 0 && v.every(isRangeClause)],
    metadata: [false, (v) => Array.isArray(v) && v.length > 0 && v.every(isStr) && new Set(v).size === v.length],
    precedence: [false, isNames],
    schema: [false, isDigest], offset: [false, (v) => isCount(v)], limit: [false, isLimit],
  });
  const [context, members] = this.listing(request, 'query_data');
  const items = request.resources.map((r) => queryItem(this, r, request, members));
  const bounded = items.some((i) => i.status === 'ok' && i.next !== null); // QRY-DAT-4
  return this.result('query_data', items, context, bounded);
};

// Text search (CRD-TXT). The scan of each candidate gives the matches and their order. The FTS5 table only
// removes a candidate whose bytes cannot have the query words in sequence.

// The FTS5 token of a folded word: the word if it is ASCII, else `x` and the hex of its bytes. The ascii
// tokenizer keeps each of these tokens as one token. Two words with one token only add a candidate.
function token(folded) {
  if (!/[^\x00-\x7f]/.test(folded)) return folded;
  return 'x' + hex(wordBytes(folded));
}

// Add the words of a text payload to the candidate filters of search_text, one for each word rule (CRD-TXT-13). The
// caller gives the checked bytes of the digest, in its transaction. A filter that has the digest does not change.
export function indexText(store, digest, bytes) {
  indexOld(store, digest, bytes);
  if (store.db.get('SELECT 1 FROM word_docs WHERE digest = ?', [digest])) return;
  const separated = blanked(bytes);
  const same = separated === bytes; // then the row of text_index has the words of the two rules
  store.db.run('INSERT INTO word_docs (digest, same) VALUES (?, ?)', [digest, same ? 1 : 0]);
  if (same) return;
  const [rowid] = store.db.get('SELECT rowid FROM word_docs WHERE digest = ?', [digest]);
  store.db.run('INSERT INTO word_index (rowid, words) VALUES (?, ?)', [rowid, words(separated).map((w) => token(w[2])).join(' ')]);
}

function indexOld(store, digest, bytes) {
  if (store.db.get('SELECT 1 FROM text_docs WHERE digest = ?', [digest])) return;
  store.db.run('INSERT INTO text_docs (digest) VALUES (?)', [digest]);
  const [rowid] = store.db.get('SELECT rowid FROM text_docs WHERE digest = ?', [digest]);
  store.db.run('INSERT INTO text_index (rowid, words) VALUES (?, ?)', [rowid, words(bytes).map((w) => token(w[2])).join(' ')]);
}

// A test for a payload digest: false only if the digest has an FTS5 row and that row does not have the phrase.
function candidateTest(store, query, rule) {
  let matched;
  let wordMatched = null;
  try {
    const phrase = `"${query.map(token).join(' ')}"`;
    const rows = store.db.all('SELECT digest FROM text_docs WHERE rowid IN (SELECT rowid FROM text_index WHERE text_index MATCH ?)', [phrase]);
    matched = new Set(rows.map((r) => r[0]));
    if (rule === TEXT_V2) {
      const own = store.db.all('SELECT digest FROM word_docs WHERE rowid IN (SELECT rowid FROM word_index WHERE word_index MATCH ?)', [phrase]);
      wordMatched = new Set(own.map((r) => r[0]));
    }
  } catch {
    return () => true; // without the filter, the scan checks each candidate
  }
  const mayMatch = (key) => matched.has(key) || !store.db.get('SELECT 1 FROM text_docs WHERE digest = ?', [key]);
  if (wordMatched === null) return mayMatch;
  return (key) => {
    const row = store.db.get('SELECT same FROM word_docs WHERE digest = ?', [key]);
    if (!row) return true; // a file of an earlier version: the scan checks the digest
    return row[0] === 1 ? mayMatch(key) : wordMatched.has(key);
  };
}

operations.search_text = function searchText(request) {
  const rule = has(request, 'word_rule') ? request.word_rule : TEXT_V1; // CRD-TXT-10
  strict(request, {
    context: [true, isStr], query: [true, (v) => isQuery(v, rule)], offset: [false, (v) => isCount(v)], limit: [false, isLimit],
    filter: [false, isFilter], word_rule: [false, isWordRule],
  }); // CRD-TXT-8 steps 1 to 3
  const [context, members] = this.listing(request, 'search_text'); // steps 4 and 5
  const roots = this.contextRoots(context);
  const closures = sortedCp(new Set(roots)).filter((s) => this.kind(s) === 'snapshot').map((s) => [s, this.closure([s])]); // CRD-TXT-6 rule 2
  const query = words(encodeUtf8(request.query), rule).map((w) => w[2]);
  const n = query.length;
  const candidates = records(this, members, ['artifact'])
    .filter(([, desc]) => isTextMedia(desc.payload.media_type)); // CRD-TXT-2, CRD-ORD-1: ascending ref
  const mayMatch = candidateTest(this, query, rule);
  let items = [];
  for (const [ref, desc] of candidates) {
    const data = this.blob(desc.payload.digest, ref);
    if (data === null) {
      items.push(refused(['payload_missing'], [ref])); // CRD-TXT-5
      continue;
    }
    if (!mayMatch(desc.payload.digest)) continue;
    const snapshots = closures.filter(([, closure]) => closure.has(ref)).map(([s]) => s);
    const found = words(data, rule);
    for (let i = 0; i + n <= found.length; i++) { // CRD-TXT-4: each word start, so matches can overlap
      let same = true;
      for (let j = 0; j < n && same; j++) same = found[i + j][2] === query[j];
      if (same) {
        const selector = { selector_profile: BYTES, start: found[i][0], end: found[i + n - 1][1] };
        items.push(ok({ ref, snapshots: [...snapshots], selector }));
      }
    }
  }
  if (has(request, 'filter')) items = filterTextMatches(this, request.filter, items, members);
  const [out, bounded] = page(request, items); // CRD-ORD-2
  return this.result('search_text', out, context, bounded);
};

// Retrieval index search (document 24).

function isVector(value) {
  if (!Array.isArray(value) || value.length < 1 || value.length > MAX_DIMENSIONS) return false;
  for (const x of value) if (!isInt(x) || x < -128 || x > 127) return false;
  return true;
}

function bucket(folded, dimensions) {
  const hash = sha256(wordBytes(folded)); // IDX-MTH-4: hash folded bytes, including bytes above 127.
  return new DataView(hash.buffer).getUint32(0) % dimensions;
}

function termScorer(store, query, dimensions, members) {
  const wanted = new Map(); // At most 32 query buckets. One bit of a mask represents each bucket.
  for (const [, , word] of scanWords(encodeUtf8(query))) {
    const key = bucket(word, dimensions);
    if (!wanted.has(key)) wanted.set(key, 1 << wanted.size);
  }
  const memo = new Map(); // reference to its mask, or null if a text in its closure has no bytes
  const artifacts = new Map(); // digest to its mask, after the descriptor's own byte check
  const maskOf = (ref) => {
    const desc = members.has(ref) ? store.descriptor(ref) : null; // IDX-SRC-10
    if (desc?.kind !== 'artifact' || !isTextMedia(desc.payload.media_type)) return 0;
    const data = store.blob(desc.payload.digest, ref);
    if (data === null) return null;
    if (!artifacts.has(desc.payload.digest)) {
      let mask = 0;
      for (const [, , word] of scanWords(data)) mask |= wanted.get(bucket(word, dimensions)) ?? 0;
      artifacts.set(desc.payload.digest, mask);
    }
    return artifacts.get(desc.payload.digest);
  };
  return (unit) => {
    // IDX-MTH-3 and IDX-SRC-4: walk the closure once, from the leaves to the unit.
    const todo = [[unit, null]];
    while (todo.length) {
      const [ref, targets] = todo.pop();
      if (memo.has(ref)) continue;
      if (targets === null) {
        const edges = store.targets(ref);
        todo.push([ref, edges]);
        for (const target of edges) if (!memo.has(target)) todo.push([target, null]);
        continue;
      }
      let mask = maskOf(ref);
      for (const target of targets) {
        const part = memo.get(target);
        mask = mask === null || part === null ? null : mask | part;
      }
      memo.set(ref, mask);
    }
    let mask = memo.get(unit);
    if (mask === null) return null;
    let score = 0;
    for (; mask !== 0; mask &= mask - 1) score++; // IDX-MTH-5
    return score;
  };
}

function vectorScorer(store, ref, desc, units, query) {
  const data = store.blob(desc.vectors.digest, ref);
  if (data === null) throw failRefs(['payload_missing'], [ref]); // IDX-SRC-9 step 6
  if (!vectorForm(data, units, query.length)) throw failRefs(['payload_form'], [ref]); // step 7
  const signed = new Int8Array(data.buffer, data.byteOffset, data.byteLength);
  const stride = VECTOR_KEY_BYTES + query.length;
  return (_, i) => {
    const offset = i * stride + VECTOR_KEY_BYTES;
    let score = 0;
    for (let j = 0; j < query.length; j++) score += signed[offset + j] * query[j]; // IDX-VEC-6
    return score;
  };
}

const SEMANTIC_FIELDS = {
  __proto__: null,
  context: [true, isStr], index: [true, isDigest], query: [false, isQuery], vector: [false, isVector],
  model: [false, isModelText], offset: [false, isCount], limit: [false, isLimit], filter: [false, isFilter],
};

operations.semantic_search = function semanticSearch(request) {
  if (Object.keys(request).some((key) => !has(SEMANTIC_FIELDS, key))) throw fail('unknown_field');
  const supplied = has(request, 'vector');
  if (supplied !== has(request, 'model') || supplied === has(request, 'query')) throw fail('field_count');
  strict(request, SEMANTIC_FIELDS); // IDX-SRC-8 steps 1 to 3
  const [context, members] = this.listing(request, 'semantic_search'); // steps 4 and 5

  const index = request.index;
  const code = this.locate(index, members);
  if (code) throw failRefs([code], [index]); // IDX-SRC-9 step 1
  const desc = this.descriptor(index);
  if (desc.kind !== 'retrieval-index') throw failRefs(['unsupported_target_kind'], [index]); // step 2
  const { method, parameters, snapshot } = desc;
  const base = this.descriptor(snapshot);
  const stale = this.contextRoots(context).find((r) => r !== snapshot
    && this.kind(r) === 'snapshot' && this.descriptor(r).collection === base.collection);
  if (stale) throw failRefs(['index_stale'], [index, stale]); // step 3, IDX-STL-1
  if (method !== HASHED_TERMS && method !== SUPPLIED_VECTORS) {
    throw new Failure('unsupported', [reason('unsupported_profile', [index], [method])]); // step 4
  }
  if (supplied !== (method === SUPPLIED_VECTORS) || (supplied
      && (request.vector.length !== parameters.dimensions || request.model !== parameters.model.digest))) {
    throw failRefs(['index_query_mismatch'], [index]); // step 5
  }
  const units = base.units ?? [];
  const scoreOf = supplied ? vectorScorer(this, index, desc, units, request.vector)
    : termScorer(this, request.query, parameters.dimensions, members);
  const scored = [];
  const absent = [];
  for (let i = 0; i < units.length; i++) {
    const unit = units[i];
    if (!members.has(unit)) continue; // IDX-SRC-10, IDX-LAY-4
    const score = scoreOf(unit, i);
    if (score === null) absent.push(unit); // IDX-SRC-4
    else if (supplied || score > 0) {
      const id = this.descriptor(unit).logical_id;
      scored.push([id === undefined, id ?? '', unit, score]);
    }
  }
  scored.sort((a, b) => b[3] - a[3] || unitOrder(a, b)); // IDX-SRC-6
  const outcomes = has(request, 'filter') ? filtered(this, request.filter, scored.map((s) => s[2]), members) : null;
  const entries = [];
  for (let i = 0; i < scored.length; i++) {
    const [none, id, ref, score] = scored[i];
    const outcome = outcomes ? outcomes[i][1] : true;
    if (outcome === false) continue;
    entries.push(outcome === true
      ? ok({ __proto__: null, ref, kind: 'knowledge-unit', logical_id: none ? null : id, snapshot, index, score }) : outcome);
  }
  for (const unit of absent) entries.push(refused(['payload_missing'], [unit])); // units are in reference order
  const [items, bounded] = page(request, entries);
  return this.result('semantic_search', items, context, bounded);
};

// The start objects and each object that their references reach, that are not in `seen`. The walk adds them to
// `seen`, so walks that share it visit each object one time.
function walk(store, start, seen) {
  const out = new Set(start.filter((r) => !seen.has(r)));
  for (const r of out) seen.add(r);
  const todo = [...out];
  for (let i = 0; i < todo.length; i++) {
    for (const target of store.targets(todo[i])) {
      if (!seen.has(target)) {
        seen.add(target);
        out.add(target);
        todo.push(target);
      }
    }
  }
  return out;
}

// The unit order of CRD-TXT-9: the units with a logical ID first, by logical ID, then by reference.
function unitOrder(a, b) {
  if (a[0] !== b[0]) return a[0] ? 1 : -1;
  return cpCompare(a[1], b[1]) || cpCompare(a[2], b[2]);
}

// CRD-TXT-9. Check the units that contain a text match in their closure (KND-DEP-3, BND-UNT-1).
function filterTextMatches(store, flt, items, members) {
  const hits = new Set(items.filter((e) => e.status === 'ok').map((e) => e.ref));
  if (!hits.size) return items;
  // The walks of the outcomes go forward from the units, through the references only, and share one set of seen
  // objects. Thus each walk visits an object one time, and no walk goes to an object outside the context closure.
  const units = records(store, members, ['knowledge-unit'])
    .map(([unit, desc]) => [!has(desc, 'logical_id'), has(desc, 'logical_id') ? desc.logical_id : '', unit])
    .sort(unitOrder);
  const outcomes = new Map();
  if (units.length) {
    const checked = filtered(store, flt, units.map((u) => u[2]), members);
    const seen = new Set();
    const give = (starts, outcome) => {
      for (const ref of walk(store, starts, seen)) if (hits.has(ref)) outcomes.set(ref, outcome);
    };
    give(checked.filter(([, o]) => o === true).map(([u]) => u), true); // a match of one unit keeps the item
    for (const [unit, o] of checked) if (o !== true && o !== false) give([unit], o); // else the first failed check
    give(checked.filter(([, o]) => o === false).map(([u]) => u), false);
  }
  const kept = [];
  let lastRejected = null;
  for (const entry of items) { // CRD-ORD-1: keep each item in artifact order
    if (entry.status !== 'ok') {
      kept.push(entry); // CRD-TXT-5
      continue;
    }
    const ref = entry.ref;
    const outcome = outcomes.has(ref) ? outcomes.get(ref) : null;
    if (outcome === true) kept.push(entry);
    else if (ref !== lastRejected) {
      if (outcome === null) kept.push(refused(['no_metadata'], [ref]));
      else if (outcome !== false) kept.push(outcome);
      lastRejected = ref;
    }
  }
  return kept;
}

// Discovery (document 09 topic LST)

// Step 5 of DSC-LST-1: one unknown_kind for each name that is not a registered kind (KND-REG-2, LYR-PRF-1).
function knownKinds(store, request) {
  const unknown = (has(request, 'kinds') ? request.kinds : []).filter((k) => !registered(k, store.profiles));
  if (unknown.length) throw new Failure('unsupported', unknown.map(() => reason('unknown_kind')));
}

// The revisions of each item key, in ascending order (LIF-ITM-2), as [key, refs] in the item order (LIF-ITM-3).
// A key is [kind, no logical ID, the logical ID or else the reference].
function itemKeys(store, refs) {
  const out = new Map();
  for (const ref of sortedCp(refs)) {
    const desc = store.descriptor(ref);
    const none = !has(desc, 'logical_id');
    const key = [desc.kind, none, none ? ref : desc.logical_id];
    const name = JSON.stringify(key);
    if (!out.has(name)) out.set(name, [key, []]);
    out.get(name)[1].push(ref);
  }
  const order = (a, b) => cpCompare(a[0], b[0]) || (a[1] === b[1] ? 0 : a[1] ? 1 : -1) || cpCompare(a[2], b[2]);
  return [...out.values()].sort((x, y) => order(x[0], y[0]));
}

operations.list_items = function listItems(request) {
  strict(request, {
    context: [true, isStr], kinds: [false, isNames],
    logical_ids: [false, (v) => Array.isArray(v) && v.every((k) => isStr(k) && k !== '')],
    offset: [false, (v) => isCount(v)], limit: [false, isLimit], filter: [false, isFilter],
  }, ['kinds', 'logical_ids'], ['kinds', 'logical_ids']); // DSC-LST-1
  const [context, members] = this.listing(request, 'list_items'); // context_expired before unknown_kind
  knownKinds(this, request);
  const kinds = has(request, 'kinds') ? request.kinds : null;
  const lids = has(request, 'logical_ids') ? request.logical_ids : null;
  let entries = [];
  for (const [[kind, none, id], refs] of itemKeys(this, members)) { // DSC-LST-2, DSC-LST-3
    const lid = none ? null : id;
    if ((kinds === null || kinds.includes(kind)) && (lids === null || lids.includes(lid))) {
      for (const r of refs) entries.push(ok({ ref: r, kind, logical_id: lid }));
    }
  }
  if (has(request, 'filter')) { // DSC-FLT-5: a match keeps its item, a failed check gives its outcome, no match gives no item
    const checked = filtered(this, request.filter, entries.map((e) => e.ref), members);
    entries = entries.flatMap((e, i) => {
      const o = checked[i][1];
      return o === true ? [e] : o === false ? [] : [o];
    });
  }
  const [out, bounded] = page(request, entries);
  return this.result('list_items', out, context, bounded);
};
