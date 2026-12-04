// JSON form checks, the canonical encoding and digests (STS-MAL-3 step 1, IDN-CAN-1, IDN-DIG-1).
//
// Each object that this module makes has no prototype, so a key such as `__proto__` is a plain member.
// The reader takes JSON from a source that the application does not control.

import { sha256 } from './sha.mjs';

export class FormError extends Error {
  constructor(codes) {
    super(codes[0]);
    this.codes = codes;
  }
}

// A number of a request that is outside I-JSON (Lenient mode). It is not a JS number, so each field check
// that wants a number refuses it, and isIjson gives false.
export class LossyNumber {
  constructor(token) {
    this.token = token;
  }
}

const HEX = '0123456789abcdef';
const utf8 = new TextEncoder();

export function hex(bytes) {
  let s = '';
  for (const b of bytes) s += HEX[b >> 4] + HEX[b & 15];
  return s;
}

export function digest(data) {
  return 'sha256:' + hex(sha256(typeof data === 'string' ? utf8.encode(data) : data));
}

export function isDigest(value) {
  if (typeof value !== 'string' || value.length !== 71 || !value.startsWith('sha256:')) return false;
  for (let i = 7; i < 71; i++) {
    const c = value.charCodeAt(i);
    if (!((c >= 48 && c <= 57) || (c >= 97 && c <= 102))) return false;
  }
  return true;
}

// I-JSON (RFC 7493 section 2.1): no lone surrogate and no Unicode noncharacter.
export function validString(s) {
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if (c >= 0xd800 && c <= 0xdbff) {
      const low = s.charCodeAt(i + 1);
      if (!(low >= 0xdc00 && low <= 0xdfff)) return false;
      const cp = 0x10000 + ((c - 0xd800) << 10) + (low - 0xdc00);
      if ((cp & 0xfffe) === 0xfffe) return false;
      i++;
      continue;
    }
    if (c >= 0xdc00 && c <= 0xdfff) return false;
    if ((c >= 0xfdd0 && c <= 0xfdef) || (c & 0xfffe) === 0xfffe) return false;
  }
  return true;
}

export function isObject(v) {
  return v !== null && typeof v === 'object' && !Array.isArray(v) && !(v instanceof LossyNumber);
}

export function obj(entries = []) {
  const o = Object.create(null);
  for (const [k, v] of entries) o[k] = v;
  return o;
}

// The exact decimal value of a number token: sign, digits with no leading or trailing zero, and exponent.
function normal(token) {
  let neg = false;
  if (token.startsWith('-')) {
    neg = true;
    token = token.slice(1);
  }
  let mantissa = token;
  let exponent = '';
  const e = token.search(/[eE]/);
  if (e >= 0) {
    mantissa = token.slice(0, e);
    exponent = token.slice(e + 1);
  }
  const [whole, frac = ''] = mantissa.split('.');
  const all = (whole + frac).replace(/^0+/, '');
  const trimmed = all.replace(/0+$/, '');
  if (trimmed === '') return { neg: false, digits: '', exp: 0n };
  let exp = BigInt(all.length - trimmed.length) - BigInt(frac.length);
  if (exponent !== '') exp += BigInt(exponent.startsWith('+') ? exponent.slice(1) : exponent);
  return { neg, digits: trimmed, exp };
}

// A number token that is finite as a double and whose canonical form has the same value (STS-MAL-3).
export function kept(token) {
  const x = Number(token);
  if (!Number.isFinite(x)) return false;
  const a = normal(token);
  const b = normal(esNumber(x));
  if (a.digits === '' || b.digits === '') return a.digits === b.digits;
  return a.neg === b.neg && a.digits === b.digits && a.exp === b.exp;
}

// The ECMAScript form of a finite number (RFC 8785 section 3.2.2.3) is the JS string form, with 0 for -0.
export function esNumber(x) {
  return x === 0 ? '0' : String(x);
}

const NUMBER = /-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][-+]?[0-9]+)?/y;

function isSpace(c) {
  return c === 0x20 || c === 0x09 || c === 0x0a || c === 0x0d;
}

