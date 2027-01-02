// The result envelopes, the reason table and the request checks that each operation shares (document 03).

import { canonical, isDigest, isIjson, isObject, LossyNumber, validString } from './jsontext.mjs';
import { has, isInt, isSelector, keysAre } from './descriptors.mjs';
import { BASE_PROFILE } from './kinds.mjs';
import { blanked } from './separators.mjs';

export const REASON_STATUS = {
  bounds_reached: 'partial', items_not_ok: 'partial',
  missing_target: 'not_found', unknown_ref: 'not_found', unknown_candidate: 'not_found',
  unknown_producer_key: 'not_found', producer_removed: 'not_found', not_in_context: 'not_found',
  payload_missing: 'not_found', removed: 'not_found',
  unbound_role: 'unresolved', no_head: 'unresolved', unknown_column: 'unresolved', no_metadata: 'unresolved',
  missing_value: 'unresolved', no_match: 'unresolved',
  multiple_heads: 'ambiguous', overlay_conflict: 'ambiguous', collection_conflict: 'ambiguous',
  descriptor_profile_mismatch: 'incompatible', runtime_profile_mismatch: 'incompatible',
  role_schema_mismatch: 'incompatible', schema_mismatch: 'incompatible', value_type: 'incompatible',
  unmatched_dependency: 'incompatible', binding_skew: 'incompatible', layer_scope_mismatch: 'incompatible',
  layer_base_mismatch: 'incompatible', index_stale: 'incompatible', index_query_mismatch: 'incompatible',
  root_mismatch: 'incompatible',
  key_set_version: 'incompatible', requirement_missing: 'incompatible', head_moved: 'incompatible',
  check_outside_snapshot: 'incompatible', receipt_rejected: 'incompatible', activation_required: 'incompatible',
  activation_mismatch: 'incompatible', lock_has_snapshot: 'incompatible', lock_outside_snapshot: 'incompatible',
  change_outside_lock: 'incompatible', removal_refused: 'incompatible', producer_key_conflict: 'incompatible',
  log_moved: 'incompatible',
  unknown_kind: 'unsupported', unsupported_target_kind: 'unsupported', unsupported_operation: 'unsupported',
  unsupported_profile: 'unsupported', unsupported_selector: 'unsupported', unsupported_budget: 'unsupported',
  unsupported_dependents: 'unsupported', capability_unavailable: 'unsupported', read_only_store: 'unsupported',
  read_only_mode: 'unsupported', producer_section_absent: 'unsupported', unsupported_role: 'unsupported',
  reserved_profile: 'unsupported',
  malformed_json: 'failed', duplicate_key: 'failed', non_ijson_value: 'failed', unknown_field: 'failed',
  field_count: 'failed', field_type: 'failed', selector_range: 'failed', excerpt_mismatch: 'failed',
  payload_form: 'failed', values_form: 'failed', bundle_incomplete: 'failed', statement_required: 'failed',
  trust_root_absent: 'failed', compromised_key: 'failed', unknown_key: 'failed', signature_invalid: 'failed',
  statement_mismatch: 'failed', unsigned_content: 'failed', native_id_conflict: 'failed',
  section_violation: 'failed', replacement_kind: 'failed', digest_mismatch: 'failed', size_mismatch: 'failed',
  descriptor_mismatch: 'failed',
  context_expired: 'failed', deadline_exceeded: 'failed', storage_error: 'failed', incomplete_result: 'failed',
  batch_aborted: 'failed',
};

// The profile of each reserved operation (RSV-LST-1)
export const RESERVED = {
  workspace_open: 'aavanam/workspace/v1', workspace_append: 'aavanam/workspace/v1',
  workspace_read: 'aavanam/workspace/v1', lease_acquire: 'aavanam/lease/v1', lease_release: 'aavanam/lease/v1',
  open_cross_catalog_context: 'aavanam/cross-catalog/v1', query_build_inputs: 'aavanam/query-build/v1',
  semantic_search: 'aavanam/semantic-index/v1', declare_signed_collection: 'aavanam/signed-activation/v1',
  rotate_key_set: 'aavanam/signed-activation/v1', publish_signed: 'aavanam/signed-activation/v1',
  rotate_root: 'aavanam/signed-activation/v1', mark_compromise: 'aavanam/signed-activation/v1',
  declare_statement_root: 'aavanam/signed-bundle/v1', rotate_statement_keys: 'aavanam/signed-bundle/v1',
};

// The order of rule 6 of STS-ENV-3
export const ORDER = ['failed', 'unsupported', 'incompatible', 'ambiguous', 'unresolved', 'not_found'];

