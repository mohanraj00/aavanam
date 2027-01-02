// The commands of the line protocol of a conformance driver (conformance/README.md), for the browser reader.
// With the user store profile, the handler has one user store with the name `user` and no other store (USR-PRF-1).
// The reader is a device store with no local output store, so a call on the store `output` gives
// `unsupported_operation`. The page of the headless browser and the Node.js driver use this module.

import { Store, UserStore } from '../src/index.mjs';
import { USER_PROFILE } from '../src/kinds.mjs';
import { envelope, reason } from '../src/common.mjs';
import { parse } from '../src/jsontext.mjs';
import { rawForm } from '../src/imports.mjs';
import { toB64 } from '../src/common.mjs';

function fromB64(text) {
  const s = atob(text);
  const out = new Uint8Array(s.length);
  for (let i = 0; i < s.length; i++) out[i] = s.charCodeAt(i);
  return out;
}

export class Handler {
  // `open()` gives a new empty SQLite connection. `drop(connection)` removes its storage.
  // `open()` and `drop()` can return a promise. Call `renew()` one time before the first command.
  // `sealed` gives the user store the sealed form, so the same vectors run on it (USR-SEA-1).
  constructor(open, drop = (c) => c.close(), sealed = false) {
    this.open = open;
    this.drop = drop;
    this.sealed = sealed;
    this.profiles = [];
    this.store = null;
  }

  // If the store refuses the profiles, renew removes the new connection and keeps no store.
  async renew() {
    const old = this.store;
    this.store = null;
    if (old) await this.drop(old.db);
    const db = await this.open();
    try {
      if (this.profiles.includes(USER_PROFILE)) {
        if (this.profiles.length > 1) throw new Error('a user store declares no other profile (USR-PRF-1)');
        this.store = await UserStore.open(db, this.sealed ? { key: new Uint8Array(32).fill(107) } : {});
      } else this.store = new Store(db, { profiles: this.profiles });
    } catch (e) {
      await this.drop(db);
      throw e;
    }
  }

  // One command line in, one reply object out. A request keeps the JSON values of the line: the reader parses
  // the line with its own parser, so a duplicate key or a number outside I-JSON reaches the store as it is.
  async handle(line) {
    const message = parse(line, { lenient: true });
    switch (message.cmd) {
      case 'reset':
        this.profiles = [];
        await this.renew();
        return { ok: true };
      case 'declare':
        this.profiles = [...message.profiles];
        await this.renew();
        return { ok: true };
      case 'call': {
        if ((message.store === 'user') !== (this.store instanceof UserStore)) throw new Error(`no store ${message.store} with this profile`);
        if (!['device', 'user'].includes(message.store)) {
          return { result: envelope(message.op, 'unsupported', [reason('unsupported_operation')], []) };
        }
        const request = Object.hasOwn(message, 'raw') ? fromB64(message.raw) : message.request;
        return { result: await this.store.callChecked(message.op, request) };
      }
      case 'raw_bundle':
        return { raw: toB64(rawForm(message.bundle)) };
      case 'fingerprint':
        return { fingerprint: ['device', 'user'].includes(message.store) ? this.store.fingerprint() : '' };
      case 'accept':
      case 'gate':
        return { ok: true };
      case 'restore':
        return { restored: false };
      case 'damage': { // a planted fault for CTX-CHK-1 (conformance/README.md)
        const [from, to] = ['"descriptor_profile":"aavanam/base/v1"', '"descriptor_profile":"aavanam/base/v2"'];
        const row = message.store === 'device' && this.store.db.get('SELECT descriptor FROM objects WHERE ref = ?', [message.ref]);
        if (!row || !row[0].includes(from)) throw new Error(`the store has no descriptor of ${message.ref} to damage`);
        this.store.db.run('UPDATE objects SET descriptor = ? WHERE ref = ?', [row[0].replace(from, to), message.ref]);
        this.store.cache.clear();
        return { ok: true };
      }
      case 'clock':
        this.store.later += message.advance;
        return { ok: true };
      default:
        throw new Error(`unknown command ${message.cmd}`);
    }
  }
}
