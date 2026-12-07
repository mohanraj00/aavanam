// Import of a bundle and of a raw bundle (document 11). The reader takes each bundle from a source
// that the application does not control, so each check of the device store applies before a write.

import { canonical, decode, detached, digest, FormError, isDigest, isObject, parse, revision } from './jsontext.mjs';
import * as d from './descriptors.mjs';
import { SIGNED_PROFILE } from './kinds.mjs';
import {
  base64Size, concat, encodeUtf8, envelope, fail, firstStatus, isCount, isFilter, isRefs, isTextMedia, ok, refused, unb64,
} from './common.mjs';
import { isResult, operations, stepContent, stepPayloads, stepVectors, Store } from './store.mjs';
import * as reads from './reads.mjs';

const { has, keysAre } = d;

export const BUNDLE_FORMAT = 'aavanam-bundle/v1';
export const RAW_FORMAT = 'aavanam-bundle-raw/v1'; // BUN-RAW-1
const RAW_SIZE = 2 ** 63; // the limit of the size of an entry of a raw bundle (BUN-RAW-6)

export const keysWithin = (o, required, optional) => required.every((k) => has(o, k))
  && Object.keys(o).every((k) => required.includes(k) || optional.includes(k));
export const unique = (list) => new Set(list).size === list.length;

// The parts of the signed bundle profile (signed.mjs). A store that does not declare the profile does not use
// them. Without signed.mjs, a store refuses to declare the profile (store.mjs).
export const signedHooks = {
  isStatement: () => false,
  signedContent: null, // (statement, checked, data) => void, or a Failure
  requirement: null, // (statement) => [statement digest, roots, required roots] or null (SGN-SET-5)
};
const isStatement = (value) => signedHooks.isStatement(value);

// The fields that a bundle and the manifest of a raw bundle share (BUN-MAN-1, BUN-RAW-1). `payloads` is not
// checked. With `signed`, a `statement` is permitted (SGN-STM-1).
function isManifest(bundle, name, signed) {
  const more = signed ? ['withheld', 'filter', 'base', 'statement'] : ['withheld', 'filter', 'base'];
  return isObject(bundle) && keysWithin(bundle, ['format', 'roots', 'descriptors', 'payloads'], more)
    && (!has(bundle, 'statement') || isStatement(bundle.statement))
    && bundle.format === name && (!has(bundle, 'filter') || isFilter(bundle.filter))
    && (!has(bundle, 'base') || isRefs(bundle.base))
    && isRefs(bundle.roots) && Array.isArray(bundle.descriptors) && bundle.descriptors.every((t) => typeof t === 'string')
    && (!has(bundle, 'withheld') || (isRefs(bundle.withheld) && unique(bundle.withheld)));
}

// Check a raw bundle in the order of BUN-RAW-4. Return its manifest and the bytes of each entry.
export function rawParts(bytes, signed) {
  const end = bytes.indexOf(0x0a);
  if (end < 0) throw fail('malformed_json'); // step 1: no line feed byte
  let manifest;
  try {
    manifest = parse(decode(bytes.subarray(0, end)));
  } catch (e) {
    if (e instanceof FormError) throw fail(e.codes[0]); // one reason (BUN-RAW-4)
    throw e;
  }
  const entries = isObject(manifest) ? manifest.payloads : undefined;
  const digests = Array.isArray(entries) ? entries.map((e) => (isObject(e) ? e.digest : undefined)) : [];
  const payloads = new Set(digests); // a Set, so that the check of the withheld list is linear
  if (!(isManifest(manifest, RAW_FORMAT, signed) && Array.isArray(entries)
    && entries.every((e) => keysAre(e, ['digest', 'size']) && isDigest(e.digest) && isCount(e.size) && e.size < RAW_SIZE)
    && unique(digests) && !(manifest.withheld ?? []).some((w) => payloads.has(w)))) throw fail('field_type'); // step 2
  const data = new Map();
  const shared = typeof SharedArrayBuffer !== 'undefined' && bytes.buffer instanceof SharedArrayBuffer;
  let at = end + 1;
  for (const e of entries) { // step 3
    if (bytes.length - at < e.size) throw fail('field_type');
    const view = bytes.subarray(at, at + e.size);
    const piece = shared ? new Uint8Array(view) : view; // A different thread can change shared bytes.
    at += e.size;
    if (digest(piece) !== e.digest) throw fail('digest_mismatch');
    data.set(e.digest, piece);
  }
  if (at !== bytes.length) throw fail('field_type'); // step 4
  return [manifest, data];
}

// The revision of each text: of its normal form, or of its JSON value if a check fails (BUN-IMP-2).
function revisions(texts) {
  const out = new Set();
  for (const text of texts) {
    let value;
    try {
      value = parse(text);
    } catch (e) {
      if (e instanceof FormError) continue;
      throw e;
    }
    try {
      out.add(revision(d.check(value)));
    } catch (e) {
      if (!(e instanceof d.Refusal)) throw e;
      out.add(revision(value));
    }
  }
  return out;
}

