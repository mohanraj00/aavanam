// The forms of the requests of a user store and its reason codes (document 28, USR-PRF-2 and USR-PRF-7). The body of a
// backup has the same forms.

import { canonical, isObject, validString } from './jsontext.mjs';
import { base64Size, Failure, reason, REASON_STATUS } from './common.mjs';
import { has, isInt } from './descriptors.mjs';

// The reason table of the profile (USR-PRF-2)
export const USER_REASONS = {
  unknown_user_key: 'not_found', unknown_revision: 'not_found', record_erased: 'not_found', unknown_request: 'not_found',
  request_erased: 'not_found', intent_missing: 'not_found', receipt_missing: 'not_found', source_missing: 'not_found',
  source_erased: 'incompatible', request_conflict: 'incompatible', revision_moved: 'incompatible', number_moved: 'incompatible',
  writer_busy: 'incompatible', writer_lost: 'incompatible', repeated_key: 'failed', seal_limit: 'failed',
  store_not_empty: 'incompatible', store_mismatch: 'incompatible', backup_too_large: 'failed', backup_invalid: 'failed',
  unknown_backup_format: 'incompatible', backup_refused: 'failed', store_superseded: 'incompatible', generation_conflict: 'incompatible',
};
export const STATUS = { ...REASON_STATUS, ...USER_REASONS };

export function refuse(code) {
  return new Failure(STATUS[code], [reason(code)]);
}

// The form of a value (USR-PRF-7)

export const text = (v) => typeof v === 'string' && v !== '' && validString(v);
export const anyText = (v) => typeof v === 'string' && validString(v);
export const atLeast = (least) => (v) => isInt(v) && v >= least && v <= Number.MAX_SAFE_INTEGER;
export const oneOf = (...values) => (v) => typeof v === 'string' && values.includes(v);
export const textSet = (least, entry) => (v) => Array.isArray(v) && v.length >= least && v.every(entry) && new Set(v).size === v.length;

// Bytes in their one canonical encoding. Only the last group of a base64 text can have a different encoding of its bytes.
export function data(v) {
  return base64Size(v) >= 0 && btoa(atob(v.slice(-4))) === v.slice(-4);
}

// A list of objects. `form` gives the required and the optional fields of one entry.
export class Entries {
  constructor(form, { least = 0, set = false } = {}) {
    this.form = form;
    this.least = least;
    this.set = set;
  }
}

export const SOURCES = new Entries((entry) => [has(entry, 'request') ? { request: text } : { key: text, revision: atLeast(1) }], { set: true });

// A number that a restore can make higher by 1 (USR-BAK-6)
export const below = (least) => (v) => atLeast(least)(v) && v < Number.MAX_SAFE_INTEGER;

// Bytes of one size
export const sized = (size) => (v) => data(v) && base64Size(v) === size;

// An object of a form, as one value
export function nested(form) {
  return (v) => {
    if (!isObject(v)) return false;
    try {
      check(v, form);
      return true;
    } catch (e) {
      if (e instanceof Failure) return false;
      throw e;
    }
  };
}

export const GENERATION = nested([{ number: below(1), id: text }]);
export const ERASE = { key: text, revision: atLeast(1), sequence: below(1), generation: GENERATION }; // USR-ERS-7

// Check an object. `form` has the required and the optional fields.
export function check(value, [required, optional = {}]) {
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
    if (want.set && new Set(value[name].map(canonical)).size < value[name].length) throw refuse('field_type');
  }
}