// The operations whose row in the operation table has `partial` (STS-ENV-3)
export const PARTIAL = new Set(['query_data', 'search', 'context_bundle', 'evidence', 'coverage', 'observations',
  'render', 'compare', 'impact', 'snapshot_changes', 'list_items', 'search_text', 'semantic_search', 'item_history',
  'read_many']);

// An outcome that ends a call with an envelope and no items.
// A check that needs an asynchronous step before the store can give its result, for example a signature check
// of the Web Crypto API. `resolve()` does the step. Store.prototype.callChecked then runs the call again.
export class Pending extends Error {
  async resolve() {
    throw new Error('Pending.resolve has no step');
  }
}

export class Failure extends Error {
  constructor(status, reasons) {
    super(status);
    this.status = status;
    this.reasons = reasons;
  }
}

// A request that the API could not parse as a JSON value. Store.call gives its reasons in a failed envelope,
// after the checks of the operation and of the role (STS-MAL-1, STS-MAL-5).
export class Unparsed {
  constructor(codes) {
    this.codes = codes;
  }
}

export function reason(code, refs = [], capabilities = []) {
  return { __proto__: null, code, refs: [...refs], capabilities: [...capabilities] };
}

export function fail(...codes) {
  return failList(codes);
}

// The same as `fail`, for a list that can be long. A spread of a long list exceeds the argument limit.
export function failList(codes) {
  return new Failure(REASON_STATUS[codes[0]], codes.map((c) => reason(c)));
}

export function failRefs(codes, refs) {
  return new Failure(REASON_STATUS[codes[0]], codes.map((c) => reason(c, refs)));
}

// Tell if an error is the failure of a stored descriptor that does not agree with its reference (CTX-CHK-1).
export function isMismatch(e) {
  return e instanceof Failure && e.reasons[0].code === 'descriptor_mismatch';
}

export function item(status = 'ok', reasons = [], fields = {}) {
  return { __proto__: null, status, reasons: [...reasons], ...fields };
}

export const ok = (fields) => item('ok', [], fields);

// An item with the status of its first code (STS-RSN-3).
export function refused(codes, refs = []) {
  return item(REASON_STATUS[codes[0]], codes.map((c) => reason(c, refs)));
}

// Rule 6 of STS-ENV-3: the first status in ORDER, with the reasons of the outcomes that have it.
export function firstStatus(outcomes) {
  const status = ORDER.find((s) => outcomes.some((o) => o.status === s));
  return [status, outcomes.filter((o) => o.status === status).flatMap((o) => o.reasons)];
}

// Rules 4 to 6 of STS-ENV-3.
export function summary(items, operation) {
  if (items.every((i) => i.status === 'ok')) return ['ok', []];
  if (PARTIAL.has(operation) && items.some((i) => i.status === 'ok')) return ['partial', [reason('items_not_ok')]];
  return firstStatus(items.filter((i) => i.status !== 'ok'));
}

export function envelope(operation, status, reasons, items = null, context = null, fields = {}) {
  const out = { __proto__: null, status, reasons, operation, operation_profile: BASE_PROFILE, context, ...fields };
  if (items !== null) out.items = items;
  return out;
}

export const isCount = (value, least = 0) => isInt(value) && value >= least;
export const isStr = (value) => typeof value === 'string';
// A string that the store keeps in a descriptor, so it must agree with I-JSON (KND-SCH-4).
export const isText = (value) => typeof value === 'string' && validString(value);
export const isRefs = (value, empty = false) => Array.isArray(value) && (empty || value.length > 0) && value.every(isDigest);
// A list of one or more digests with no duplicate, the form of `withheld` (BUN-MAN-1).
export const isDigests = (value) => isRefs(value) && new Set(value).size === value.length;
// The number of Unicode code points of a string, the length of Python.
export const length = (s) => [...s].length;

// A key for the set of distinct JSON values of a list, as the repr of the Python reference compares them.
export function valueKey(x) {
  if (x instanceof LossyNumber) return 'n:' + x.token;
  if (typeof x === 'string') return 's:' + x;
  if (typeof x === 'number') return 'n:' + x;
  try {
    return typeof x + ':' + canonical(x);
  } catch {
    return typeof x + ':?';
  }
}

const distinct = (list) => new Set(list.map(valueKey)).size === list.length;

// Check the request fields. `fields` maps each field to [required, test]. Each problem gives `code`.
export function form(request, fields, code = 'field_type') {
  const names = Object.keys(fields);
  const good = Object.keys(request).every((f) => names.includes(f))
    && names.every((f) => !fields[f][0] || has(request, f))
    && names.every((f) => !has(request, f) || fields[f][1](request[f]));
  if (!good) throw fail(code);
}