class DeferredFailure extends Error {
  constructor(found) {
    super('deferred');
    this.found = found;
  }
}

// The descriptors with deferred checks that need `key` (BUN-IMP-10).
Store.prototype.deferredRefs = function deferredRefs(key) {
  return new Set(this.db.all('SELECT ref FROM deferred WHERE digest = ?', [key]).map((r) => r[0]));
};

// Check stored descriptors before new bytes arrive, with the original batch (BUN-IMP-10).
Store.prototype.deferredFailures = function deferredFailures(objects, blobs) {
  const fresh = new Map([...blobs].filter(([k]) => !this.db.get('SELECT 1 FROM blobs WHERE digest = ?', [k])));
  const lookup = (r) => objects.get(r) ?? this.descriptor(r);
  const dataOf = (k) => (fresh.has(k) ? fresh.get(k) : this.rawBlob(k));
  const hashes = new Map();
  const found = new Map();
  let carriers = null; // the digest of a payload, then the objects that carry it, in the order of `objects`
  const carriersOf = (key) => {
    if (carriers === null) {
      carriers = new Map();
      for (const [carrier, c] of objects) {
        for (const k of new Set(d.payloads(c).map((p) => p.digest))) {
          if (!carriers.has(k)) carriers.set(k, []);
          carriers.get(k).push(carrier);
        }
      }
    }
    return carriers.get(key) ?? [];
  };
  for (const key of fresh.keys()) {
    for (const ref of d.sortedCp(this.deferredRefs(key))) {
      const desc = lookup(ref);
      const needed = new Set(d.payloads(desc).map((p) => p.digest));
      if (desc.kind === 'excerpt') needed.add(lookup(desc.parent).payload.digest);
      const absent = new Set([...needed].filter((k) => dataOf(k) === null));
      try {
        stepPayloads(desc, lookup, dataOf, false, absent, hashes);
        stepContent(desc, lookup, dataOf, false, absent);
      } catch (e) {
        if (!(e instanceof d.Refusal)) throw e;
        for (const carrier of carriersOf(key)) {
          if (!found.has(carrier)) found.set(carrier, []);
          for (const code of e.codes) found.get(carrier).push(code);
        }
      }
    }
  }
  return found;
};

// Write the objects and bytes in one transaction: all or none (STS-MAL-2). `imported` has the roots of the
// import (BUN-RMV-4). `requirement` has the statement digest, the roots and the required roots (SGN-SET-5).
Store.prototype.write = function write(objects, blobs, withheld, imported, requirement) {
  this.transaction(() => {
    const deferred = new Set();
    if (withheld.size) { // BUN-IMP-11: bytes can arrive after the first absence check
      const lookup = (r) => objects.get(r) ?? this.descriptor(r);
      const dataOf = (k) => (blobs.has(k) ? blobs.get(k) : this.rawBlob(k));
      const hashes = new Map();
      const found = new Map();
      for (const [ref, desc] of objects) {
        try {
          stepPayloads(desc, lookup, dataOf, true, withheld, hashes);
          stepContent(desc, lookup, dataOf, true, withheld);
          stepVectors(desc, lookup, dataOf);
        } catch (e) {
          if (!(e instanceof d.Refusal)) throw e;
          found.set(ref, e.codes);
        }
        const own = new Set(d.payloads(desc).map((p) => p.digest));
        for (const k of own) if (dataOf(k) === null) deferred.add(JSON.stringify([k, ref]));
        if (desc.kind === 'excerpt') {
          const needed = new Set([...own, lookup(desc.parent).payload.digest]);
          const absent = [...needed].filter((k) => dataOf(k) === null);
          if (absent.some((k) => withheld.has(k))) for (const k of absent) deferred.add(JSON.stringify([k, ref]));
        }
      }
      if (found.size) throw new DeferredFailure(found);
    }
    const found = this.deferredFailures(objects, blobs); // before the write (BUN-IMP-10)
    if (found.size) throw new DeferredFailure(found);
    const texts = new Set();
    for (const [ref, desc] of objects) {
      this.db.run('INSERT OR IGNORE INTO objects VALUES (?, ?, ?)', [ref, desc.kind, canonical(desc)]);
      for (const t of new Set(d.references(desc).map(([, r]) => r))) this.db.run('INSERT OR IGNORE INTO edges VALUES (?, ?)', [ref, t]);
      for (const p of d.payloads(desc)) if (isTextMedia(p.media_type)) texts.add(p.digest);
    }
    for (const [k, b] of blobs) this.db.run('INSERT OR IGNORE INTO blobs VALUES (?, ?)', [k, b]);
    for (const k of blobs.keys()) this.db.run('DELETE FROM deferred WHERE digest = ?', [k]);
    for (const pair of deferred) this.db.run('INSERT OR IGNORE INTO deferred VALUES (?, ?)', JSON.parse(pair));
    for (const k of texts) if (blobs.has(k)) reads.indexText(this, k, blobs.get(k)); // the candidate filter of search_text
    if (imported !== null) this.db.run('INSERT INTO imports (roots) VALUES (?)', [JSON.stringify(imported)]);
    if (requirement !== null) { // SGN-SET-5: one row for each value of the entry, not one for each pair
      const [statement, roots, required] = requirement;
      for (const r of roots) this.db.run('INSERT OR IGNORE INTO requirement_roots VALUES (?, ?)', [statement, r]);
      for (const q of required) this.db.run('INSERT OR IGNORE INTO required_roots VALUES (?, ?)', [statement, q]);
    }
  });
};

