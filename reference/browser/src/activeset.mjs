// The active set of a device store (BUN-SET-1 to BUN-SET-7), with the requirement check of SGN-SET-3.

import * as d from './descriptors.mjs';
import { INDEX_PROFILE, SIGNED_PROFILE } from './kinds.mjs';
import { envelope, Failure, isRefs, isText, ok, reason, refused, strict, summary } from './common.mjs';
import { operations, Store } from './store.mjs';

// The set ID and the roots of the active set, or [null, []] if the store has none (BUN-SET-5).
Store.prototype.active = function active() {
  const row = this.db.get('SELECT set_id, roots FROM active_set WHERE id = 1');
  return row ? [row[0], JSON.parse(row[1])] : [null, []];
};

// The outcome of the checks of one root, or null if it passes (BUN-SET-3).
Store.prototype.setOutcome = function setOutcome(root) {
  const kind = this.kind(root);
  if (kind === null) return refused(['unknown_ref'], [root]);
  if (kind !== 'knowledge-unit' && kind !== 'snapshot' && !(kind === 'retrieval-index' && this.profiles.includes(INDEX_PROFILE))) {
    return refused(['unsupported_target_kind'], [root]);
  }
  for (const member of d.sortedCp(this.closure([root]))) { // KND-DEP-3
    if (d.payloads(this.descriptor(member)).some((p) => this.blob(p.digest, member) === null)) {
      return refused(['payload_missing'], [root]); // BUN-IMP-12
    }
  }
  return null;
};

// SGN-SET-3: refuse the set if a root has a required root that is not in the set.
Store.prototype.requirementCheck = function requirementCheck(roots) {
  if (!this.profiles.includes(SIGNED_PROFILE)) return;
  const marks = roots.map(() => '?').join(',');
  const pairs = this.db.all(`SELECT DISTINCT r.root, q.required FROM requirement_roots r JOIN required_roots q
    ON q.statement = r.statement WHERE r.root IN (${marks})`, roots); // SGN-SET-5
  const given = new Set(roots);
  const missing = new Map();
  for (const [root, required] of pairs) {
    if (given.has(required)) continue;
    if (!missing.has(root)) missing.set(root, []);
    missing.get(root).push(required);
  }
  if (missing.size) {
    throw new Failure('incompatible', roots.filter((r) => missing.has(r))
      .map((r) => reason('requirement_missing', [r, ...d.sortedCp(missing.get(r))])));
  }
};

operations.activate_set = function activateSet(request) {
  strict(request, { set_id: [true, (v) => isText(v) && v !== ''], roots: [true, (v) => isRefs(v)] }, ['roots'], ['roots']); // BUN-SET-2
  const roots = request.roots;
  const outcomes = roots.map((r) => this.setOutcome(r)).filter(Boolean);
  if (outcomes.length) { // BUN-SET-3: rule 6 of STS-ENV-3, with no items
    const [status, reasons] = summary(outcomes, 'activate_set');
    throw new Failure(status, reasons);
  }
  const value = [request.set_id, JSON.stringify(roots)];
  const row = this.db.get('SELECT set_id, roots FROM active_set WHERE id = 1');
  if (!row || row[0] !== value[0] || row[1] !== value[1]) {
    this.transaction(() => {
      this.requirementCheck(roots); // SGN-SET-3: in the transaction of BUN-SET-4
      this.db.run('INSERT OR REPLACE INTO active_set (id, set_id, roots) VALUES (1, ?, ?)', value);
    });
  } else this.requirementCheck(roots);
  return envelope('activate_set', 'ok', [], roots.map((r) => ok({ ref: r })));
};

operations.active_set = function activeSet(request) {
  strict(request, {}); // BUN-SET-5
  const [setId, roots] = this.active();
  return envelope('active_set', 'ok', [], roots.map((r) => ok({ ref: r })), null, { set_id: setId });
};

