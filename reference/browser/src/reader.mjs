// The page side of the reader: one dedicated Worker, and a promise for each call. The application gives the
// URL of `sqlite3.mjs` of the SQLite WebAssembly build and the bytes of each bundle.
//
//   const reader = await Reader.start({ sqlite: '/sqlite/jswasm/sqlite3.mjs' });
//   await reader.open('person-a');
//   const result = await reader.call('person-a', 'import', rawBundleBytes);

export class Reader {
  constructor(worker) {
    this.worker = worker;
    this.next = 1;
    this.waiting = new Map();
    worker.onmessage = (event) => {
      const { id, result, error, name } = event.data;
      const w = this.waiting.get(id);
      this.waiting.delete(id);
      if (error !== undefined) w.reject(Object.assign(new Error(error), name && { name }));
      else w.resolve(result);
    };
  }

  // Start the Worker and load the SQLite WebAssembly build. `sqlite` is the URL of `sqlite3.mjs`.
  static async start({ sqlite, worker = new URL('./worker.mjs', import.meta.url) }) {
    const reader = new Reader(new Worker(worker, { type: 'module' }));
    await reader.send('load', new URL(sqlite, globalThis.location?.href).href);
    return reader;
  }

  send(method, ...args) {
    const id = this.next++;
    return new Promise((resolve, reject) => {
      this.waiting.set(id, { resolve, reject });
      this.worker.postMessage({ id, method, args });
    });
  }

  // Open a named store. `profiles` are the profiles that it declares (LYR-PRF-1, SGN-PRF-1).
  // `key` is for a user store: a Uint8Array of 32 bytes that no other store has (USR-SEA-3). It selects the sealed form
  // at the first open, and each later open needs it. If the key does not agree with the store, the promise rejects with
  // an error that has the `name` "KeyRefused", and the store does not change (USR-SEA-5). An option `key` that is not a
  // key, for example `undefined`, gives the same error.
  open(name, options = {}) {
    return this.send('open', name, options);
  }

  // Protect an open sealed store with a different key. Read the limits in the README first (USR-SEA-3).
  changeKey(name, key) {
    return this.send('change_key', name, key);
  }

  // One operation. `request` is a JSON value, a JSON text, or the bytes of a raw bundle for `import`.
  call(name, operation, request) {
    return this.send('call', name, operation, request);
  }

  close(name) {
    return this.send('close', name);
  }

  // Remove a named store and each of its files. An open store closes first.
  remove(name) {
    return this.send('remove', name);
  }

  list() {
    return this.send('list');
  }

  terminate() {
    this.worker.terminate();
  }
}
