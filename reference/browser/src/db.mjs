// The SQLite connection of a store: one small interface over the SQLite WebAssembly build (the reader) and over
// node:sqlite (the unit tests in Node.js). Each row is an array of its column values. A BLOB is a Uint8Array.

class Connection {
  constructor(handle) {
    this.handle = handle;
    this.depth = false;
  }

  exec(sql) {
    this.raw(sql);
    const word = sql.trim().split(/\s+/, 1)[0].toUpperCase();
    if (word === 'BEGIN') this.depth = true;
    else if (word === 'COMMIT' || word === 'ROLLBACK') this.depth = false;
  }

  inTransaction() {
    return this.depth;
  }
}

// A connection of the official SQLite WebAssembly build (the oo1 API).
export class WasmConnection extends Connection {
  raw(sql) {
    this.handle.exec(sql);
  }

  run(sql, params = []) {
    this.handle.exec({ sql, bind: params });
  }

  all(sql, params = []) {
    return this.handle.exec({ sql, bind: params, rowMode: 'array', returnValue: 'resultRows' });
  }

  get(sql, params = []) {
    return this.all(sql, params)[0] ?? null;
  }

  close() {
    this.handle.close();
  }
}

// node:sqlite binds the empty array of `TextEncoder` as NULL, because that array has no memory. An array from the
// constructor stays an empty BLOB, as with the WebAssembly build.
const bound = (params) => params.map((p) => (p instanceof Uint8Array && p.length === 0 ? new Uint8Array(0) : p));

// A connection of node:sqlite, for the unit tests in Node.js only.
export class NodeConnection extends Connection {
  constructor(handle) {
    super(handle);
    this.statements = new Map();
  }

  prepared(sql) {
    let s = this.statements.get(sql);
    if (!s) {
      s = this.handle.prepare(sql);
      s.setReturnArrays(true);
      this.statements.set(sql, s);
    }
    return s;
  }

  raw(sql) {
    this.handle.exec(sql);
  }

  run(sql, params = []) {
    this.prepared(sql).run(...bound(params));
  }

  all(sql, params = []) {
    return this.prepared(sql).all(...bound(params));
  }

  get(sql, params = []) {
    return this.prepared(sql).get(...bound(params)) ?? null;
  }

  close() {
    this.handle.close();
  }
}
