// The dedicated Worker of the reader. It keeps the open stores and runs one call at a time.
// Each message is {id, method, args}; each reply is {id, result} or {id, error}.

import * as opfs from './opfs.mjs';
import { Store, UserStore } from './index.mjs';
import { FormError, parse } from './jsontext.mjs';
import { Unparsed } from './common.mjs';
import { USER_PROFILE } from './kinds.mjs';
import { checkKey } from './user.mjs';

const stores = new Map(); // name -> Store or UserStore

function store(name) {
  const s = stores.get(name);
  if (!s) throw new Error(`the store ${name} is not open`);
  return s;
}

// A request is a JSON text, a JSON value or the bytes of a raw bundle. The reader parses each value again with
// its own parser, so each object has no prototype and each check of STS-MAL-3 applies. If the request is not
// a JSON value, the result is `Unparsed`, and the store gives a failed envelope (STS-MAL-1).
function request(value) {
  if (value instanceof Uint8Array) return value;
  if (value instanceof ArrayBuffer) return new Uint8Array(value);
  let text = value;
  if (typeof value !== 'string') {
    try {
      text = JSON.stringify(value);
    } catch {
      return new Unparsed(['field_type']); // for example a cycle or a BigInt
    }
    if (typeof text !== 'string') return new Unparsed(['field_type']); // for example undefined
  }
  try {
    return parse(text, { lenient: true });
  } catch (e) {
    if (e instanceof FormError) return new Unparsed(e.codes);
    throw e;
  }
}

const methods = {
  async load(url) {
    await opfs.load(url);
    return true;
  },
  async open(name, options = {}) {
    if (stores.has(name)) throw new Error(`the store ${name} is open`);
    const profiles = options.profiles ?? [];
    const user = profiles.includes(USER_PROFILE);
    if (user && profiles.length > 1) throw new Error('a user store declares no other profile (USR-PRF-1)');
    checkKey(options.key); // for each role: a key never gives a store that is not sealed
    const db = await opfs.open(name, user ? opfs.USER_FILE : opfs.DEVICE_FILE);
    try {
      stores.set(name, user ? new UserStore(db) : new Store(db, { profiles }));
    } catch (e) {
      await opfs.close(name, db);
      throw e;
    }
    return true;
  },
  async call(name, operation, value) {
    return store(name).callChecked(operation, request(value));
  },
  async close(name) {
    const s = store(name);
    stores.delete(name);
    await opfs.close(name, s.db);
    return true;
  },
  async remove(name) {
    opfs.checkName(name);
    const s = stores.get(name);
    if (s) {
      stores.delete(name);
      s.db.close();
    }
    await opfs.remove(name);
    return true;
  },
  async list() {
    return opfs.list();
  },
};

let queue = Promise.resolve();
self.onmessage = (event) => {
  const { id, method, args } = event.data;
  queue = queue.then(async () => {
    try {
      if (!Object.hasOwn(methods, method)) throw new Error(`unknown method ${method}`);
      self.postMessage({ id, result: await methods[method](...args) });
    } catch (e) {
      self.postMessage({ id, error: String(e && e.message ? e.message : e) });
    }
  });
};
