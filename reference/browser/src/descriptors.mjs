// The descriptor checks that need no store: STS-MAL-3 steps 2 and 3, and the normal form (IDN-CAN-1).

import { canonical, isDigest, isIjson, isObject, obj, validString } from './jsontext.mjs';
import { HASHED_TERMS, PROFILES, REF_TYPES, SETS, SUPPLIED_VECTORS, registered, schema } from './kinds.mjs';

export const BYTES = 'aavanam/bytes/v1';
export const NFC_TEXT = 'aavanam/nfc-text/v1'; // ADP-SEL-4
const LABEL = /^[a-z0-9.-]+\/[a-z0-9.-]+\/v[1-9][0-9]*$/; // a completeness label (LCK-CMPL-1)

// A check that fails. `codes` has one code for each affected value. `refs` names the affected references.
export class Refusal extends Error {
  constructor(codes, refs = []) {
    super(codes[0]);
    this.codes = codes;
    this.refs = refs;
  }
}

export const isInt = (v) => typeof v === 'number' && Number.isInteger(v);
export const has = (o, k) => Object.hasOwn(o, k);

// Compare two strings by code point, the order of Python and of the UTF-8 bytes.
export function cpCompare(a, b) {
  const n = Math.min(a.length, b.length);
  for (let i = 0; i < n; i++) {
    const x = a.codePointAt(i);
    const y = b.codePointAt(i);
    if (x !== y) return x < y ? -1 : 1;
    if (x > 0xffff) i++;
  }
  return a.length < b.length ? -1 : a.length > b.length ? 1 : 0;
}

export const sortedCp = (values) => [...values].sort(cpCompare);

// The keys of an object are exactly the names.
export function keysAre(value, names) {
  if (!isObject(value)) return false;
  const keys = Object.keys(value);
  return keys.length === names.length && names.every((k) => has(value, k));
}

// The form of a selector (REL-SEL-1, REL-SEL-3, ADP-SEL-4).
export function isSelector(value) {
  if (!isObject(value) || typeof value.selector_profile !== 'string' || !has(value, 'selector_profile')) return false;
  if (value.selector_profile !== BYTES && value.selector_profile !== NFC_TEXT) return true;
  return keysAre(value, ['selector_profile', 'start', 'end']) && isInt(value.start) && isInt(value.end)
    && value.start >= 0 && value.start <= value.end;
}

export function isPayload(value) {
  return keysAre(value, ['digest', 'media_type', 'size']) && isDigest(value.digest)
    && typeof value.media_type === 'string' && isInt(value.size) && value.size >= 0;
}

// The ranges of an excerpt (BUN-EXC-1, BUN-EXC-2).
export function isRanges(value) {
  if (!Array.isArray(value) || value.length === 0) return false;
  let end = 0;
  for (const r of value) {
    if (!(keysAre(r, ['start', 'end']) && isInt(r.start) && isInt(r.end) && end <= r.start && r.start <= r.end)) return false;
    end = r.end;
  }
  return true;
}

function agrees(vtype, value, field) {
  if (vtype === 'ref') return isDigest(value);
  if (vtype === 'ref-map') return isObject(value) && Object.keys(value).every((k) => validString(k) && isDigest(value[k]));
  if (vtype === 'payload') return isPayload(value);
  if (vtype === 'string') {
    if (field === 'completeness') return typeof value === 'string' && LABEL.test(value);
    return typeof value === 'string' && validString(value) && (field !== 'logical_id' || value !== '');
  }
  if (vtype === 'selector') return isSelector(value) || (field === 'operand_selectors' && value === null);
  return isIjson(value);
}

function isDimensions(value) {
  if (!keysAre(value, ['dimensions'])) return false;
  const n = value.dimensions;
  return isInt(n) && n >= 1 && n <= 65536;
}

export const MAX_DIMENSIONS = 4096;
const MAX_VECTOR_BYTES = 67108864;

// IDX-VEC-1: a request permits noncharacters. The descriptor JSON form check is stricter.
export function isModelText(value) {
  if (typeof value !== 'string' || value.length === 0 || value.length > 512) return false;
  let count = 0;
  for (const scalar of value) {
    const cp = scalar.codePointAt(0);
    if ((cp >= 0xd800 && cp <= 0xdfff) || ++count > 256) return false;
  }
  return true;
}

function isVectorParameters(value) {
  return keysAre(value, ['model', 'dimensions', 'element', 'similarity'])
    && keysAre(value.model, ['name', 'digest']) && isModelText(value.model.name) && isModelText(value.model.digest)
    && isInt(value.dimensions) && value.dimensions >= 1 && value.dimensions <= MAX_DIMENSIONS
    && value.element === 'int8' && value.similarity === 'dot';
}

export const VECTOR_KEY_BYTES = 32;

