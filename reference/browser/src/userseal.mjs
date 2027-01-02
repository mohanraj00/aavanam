// The sealed form of a user store (USR-SEA-1 to USR-SEA-9), with the AES-256-GCM of Web Crypto.
// docs/design/user-store-encryption.md has the exact bytes.

import { canonical } from './jsontext.mjs';

const KEY_SIZE = 32; // the key of the application and the data key
const NONCE_SIZE = 12;
export const MOST_SEALS = 2 ** 32; // the seals that one data key can make (USR-SEA-4)

// The typed error of USR-SEA-5: a sealed store got no key or a wrong key, a plain store got a key, or the key does not
// have 32 bytes. Its text has no byte of a key.
export class KeyRefused extends Error {
  constructor(message) {
    super(message);
    this.name = 'KeyRefused';
  }
}

// A copy of a key of the application. It is a Uint8Array of 32 bytes.
export function copyKey(key) {
  if (!(key instanceof Uint8Array) || key.length !== KEY_SIZE) throw new KeyRefused(`a key is a Uint8Array of ${KEY_SIZE} bytes`);
  return new Uint8Array(key);
}

// The key in the options of an open, or null. If the option is there, it must be a key. Thus a key that the application
// failed to make, for example `undefined`, never gives a plain store.
export function keyOf(options) {
  return Object.hasOwn(options, 'key') ? copyKey(options.key) : null;
}

const encoder = new TextEncoder();
const utf8 = (s) => encoder.encode(s);
const decoder = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true });
export const random = (size) => crypto.getRandomValues(new Uint8Array(size));

export function joined(parts) {
  const out = new Uint8Array(parts.reduce((n, p) => n + p.length, 0));
  let at = 0;
  for (const p of parts) {
    out.set(p, at);
    at += p.length;
  }
  return out;
}

export function u32(n) {
  const out = new Uint8Array(4);
  new DataView(out.buffer).setUint32(0, n);
  return out;
}

// The length before each part makes two different lists different.
const fields = (...parts) => joined(parts.flatMap((p) => [u32(p.length), p]));

// The entries of a set in the order of their canonical bytes. The order of JavaScript strings is a different order.
export function inOrder(list) {
  return list.map((value) => ({ value, key: utf8(canonical(value)) })).sort((a, b) => {
    const n = Math.min(a.key.length, b.key.length);
    for (let i = 0; i < n; i++) if (a.key[i] !== b.key[i]) return a.key[i] - b.key[i];
    return a.key.length - b.key.length;
  }).map((e) => e.value);
}

export const wrapAad = (storeId, generation) =>
  fields(utf8('aavanam-user-wrap/v1'), utf8(storeId), utf8(String(generation.number)), utf8(generation.id));

// The place of one content: the part, the key of its row, the number of the row (null if it has none) and its links.
// `affects` and `sources` are sets. `writes` and `erases` keep the order of the receipt.
export function sealAad(storeId, { part, name, number, links }) {
  const ordered = Object.fromEntries(Object.entries(links).map(([k, v]) => [k, k === 'affects' || k === 'sources' ? inOrder(v) : v]));
  return fields(utf8('aavanam-user-seal/v1'), utf8(storeId), utf8(part), utf8(name),
    number === null ? new Uint8Array(0) : utf8(String(number)), utf8(canonical(ordered)));
}

// A CryptoKey that no script can export. It removes the raw bytes of `raw`.
async function imported(raw) {
  try {
    return await crypto.subtle.importKey('raw', raw, 'AES-GCM', false, ['encrypt', 'decrypt']);
  } finally {
    raw.fill(0);
  }
}

async function encrypt(key, nonce, plain, additionalData) {
  return joined([nonce, new Uint8Array(await crypto.subtle.encrypt({ name: 'AES-GCM', iv: nonce, additionalData }, key, plain))]);
}

async function decrypt(key, sealed, additionalData) {
  return new Uint8Array(await crypto.subtle.decrypt({ name: 'AES-GCM', iv: sealed.subarray(0, NONCE_SIZE), additionalData }, key, sealed.subarray(NONCE_SIZE)));
}

// The data key of one store, and the key of the application that protects it.
export class Seal {
  constructor(outer, data, storeId, generation) {
    Object.assign(this, { outer, data, storeId, generation });
  }

  // Make a new data key for the identity of a new store (USR-SEA-3). `key` is from copyKey, and this removes its bytes.
  static async create(key, storeId, generation) {
    return Seal.make(await imported(key), storeId, generation);
  }

  // The same for the identity of a restore, with the same key of the application.
  renew(storeId, generation) {
    return Seal.make(this.outer, storeId, generation);
  }

  static async make(outer, storeId, generation) {
    const raw = random(KEY_SIZE);
    const wrapped = await encrypt(outer, random(NONCE_SIZE), raw, wrapAad(storeId, generation));
    return { seal: new Seal(outer, await imported(raw), storeId, generation), wrapped };
  }

  // Open the data key. A wrong key and a damaged wrap give one error.
  static async open(key, wrapped, storeId, generation) {
    const outer = await imported(key);
    return new Seal(outer, await imported(await Seal.unwrap(outer, wrapped, storeId, generation)), storeId, generation);
  }

  static async unwrap(outer, wrapped, storeId, generation) {
    const raw = await decrypt(outer, wrapped, wrapAad(storeId, generation)).catch(() => null);
    if (raw === null || raw.length !== KEY_SIZE) throw new KeyRefused('the key does not open the data key of the store');
    return raw;
  }

  // Protect the same data key with a different key of the application. The result replaces this seal after the commit.
  async change(key, wrapped) {
    const outer = await imported(key);
    const raw = await Seal.unwrap(this.outer, wrapped, this.storeId, this.generation);
    try {
      const next = await encrypt(outer, random(NONCE_SIZE), raw, wrapAad(this.storeId, this.generation));
      return { seal: new Seal(outer, this.data, this.storeId, this.generation), wrapped: next };
    } finally {
      raw.fill(0);
    }
  }

  // The nonce, the encrypted type and body, and the tag. Only a test with fixed bytes gives `nonce`.
  async close(place, type, body, nonce = random(NONCE_SIZE)) {
    return encrypt(this.data, nonce, joined([fields(utf8(type)), body]), sealAad(this.storeId, place));
  }

  // The type and the body, or an error with no byte of them (USR-SEA-6).
  async read(place, sealed) {
    const plain = await decrypt(this.data, sealed, sealAad(this.storeId, place)).catch(() => null);
    if (plain === null || plain.length < 4) throw new Error('the check of a sealed content failed');
    const end = 4 + new DataView(plain.buffer).getUint32(0);
    if (end > plain.length) throw new Error('the check of a sealed content failed');
    return { type: decoder.decode(plain.subarray(4, end)), body: plain.subarray(end) };
  }
}
