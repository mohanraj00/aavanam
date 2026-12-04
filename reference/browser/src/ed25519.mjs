// The Ed25519 check of SGN-SIG-2 and SGN-SIG-3. The Web Crypto API does the signature check. The reader
// does only the public key check, which the Web Crypto API does not do. That check follows `ValidPublicKey`
// in backend/signature/signature.go and uses BigInt.
//
// The store is synchronous, and `crypto.subtle.verify` gives a promise. Thus `verify` gives a result only
// from the kept results. For a check that has no result yet, it throws `Unchecked`. The store then rolls
// back, `Unchecked.resolve()` does the check, and the store runs the call again (Store.prototype.callChecked).

import { Pending } from './common.mjs';
import { sha256 } from './sha.mjs';

const P = (1n << 255n) - 19n;
const L = (1n << 252n) + 27742317777372353535851937790883648493n; // the order of the base point
const power = (b, e) => {
  let out = 1n;
  for (b %= P; e > 0n; e >>= 1n, b = (b * b) % P) if (e & 1n) out = (out * b) % P;
  return out;
};
const D = (((P - 121665n) % P) * power(121666n, P - 2n)) % P; // -121665/121666
const ROOT_OF_MINUS_ONE = power(2n, (P - 1n) / 4n);

// The encoding of each of the 8 points of small order (SGN-SIG-3, condition 2), as in the Go backend.
const SMALL_ORDER = new Set([
  '0100000000000000000000000000000000000000000000000000000000000000',
  'ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f',
  '0000000000000000000000000000000000000000000000000000000000000000',
  '0000000000000000000000000000000000000000000000000000000000000080',
  '26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc05',
  '26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc85',
  'c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac037a',
  'c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac03fa',
]);

const hex = (bytes) => Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
const littleEndian = (bytes) => {
  let out = 0n;
  for (let i = bytes.length - 1; i >= 0; i--) out = (out << 8n) | BigInt(bytes[i]);
  return out;
};

// The square root of `a` modulo P (RFC 8032, section 5.1.3), or null if no square root exists.
function squareRoot(a) {
  let x = power(a, (P + 3n) / 8n);
  if ((x * x) % P !== a) x = (x * ROOT_OF_MINUS_ONE) % P;
  return (x * x) % P === a ? x : null;
}

// True if 32 bytes are a valid public key (SGN-SIG-3): the bytes are not the encoding of a point of small
// order, and they decode to a point by RFC 8032, section 5.1.3. The steps are those of ValidPublicKey.
export function validPublicKey(key) {
  if (!(key instanceof Uint8Array) || key.length !== 32 || SMALL_ORDER.has(hex(key))) return false;
  const sign = key[31] >> 7;
  const y = littleEndian(key) & ((1n << 255n) - 1n);
  if (y >= P) return false;
  const y2 = (y * y) % P;
  const u = (y2 - 1n + P) % P;
  const v = (D * y2 + 1n) % P;
  if (v === 0n) return false;
  const x = squareRoot((u * power(v, P - 2n)) % P);
  if (x === null) return false; // no point of the curve has this y
  return !(x === 0n && sign === 1);
}

const results = new Map(); // the identity of a check, then its result

// The identity of one check: the SHA-256 digest of the lengths and the bytes of its three parts.
function identity(key, message, signature) {
  const all = new Uint8Array(12 + key.length + message.length + signature.length);
  const view = new DataView(all.buffer);
  let at = 0;
  for (const part of [key, message, signature]) {
    view.setUint32(at, part.length);
    all.set(part, at + 4);
    at += 4 + part.length;
  }
  return hex(sha256(all));
}

// A signature check that has no result yet.
export class Unchecked extends Pending {
  constructor(key, message, signature, id) {
    super('a signature check has no result yet');
    this.check = { key, message, signature, id };
  }

  // Do the check with the Web Crypto API, and keep its result for `verify`. A result depends only on the
  // three parts, so a kept result stays true. The map keeps at most 1024 results.
  async resolve() {
    const { key, message, signature, id } = this.check;
    const imported = await crypto.subtle.importKey('raw', key, { name: 'Ed25519' }, false, ['verify']);
    const passes = await crypto.subtle.verify({ name: 'Ed25519' }, imported, signature, message);
    if (results.size >= 1024) results.clear();
    results.set(id, passes);
  }
}

// The check of SGN-SIG-2 for the bytes of a public key, the signed bytes and the bytes of a signature. It
// gives a kept result, or it throws `Unchecked`.
export function verify(key, message, signature) {
  if (!validPublicKey(key) || !(signature instanceof Uint8Array) || signature.length !== 64) return false;
  if (littleEndian(signature.subarray(32)) >= L) return false; // S is less than L
  const id = identity(key, message, signature);
  if (results.has(id)) return results.get(id);
  throw new Unchecked(key, message, signature, id);
}