// IDX-VEC-3 and IDX-VEC-4: units is a set in ascending reference order (KND-SCH-5).
export function vectorForm(data, units, dimensions) {
  const step = VECTOR_KEY_BYTES + dimensions;
  if (data.length !== units.length * step) return false;
  const digit = (c) => c <= 57 ? c - 48 : c - 87; // references already passed isDigest
  for (let i = 0; i < units.length; i++) {
    const ref = units[i];
    for (let j = 0; j < VECTOR_KEY_BYTES; j++) {
      const k = 7 + 2 * j; // skip the sha256: prefix
      if (data[i * step + j] !== 16 * digit(ref.charCodeAt(k)) + digit(ref.charCodeAt(k + 1))) return false;
    }
  }
  return true;
}

// The normal form of a descriptor value, or a Refusal (STS-MAL-3 steps 2 and 3).
export function check(value, profiles = PROFILES) {
  if (!isObject(value)) throw new Refusal(['field_type']);
  if (!has(value, 'kind')) throw new Refusal(['field_count']);
  const kind = value.kind;
  if (typeof kind !== 'string') throw new Refusal(['field_type']);
  if (!registered(kind, profiles)) throw new Refusal(['unknown_kind']);
  const fields = schema(kind, profiles);
  const unknown = Object.keys(value).filter((f) => !has(fields, f));
  if (unknown.length) throw new Refusal(Array(unknown.length).fill('unknown_field'));
  const normal = obj();
  const counts = [];
  const types = [];
  for (const [field, [vtype, count]] of Object.entries(fields)) {
    if (!has(value, field)) {
      if (count === '1' || count === '1..n' || count === '1..n list') counts.push(field);
      continue;
    }
    const v = value[field];
    const many = count !== '1' && count !== '0..1' && vtype !== 'ref-map';
    if (!many) {
      if (!agrees(vtype, v, field) || (field === 'ranges' && kind === 'excerpt' && !isRanges(v))) types.push(field);
      normal[field] = v;
      continue;
    }
    if (!Array.isArray(v)) {
      types.push(field);
      continue;
    }
    if (v.length === 0 && count.startsWith('1')) {
      counts.push(field);
      continue;
    }
    for (const x of v) if (!agrees(vtype, x, field)) types.push(field);
    if (SETS.includes(count) && new Set(v.map(safeKey)).size !== v.length) counts.push(field);
    if (v.length) normal[field] = SETS.includes(count) && v.every((x) => typeof x === 'string') ? sortedCp(v) : v;
  }
  const selectors = normal.operand_selectors;
  if (kind === 'derivation' && selectors !== undefined && Array.isArray(normal.operands)
      && selectors.length !== normal.operands.length) counts.push('operand_selectors');
  if (kind === 'retrieval-index') {
    const supplied = normal.method === SUPPLIED_VECTORS;
    if (supplied !== has(normal, 'vectors')) counts.push('vectors'); // IDX-VEC-2
    if (has(normal, 'parameters') && !types.includes('parameters')) {
      if (supplied && !isVectorParameters(normal.parameters)) types.push('parameters'); // IDX-VEC-1
      if (normal.method === HASHED_TERMS && !isDimensions(normal.parameters)) types.push('parameters'); // IDX-MTH-6
    }
    if (supplied && has(normal, 'vectors') && !types.includes('vectors')
        && (normal.vectors.media_type !== 'application/octet-stream' || normal.vectors.size > MAX_VECTOR_BYTES)) {
      types.push('vectors'); // IDX-VEC-2
    }
  }
  if (counts.length) throw new Refusal(Array(counts.length).fill('field_count'));
  if (types.length) throw new Refusal(Array(types.length).fill('field_type'));
  return normal;
}

// A key for the duplicate check of a set: the type and the canonical form.
function safeKey(x) {
  try {
    return typeof x + ':' + canonical(x);
  } catch {
    return typeof x + ':' + String(x);
  }
}

// Each [field, reference] of the descriptor, the source of `refs` (KND-DEP-1).
export function references(descriptor, profiles = PROFILES) {
  const out = [];
  for (const [field, [vtype]] of Object.entries(schema(descriptor.kind, profiles))) {
    if (!REF_TYPES.includes(vtype) || !has(descriptor, field)) continue;
    const v = descriptor[field];
    const values = vtype === 'ref-map' ? Object.values(v) : Array.isArray(v) ? v : [v];
    for (const r of values) out.push([field, r]);
  }
  return out;
}

export function targets(kind, field, profiles = PROFILES) {
  return schema(kind, profiles)[field][2];
}

// The payload objects of the descriptor (KND-DEP-3).
export function payloads(descriptor, profiles = PROFILES) {
  return Object.entries(schema(descriptor.kind, profiles))
    .filter(([f, [vtype]]) => vtype === 'payload' && has(descriptor, f))
    .map(([f]) => descriptor[f]);
}