// Check the request form: unknown_field, then field_count, then field_type (PUB-CND-1, PUB-HED-2, RND-DOC-1).
// A field in `sets` with a duplicate gives field_count (KND-SCH-5). A field in `many` has a count of 1..n.
export function strict(request, fields, sets = [], many = []) {
  const names = Object.keys(fields);
  if (Object.keys(request).some((f) => !names.includes(f))) throw fail('unknown_field');
  if (names.some((f) => fields[f][0] && !has(request, f))) throw fail('field_count');
  if (many.some((f) => Array.isArray(request[f]) && request[f].length === 0 && has(request, f))) throw fail('field_count');
  if (sets.some((f) => has(request, f) && Array.isArray(request[f]) && !distinct(request[f]))) throw fail('field_count');
  if (!names.every((f) => !has(request, f) || fields[f][1](request[f]))) throw fail('field_type');
}

// The word rules of CRD-TXT-10. The name of a rule is also the name of the capability that a request with it needs.
export const TEXT_V1 = 'aavanam/text/v1';
export const TEXT_V2 = 'aavanam/text/v2';
export const isWordRule = (value) => value === TEXT_V1 || value === TEXT_V2;

// CRD-TXT-3 rule 1: a word is a maximal sequence of word bytes. The folded form folds only A to Z.
export function words(bytes, rule = TEXT_V1) {
  return [...scanWords(rule === TEXT_V2 ? blanked(bytes) : bytes)];
}

export function* scanWords(bytes) {
  let i = 0;
  const n = bytes.length;
  while (i < n) {
    if (!isWordByte(bytes[i])) {
      i++;
      continue;
    }
    const start = i;
    let folded = '';
    while (i < n && isWordByte(bytes[i])) {
      const b = bytes[i];
      folded += String.fromCharCode(b >= 0x41 && b <= 0x5a ? b + 32 : b);
      i++;
    }
    yield [start, i, folded]; // the folded form has one char for each byte (latin1)
  }
}

export function wordBytes(folded) {
  const bytes = new Uint8Array(folded.length);
  for (let i = 0; i < folded.length; i++) bytes[i] = folded.charCodeAt(i);
  return bytes;
}

function isWordByte(b) {
  return (b >= 0x30 && b <= 0x39) || (b >= 0x41 && b <= 0x5a) || (b >= 0x61 && b <= 0x7a) || b >= 0x80;
}

const utf8 = new TextEncoder();
export const encodeUtf8 = (s) => utf8.encode(s);

// A query of CRD-TXT-8: 1 to 1024 Unicode scalar values, with 1 to 32 words of the word rule.
export function isQuery(value, rule = TEXT_V1) {
  if (typeof value !== 'string' || value.length > 2048) return false;
  const n = length(value);
  if (n < 1 || n > 1024 || !validSurrogates(value)) return false;
  const count = words(utf8.encode(value), rule).length;
  return count >= 1 && count <= 32;
}

export function validSurrogates(s) {
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if (c >= 0xd800 && c <= 0xdbff) {
      const low = s.charCodeAt(i + 1);
      if (!(low >= 0xdc00 && low <= 0xdfff)) return false;
      i++;
    } else if (c >= 0xdc00 && c <= 0xdfff) return false;
  }
  return true;
}

// CRD-TXT-2: the part before the first `;`, without ASCII spaces at its ends, with A to Z folded, is text/<more>.
export function isTextMedia(mediaType) {
  const part = mediaType.split(';', 1)[0].replace(/^ +| +$/g, '').replace(/[A-Z]/g, (c) => c.toLowerCase());
  return part.startsWith('text/') && utf8.encode(part).length > 5;
}

export const ROW = 'aavanam/row/v1'; // CRD-SEL-1

// The form of a read selector (CRD-SEL-1, REL-SEL-1, REL-SEL-3, ADP-SEL-4).
export function isReadSelector(value) {
  if (isObject(value) && value.selector_profile === ROW) {
    return keysAre(value, ['selector_profile', 'index']) && isCount(value.index);
  }
  return isSelector(value);
}

// The decoded size of strict base64 text, or -1. No decoded bytes are allocated.
export function base64Size(text) {
  if (typeof text !== 'string' || text.length % 4 !== 0) return -1;
  const padding = text.endsWith('==') ? 2 : text.endsWith('=') ? 1 : 0;
  if (/[^A-Za-z0-9+/]/.test(text.slice(0, text.length - padding))) return -1;
  return text.length / 4 * 3 - padding;
}

// Check the text with base64Size before decoding it. Each slice ends on a base64 group.
export function* base64Chunks(text) {
  for (let i = 0; i < text.length; i += 32768) {
    const decoded = atob(text.slice(i, i + 32768));
    const out = new Uint8Array(decoded.length);
    for (let j = 0; j < decoded.length; j++) out[j] = decoded.charCodeAt(j);
    yield out;
  }
}

