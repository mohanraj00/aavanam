// gc_collect on a device store with no local output store (LIF-GC-1 to LIF-GC-7, BUN-RMV-2 to BUN-RMV-4).

import * as d from './descriptors.mjs';
import { envelope, Failure, isRefs, ok, reason, strict } from './common.mjs';
import { operations, Store } from './store.mjs';

// Each member of each open read context of the store (CTX-LIF-6).
Store.prototype.openMembers = function openMembers() {
  return new Set(this.db.all('SELECT ref FROM context_members WHERE context IN (SELECT id FROM contexts) '
    + 'AND context NOT IN (SELECT context FROM context_ends WHERE expires <= ?)', [this.now()]).map((r) => r[0]));
};

// The retained roots of BUN-RMV-4. The reader has no local output store, so rules 2, 5 and the output part of
// rule 3 give no root.
Store.prototype.retainedRoots = function retainedRoots(request) {
  const roots = new Set(request.roots ?? []); // rule 1
  if (!Object.hasOwn(request, 'roots')) { // rule 1: each imported root that the store has
    for (const [text] of this.db.all('SELECT roots FROM imports ORDER BY seq')) {
      for (const r of JSON.parse(text)) if (this.descriptor(r) !== null) roots.add(r);
    }
  }
  for (const r of this.openMembers()) roots.add(r); // rule 3
  for (const r of this.active()[1]) roots.add(r); // rule 4, BUN-SET-6
  return roots;
};

// Remove the bytes of each digest that no object of the store names (LIF-GC-5 action 2), with the rows of the
// candidate filter of search_text (DEV-RMV-3). The caller has the transaction. Give the removed digests.
Store.prototype.dropBlobs = function dropBlobs() {
  const named = new Set();
  for (const [ref] of this.db.all('SELECT ref FROM objects')) {
    for (const p of d.payloads(this.descriptor(ref))) named.add(p.digest);
  }
  const dropped = this.db.all('SELECT digest FROM blobs').map((r) => r[0]).filter((k) => !named.has(k)).sort();
  for (const k of dropped) {
    this.db.run('DELETE FROM blobs WHERE digest = ?', [k]);
    const row = this.db.get('SELECT rowid FROM text_docs WHERE digest = ?', [k]);
    if (row) {
      this.db.run('DELETE FROM text_index WHERE rowid = ?', [row[0]]);
      this.db.run('DELETE FROM text_docs WHERE digest = ?', [k]);
    }
    this.db.run('DELETE FROM word_index WHERE rowid = (SELECT rowid FROM word_docs WHERE digest = ?)', [k]);
    this.db.run('DELETE FROM word_docs WHERE digest = ?', [k]);
  }
  return dropped;
};

operations.gc_collect = function gcCollect(request) {
  strict(request, { roots: [false, (v) => isRefs(v, true)] }, ['roots']); // LIF-GC-1
  const absent = (request.roots ?? []).filter((r) => !this.db.get('SELECT 1 FROM objects WHERE ref = ?', [r]));
  if (absent.length) throw new Failure('not_found', absent.map((r) => reason('unknown_ref', [r]))); // LIF-GC-4, BUN-RMV-2
  const retained = this.closure([...this.retainedRoots(request)]);
  const gone = this.db.all('SELECT ref, kind FROM objects ORDER BY ref').filter(([r]) => !retained.has(r));
  let payloads;
  try {
    payloads = this.transaction(() => { // LIF-GC-5: one transaction
      for (const [r] of gone) {
        this.db.run('DELETE FROM objects WHERE ref = ?', [r]);
        this.db.run('DELETE FROM deferred WHERE ref = ?', [r]);
        this.db.run('DELETE FROM requirement_roots WHERE root = ?', [r]); // SGN-SET-2: the pairs of a removed root
      }
      this.db.run('DELETE FROM required_roots WHERE statement NOT IN (SELECT statement FROM requirement_roots)'); // SGN-SET-5
      for (const [source] of this.db.all('SELECT DISTINCT source FROM edges')) {
        if (!retained.has(source)) this.db.run('DELETE FROM edges WHERE source = ?', [source]);
      }
      const dropped = this.dropBlobs();
      const ended = this.db.all('SELECT context FROM context_ends WHERE expires <= ?', [this.now()]).map((r) => r[0]);
      this.endContexts(ended); // an ended context keeps no row
      return dropped;
    });
  } finally {
    for (const [r] of gone) this.cache.delete(r);
  }
  // LIF-GC-6. A device store has no candidate (BUN-RMV-2).
  return envelope('gc_collect', 'ok', [], gone.map(([r, k]) => ok({ ref: r, kind: k })), null, { payloads, candidates: [] });
};