// Write the batch if each descriptor passed, or return the refusal (STS-ENV-5, STS-MAL-2).
Store.prototype.commitBatch = function commitBatch(checked, data, bytesOf, whole, withheld, imported, requirement) {
  const bad = [...checked.filter(isResult), ...whole];
  if (bad.length) {
    const [status, reasons] = firstStatus(bad);
    return { __proto__: null, status, reasons, items: checked.map((c) => (isResult(c) ? c : refused(['batch_aborted']))) };
  }
  const objects = new Map(checked.map((c) => [revision(c), c]));
  const blobs = new Map();
  for (const c of checked) for (const p of d.payloads(c)) if (data.has(p.digest)) blobs.set(p.digest, bytesOf(p.digest));
  try {
    this.write(objects, blobs, withheld, imported, requirement);
  } catch (e) {
    if (!(e instanceof DeferredFailure)) throw e; // STS-ENV-4: the store did not change
    const again = checked.map((c) => (e.found.has(revision(c)) ? refused(e.found.get(revision(c))) : c));
    return this.commitBatch(again, data, bytesOf, whole, withheld, imported, requirement);
  }
  return { __proto__: null, status: 'ok', reasons: [], items: checked.map((c) => ok({ ref: revision(c) })) };
};

operations.import = function importBundle(request) {
  const signed = this.profiles.includes(SIGNED_PROFILE); // SGN-PRF-1: only then a bundle can have a statement
  let bundle;
  let data;
  if (request instanceof Uint8Array) {
    [bundle, data] = rawParts(request, signed); // BUN-RAW-4; then the import of its bundle (BUN-RAW-5)
    bundle = detached(bundle);
  } else {
    bundle = request.bundle;
    if (!(Object.keys(request).length === 1 && has(request, 'bundle') && isManifest(bundle, BUNDLE_FORMAT, signed)
      && isObject(bundle.payloads) && Object.entries(bundle.payloads).every(([key, value]) => isDigest(key) && base64Size(value) >= 0)
      && !(bundle.withheld ?? []).some((w) => has(bundle.payloads, w)))) throw fail('field_type'); // BUN-IMP-1, BUN-MAN-1
    data = new Map(Object.entries(bundle.payloads));
  }
  if (signed) this.statementChecks(bundle); // SGN-IMP-2: before the store reads a descriptor (SGN-IMP-3)
  const withheld = new Set(bundle.withheld ?? []); // BUN-IMP-9
  const sourceOf = (key) => data.get(key) ?? this.rawBlob(key);
  const bytesOf = (key) => {
    const value = sourceOf(key);
    if (typeof value !== 'string') return value;
    const bytes = unb64(value);
    data.set(key, bytes);
    return bytes;
  };
  const checked = this.checkBatch(bundle.descriptors, sourceOf, bytesOf, true, withheld);
  const present = revisions(bundle.descriptors); // a root with a failed check is present (BUN-IMP-2)
  let absent;
  if (has(bundle, 'base')) { // BUN-DLT-4: the store has each base root, and each root that the bundle does not have
    absent = bundle.roots.filter((r) => !present.has(r) && this.descriptor(r) === null).map((r) => refused(['bundle_incomplete'], [r]));
    for (const r of bundle.base) if (this.descriptor(r) === null) absent.push(refused(['bundle_incomplete'], [r]));
  } else {
    absent = bundle.roots.filter((r) => !present.has(r)).map((r) => refused(['bundle_incomplete'], [r]));
  }
  if (has(bundle, 'statement') && !absent.length && !checked.some(isResult)) {
    signedHooks.signedContent(bundle.statement, checked, data); // SGN-IMP-4: after the checks of BUN-IMP-2
  }
  const statement = bundle.statement;
  const requirement = statement !== undefined ? signedHooks.requirement(statement) : null;
  const out = this.commitBatch(checked, data, bytesOf, absent, withheld, bundle.roots, requirement);
  if (out.status !== 'ok') return envelope('import', out.status, out.reasons, []); // BUN-IMP-4
  return envelope('import', 'ok', [], out.items);
};

// A raw form of a bundle (BUN-RAW-3): the manifest line, then the entries in ascending digest order.
export function rawForm(bundle) {
  const keys = d.sortedCp(Object.keys(bundle.payloads));
  const data = keys.map((k) => unb64(bundle.payloads[k]));
  const manifest = Object.create(null);
  for (const k of Object.keys(bundle)) manifest[k] = bundle[k];
  manifest.format = RAW_FORMAT;
  manifest.payloads = keys.map((k, i) => ({ digest: k, size: data[i].length }));
  return concat([encodeUtf8(canonical(manifest) + '\n'), ...data]);
}