// Parse a JSON text (a JS string) with an explicit stack. Strict mode is the reader of a descriptor: a
// lone surrogate, a noncharacter or a number outside I-JSON gives `non_ijson_value`. Lenient mode is the
// reader of a request: such values stay, and the operation checks its own fields.
export function parse(text, { lenient = false } = {}) {
  let duplicates = 0;
  let outside = 0;
  let i = 0;
  const n = text.length;
  const malformed = () => new FormError(['malformed_json']);
  const space = () => {
    while (i < n && isSpace(text.charCodeAt(i))) i++;
  };
  const str = () => {
    i++; // the opening quotation mark
    let out = '';
    let start = i;
    for (;;) {
      if (i >= n) throw malformed();
      const c = text.charCodeAt(i);
      if (c === 0x22) {
        out += text.slice(start, i);
        i++;
        if (!validString(out) && !lenient) outside++;
        return out;
      }
      if (c < 0x20) throw malformed();
      if (c !== 0x5c) {
        i++;
        continue;
      }
      out += text.slice(start, i);
      const e = text[i + 1];
      i += 2;
      switch (e) {
        case '"': out += '"'; break;
        case '\\': out += '\\'; break;
        case '/': out += '/'; break;
        case 'b': out += '\b'; break;
        case 'f': out += '\f'; break;
        case 'n': out += '\n'; break;
        case 'r': out += '\r'; break;
        case 't': out += '\t'; break;
        case 'u': {
          const h = text.slice(i, i + 4);
          if (!/^[0-9a-fA-F]{4}$/.test(h)) throw malformed();
          out += String.fromCharCode(parseInt(h, 16));
          i += 4;
          break;
        }
        default:
          throw malformed();
      }
      start = i;
    }
  };
  const scalar = () => {
    for (const [word, value] of [['null', null], ['true', true], ['false', false]]) {
      if (text.startsWith(word, i)) {
        i += word.length;
        return value;
      }
    }
    NUMBER.lastIndex = i;
    const m = NUMBER.exec(text);
    if (!m) throw malformed();
    i += m[0].length;
    if (kept(m[0])) return Number(m[0]);
    if (lenient) return new LossyNumber(m[0]);
    outside++;
    return 0;
  };
  const key = (frame) => {
    if (text.charCodeAt(i) !== 0x22) throw malformed();
    frame.key = str();
    if (Object.hasOwn(frame.value, frame.key)) duplicates++;
    space();
    if (text[i] !== ':') throw malformed();
    i++;
    space();
  };
  if (text.charCodeAt(0) === 0xfeff) throw malformed();
  const stack = [];
  space();
  for (;;) {
    let value;
    const c = text[i];
    if (c === '"') value = str();
    else if (c === '{' || c === '[') {
      i++;
      space();
      if (text[i] === (c === '{' ? '}' : ']')) {
        i++;
        value = c === '{' ? obj() : [];
      } else {
        const frame = { isObject: c === '{', value: c === '{' ? obj() : [], key: null };
        stack.push(frame);
        if (frame.isObject) key(frame);
        continue;
      }
    } else value = scalar();
    for (;;) {
      space();
      if (stack.length === 0) {
        if (i !== n) throw malformed();
        if (duplicates) throw new FormError(Array(duplicates).fill('duplicate_key'));
        if (outside) throw new FormError(Array(outside).fill('non_ijson_value'));
        return value;
      }
      const frame = stack[stack.length - 1];
      if (frame.isObject) frame.value[frame.key] = value;
      else frame.value.push(value);
      const d = text[i];
      if (d === (frame.isObject ? '}' : ']')) {
        stack.pop();
        value = frame.value;
        i++;
        continue;
      }
      if (d !== ',') throw malformed();
      i++;
      space();
      if (frame.isObject) key(frame);
      break;
    }
  }
}

const strictDecoder = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true });

// Decode UTF-8 bytes. Invalid UTF-8 gives `malformed_json`.
export function decode(bytes) {
  try {
    return strictDecoder.decode(bytes);
  } catch {
    throw new FormError(['malformed_json']);
  }
}

export function parseBytes(bytes, options) {
  return parse(decode(bytes), options);
}

// A JSON value that agrees with I-JSON (RFC 7493), with no recursion.
export function isIjson(value) {
  const todo = [value];
  while (todo.length) {
    const v = todo.pop();
    if (v instanceof LossyNumber) return false;
    if (typeof v === 'string') {
      if (!validString(v)) return false;
    } else if (typeof v === 'number') {
      if (!Number.isFinite(v)) return false;
    } else if (Array.isArray(v)) {
      for (const x of v) todo.push(x); // no spread: a spread of a long array exceeds the argument limit
    }
    else if (v !== null && typeof v === 'object') {
      for (const k of Object.keys(v)) {
        if (!validString(k)) return false;
        todo.push(v[k]);
      }
    } else if (typeof v !== 'boolean' && v !== null) return false;
  }
  return true;
}

function compareUnits(a, b) {
  return a < b ? -1 : a > b ? 1 : 0; // JS compares strings by UTF-16 code units (RFC 8785 section 3.2.3)
}

// The RFC 8785 form of a JSON value, with no recursion (IDN-CAN-1).
export function canonical(value) {
  const out = [];
  const todo = [value];
  const TOKEN = Symbol.for('token');
  while (todo.length) {
    const v = todo.pop();
    if (v !== null && typeof v === 'object' && v[TOKEN] !== undefined) out.push(v[TOKEN]);
    else if (Array.isArray(v)) {
      todo.push({ [TOKEN]: ']' });
      for (let k = v.length - 1; k >= 0; k--) {
        todo.push(v[k]);
        if (k > 0) todo.push({ [TOKEN]: ',' });
      }
      todo.push({ [TOKEN]: '[' });
    } else if (v instanceof LossyNumber) throw new FormError(['non_ijson_value']);
    else if (v !== null && typeof v === 'object') {
      const keys = Object.keys(v).sort(compareUnits);
      todo.push({ [TOKEN]: '}' });
      for (let k = keys.length - 1; k >= 0; k--) {
        todo.push(v[keys[k]]);
        todo.push({ [TOKEN]: (k > 0 ? ',' : '') + JSON.stringify(keys[k]) + ':' });
      }
      todo.push({ [TOKEN]: '{' });
    } else if (typeof v === 'number') out.push(esNumber(v));
    else out.push(JSON.stringify(v));
  }
  return out.join('');
}

// The digest of the canonical form in UTF-8 (IDN-CAN-2).
export function revision(value) {
  return digest(canonical(value));
}

// A copy of a JSON value that shares no object or list with it, with no recursion.
export function detached(value) {
  const top = [null];
  const todo = [[top, 0, value]];
  while (todo.length) {
    const [parent, key, v] = todo.pop();
    if (Array.isArray(v)) {
      parent[key] = new Array(v.length);
      v.forEach((x, k) => todo.push([parent[key], k, x]));
    } else if (v !== null && typeof v === 'object' && !(v instanceof LossyNumber)) {
      parent[key] = obj();
      for (const k of Object.keys(v)) todo.push([parent[key], k, v[k]]);
    } else parent[key] = v;
  }
  return top[0];
}