// The bytes of strict base64 text (RFC 4648 section 4), or null.
export function fromB64(text) {
  const size = base64Size(text);
  if (size < 0) return null;
  const out = new Uint8Array(size);
  let offset = 0;
  for (const chunk of base64Chunks(text)) {
    out.set(chunk, offset);
    offset += chunk.length;
  }
  return out;
}

export function toB64(bytes) {
  let s = '';
  for (let i = 0; i < bytes.length; i += 0x8000) s += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  return btoa(s);
}

export function unb64(text) {
  const out = fromB64(text);
  if (out === null) throw fail('field_type');
  return out;
}

export function sameBytes(a, b) {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) if (a[i] !== b[i]) return false;
  return true;
}

export function concat(parts) {
  const out = new Uint8Array(parts.reduce((n, p) => n + p.length, 0));
  let at = 0;
  for (const p of parts) {
    out.set(p, at);
    at += p.length;
  }
  return out;
}

// Typed values and filters (DAT-DEC-1, DAT-DAY-1, DAT-RNG-1, DSC-FLT-8)

const DECIMAL = /^-?(0|[1-9][0-9]*)(\.[0-9]+)?$/;
const DAY = /^([0-9]{4})-([0-9]{2})-([0-9]{2})$/;
const MONTH_DAYS = [31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31];

// The value in the order of its declared type, or null if it is not a value of the type. A decimal is
// {v, s}: the BigInt of its digits and the count of its fraction digits, so it compares by its exact value
// (DAT-DEC-2). A date is the number y * 10000 + m * 100 + d of a calendar date with a year of 1 or more (DAT-DAY-2).
export function typed(kind, value) {
  if (typeof value !== 'string') return null;
  if (kind === 'decimal') {
    if (value.length > 64 || !DECIMAL.test(value)) return null; // the pattern is ASCII, so this is the Python length
    const neg = value.startsWith('-');
    const [whole, frac = ''] = (neg ? value.slice(1) : value).split('.');
    const v = BigInt(whole + frac);
    return { v: neg ? -v : v, s: frac.length };
  }
  const found = DAY.exec(value);
  if (!found) return null;
  const [y, m, d] = [Number(found[1]), Number(found[2]), Number(found[3])];
  const leap = y % 4 === 0 && (y % 100 !== 0 || y % 400 === 0);
  if (y < 1 || m < 1 || m > 12 || d < 1 || d > MONTH_DAYS[m - 1] + (m === 2 && leap ? 1 : 0)) return null;
  return y * 10000 + m * 100 + d;
}

// Compare two values of one type from `typed`: -1, 0 or 1.
export function compareTyped(a, b) {
  if (typeof a === 'number') return a < b ? -1 : a > b ? 1 : 0;
  const scale = Math.max(a.s, b.s);
  const x = a.v * 10n ** BigInt(scale - a.s);
  const y = b.v * 10n ** BigInt(scale - b.s);
  return x < y ? -1 : x > y ? 1 : 0;
}

// The form of a range clause (DAT-RNG-1).
export function isRangeClause(clause) {
  if (!isObject(clause) || !(clause.type === 'decimal' || clause.type === 'date')) return false;
  const match = clause.match;
  const values = match === 'contains' ? ['value'] : match === 'overlaps' ? ['start', 'end'] : null;
  if (values === null || !keysAre(clause, ['lower', 'upper', 'type', 'match', ...values])) return false;
  return typeof clause.lower === 'string' && typeof clause.upper === 'string'
    && values.every((f) => typed(clause.type, clause[f]) !== null);
}

const CLAUSES = ['equals', 'ranges', 'contains_any'];

// The form of a filter (DSC-FLT-8).
export function isFilter(value) {
  if (!isObject(value)) return false;
  const keys = Object.keys(value);
  if (!keys.some((k) => CLAUSES.includes(k)) || keys.some((k) => !CLAUSES.includes(k) && k !== 'precedence')) return false;
  if (has(value, 'contains_any')) {
    const members = value.contains_any;
    if (!(isObject(members) && Object.keys(members).length > 0 && isIjson(members)
      && Object.values(members).every((v) => Array.isArray(v) && v.length > 0 && !v.includes(null)))) return false;
  }
  const equals = has(value, 'equals') ? value.equals : { '-': 0 };
  const ranges = has(value, 'ranges') ? value.ranges : [{}];
  const precedence = has(value, 'precedence') ? value.precedence : [];
  return isObject(equals) && Object.keys(equals).length > 0 && isIjson(equals) && Object.values(equals).every((v) => v !== null)
    && Array.isArray(ranges) && ranges.length > 0 && (!has(value, 'ranges') || ranges.every(isRangeClause))
    && Array.isArray(precedence) && precedence.every((p) => typeof p === 'string');
}

export { isIjson };
