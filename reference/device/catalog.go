package device

import (
	"context"
	"encoding/hex"

	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// DEV-OUT-4, DEV-MIG-5: add each catalog table in the transaction that writes its first row.
const candidateTable = `CREATE TABLE IF NOT EXISTS main.candidates (
	id BLOB PRIMARY KEY, snapshot BLOB NOT NULL, collection BLOB NOT NULL,
	policy BLOB NOT NULL, expected_head BLOB) WITHOUT ROWID`

const publicationTable = `CREATE TABLE IF NOT EXISTS main.publications (
	seq INTEGER PRIMARY KEY, candidate BLOB NOT NULL UNIQUE, receipt BLOB NOT NULL, activation BLOB,
	collection BLOB NOT NULL, previous_head BLOB, head BLOB NOT NULL)`

func (v view) hasCatalogTable(name string) bool {
	defer v.diag.Dependency(v.diag.Now())
	has, err := v.s.hasCatalogTable(v.ctx, v.q, name)
	if err != nil {
		ops.Raise(err)
	}
	return has
}

func (s *Store) hasCatalogTable(ctx context.Context, q querier, name string) (bool, error) {
	if s.role != "output" {
		return false, nil
	}
	var has bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM main.sqlite_schema WHERE type = 'table' AND name = ?)`, name).Scan(&has)
	return has, err
}

func optionalKey(ref string) []byte {
	if ref == "" {
		return nil
	}
	return key(ref)
}

func optionalRef(b []byte) string {
	if b == nil {
		return ""
	}
	return refOf(b)
}

// The candidates with a condition and the required names have tables of their own, so a program of an earlier
// release cannot publish such a candidate without the comparison of the heads (MIG-STG-8).
const conditionalTable = `CREATE TABLE IF NOT EXISTS main.conditional_candidates (
	id BLOB PRIMARY KEY, snapshot BLOB NOT NULL, collection BLOB NOT NULL,
	policy BLOB NOT NULL, expected_head BLOB, condition BLOB NOT NULL) WITHOUT ROWID`

const requiredTable = `CREATE TABLE IF NOT EXISTS main.required_heads (
	collection BLOB NOT NULL, name BLOB NOT NULL, PRIMARY KEY (collection, name)) WITHOUT ROWID`

// ConditionalCandidate returns a candidate with a condition (ops.Conditions).
func (v view) ConditionalCandidate(id string) (ops.ConditionalCandidate, bool) {
	found := v.conditional(" WHERE id = ?", key(id))
	if len(found) == 0 {
		return ops.ConditionalCandidate{}, false
	}
	return found[0], true
}

// ConditionalCandidates returns each candidate with a condition (ops.Conditions).
func (v view) ConditionalCandidates() []ops.ConditionalCandidate { return v.conditional("") }

func (v view) conditional(where string, args ...any) []ops.ConditionalCandidate {
	if !v.hasCatalogTable("conditional_candidates") {
		return nil
	}
	defer v.diag.Dependency(v.diag.Now())
	rows, err := v.q.QueryContext(v.ctx, `SELECT id, snapshot, collection, policy, expected_head, condition
		FROM main.conditional_candidates`+where+` ORDER BY id`, args...)
	if err != nil {
		ops.Raise(err)
	}
	defer rows.Close()
	var found []ops.ConditionalCandidate
	for rows.Next() {
		var id, snapshot, collection, policy, expected, condition []byte
		if err := rows.Scan(&id, &snapshot, &collection, &policy, &expected, &condition); err != nil {
			ops.Raise(err)
		}
		heads, err := ops.ParseCondition(condition)
		if err != nil {
			ops.Raise(err)
		}
		found = append(found, ops.ConditionalCandidate{Candidate: ops.Candidate{ID: refOf(id), Snapshot: refOf(snapshot),
			Collection: string(collection), Policy: string(policy), ExpectedHead: optionalRef(expected)}, ExpectedHeads: heads})
	}
	if err := rows.Err(); err != nil {
		ops.Raise(err)
	}
	return found
}

// RequiredHeads returns the required names of a target collection (ops.Conditions).
func (v view) RequiredHeads(collection string) []string {
	if !v.hasCatalogTable("required_heads") {
		return nil
	}
	defer v.diag.Dependency(v.diag.Now())
	rows, err := v.q.QueryContext(v.ctx, `SELECT name FROM main.required_heads WHERE collection = ? ORDER BY name`, []byte(collection))
	if err != nil {
		ops.Raise(err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name []byte
		if err := rows.Scan(&name); err != nil {
			ops.Raise(err)
		}
		names = append(names, string(name))
	}
	if err := rows.Err(); err != nil {
		ops.Raise(err)
	}
	return names
}

func (v view) Candidates() []ops.Candidate {
	return v.candidates("")
}

func (v view) Candidate(id string) (ops.Candidate, bool) {
	found := v.candidates(" WHERE id = ?", key(id))
	if len(found) == 0 {
		return ops.Candidate{}, false
	}
	return found[0], true
}

func (v view) candidates(where string, args ...any) []ops.Candidate {
	if !v.hasCatalogTable("candidates") {
		return nil
	}
	defer v.diag.Dependency(v.diag.Now())
	rows, err := v.q.QueryContext(v.ctx,
		`SELECT id, snapshot, collection, policy, expected_head FROM main.candidates`+where+` ORDER BY id`, args...)
	if err != nil {
		ops.Raise(err)
	}
	defer rows.Close()
	var found []ops.Candidate
	for rows.Next() {
		var id, snapshot, collection, policy, expected []byte
		if err := rows.Scan(&id, &snapshot, &collection, &policy, &expected); err != nil {
			ops.Raise(err)
		}
		found = append(found, ops.Candidate{ID: refOf(id), Snapshot: refOf(snapshot), Collection: string(collection),
			Policy: string(policy), ExpectedHead: optionalRef(expected)})
	}
	if err := rows.Err(); err != nil {
		ops.Raise(err)
	}
	return found
}

func (v view) AllHeads() map[string]string {
	return v.latestHeads("")
}

func (v view) Heads(collections []string) map[string]string {
	if len(collections) == 0 {
		return map[string]string{}
	}
	// Hex keeps the collection names as BLOBs, including names that contain U+0000 (DEV-LAY-2).
	names := make([]string, len(collections))
	for i, name := range collections {
		names[i] = hex.EncodeToString([]byte(name))
	}
	return v.latestHeads(` WHERE collection IN (SELECT unhex(value) FROM json_each(?))`, list(names))
}

func (v view) latestHeads(where string, args ...any) map[string]string {
	heads := map[string]string{}
	if !v.hasCatalogTable("publications") {
		return heads
	}
	// One statement reads the current head of each collection (CTX-VIW-3, DEV-OUT-4).
	defer v.diag.Dependency(v.diag.Now())
	rows, err := v.q.QueryContext(v.ctx, `SELECT collection, head FROM main.publications WHERE seq IN
		(SELECT max(seq) FROM main.publications`+where+` GROUP BY collection)`, args...)
	if err != nil {
		ops.Raise(err)
	}
	defer rows.Close()
	for rows.Next() {
		var collection, head []byte
		if err := rows.Scan(&collection, &head); err != nil {
			ops.Raise(err)
		}
		heads[string(collection)] = refOf(head)
	}
	if err := rows.Err(); err != nil {
		ops.Raise(err)
	}
	return heads
}

func (v view) Published(id string) bool {
	if !v.hasCatalogTable("publications") {
		return false
	}
	var published bool
	defer v.diag.Dependency(v.diag.Now())
	err := v.q.QueryRowContext(v.ctx, `SELECT EXISTS (
		SELECT 1 FROM main.publications WHERE candidate = ?)`, key(id)).Scan(&published)
	if err != nil {
		ops.Raise(err)
	}
	return published
}

func (v view) Publications(collection string) []ops.Publication {
	if !v.hasCatalogTable("publications") {
		return nil
	}
	defer v.diag.Dependency(v.diag.Now())
	rows, err := v.q.QueryContext(v.ctx, `SELECT candidate, receipt, activation, previous_head, head
		FROM main.publications WHERE collection = ? ORDER BY seq`, []byte(collection))
	if err != nil {
		ops.Raise(err)
	}
	defer rows.Close()
	var log []ops.Publication
	for rows.Next() {
		var candidate, receipt, activation, previous, head []byte
		if err := rows.Scan(&candidate, &receipt, &activation, &previous, &head); err != nil {
			ops.Raise(err)
		}
		log = append(log, ops.Publication{Candidate: refOf(candidate), Receipt: refOf(receipt), Collection: collection,
			Activation: optionalRef(activation), PreviousHead: optionalRef(previous), Head: refOf(head)})
	}
	if err := rows.Err(); err != nil {
		ops.Raise(err)
	}
	return log
}

func (t tx) PutCandidate(c ops.Candidate) {
	if t.s.role != "output" {
		ops.Raise(errNoCatalog)
	}
	t.exec(candidateTable)
	t.exec(`INSERT INTO main.candidates (id, snapshot, collection, policy, expected_head) VALUES (?, ?, ?, ?, ?)`,
		key(c.ID), key(c.Snapshot), []byte(c.Collection), []byte(c.Policy), optionalKey(c.ExpectedHead))
}

// PutConditionalCandidate adds a candidate with a condition (ops.ConditionsTx).
func (t tx) PutConditionalCandidate(c ops.ConditionalCandidate) {
	if t.s.role != "output" {
		ops.Raise(errNoCatalog)
	}
	t.exec(conditionalTable)
	t.exec(`INSERT INTO main.conditional_candidates (id, snapshot, collection, policy, expected_head, condition) VALUES (?, ?, ?, ?, ?, ?)`,
		key(c.ID), key(c.Snapshot), []byte(c.Collection), []byte(c.Policy), optionalKey(c.ExpectedHead), ops.ConditionText(c.ExpectedHeads))
}

// DeleteConditionalCandidates removes candidates with a condition (ops.ConditionsTx).
func (t tx) DeleteConditionalCandidates(ids []string) {
	if len(ids) > 0 && t.hasCatalogTable("conditional_candidates") {
		t.exec(`DELETE FROM main.conditional_candidates WHERE id IN (SELECT unhex(value) FROM json_each(?))`, hexList(ids))
	}
}

// DeclareRequiredHeads adds required names of a target collection (ops.ConditionsTx). A device store has no
// catalog and refuses each publication (BUN-IMP-6), so the declaration has no effect there.
func (t tx) DeclareRequiredHeads(collection string, names []string) {
	if t.s.role != "output" {
		return
	}
	t.exec(requiredTable)
	for _, name := range names {
		t.exec(`INSERT OR IGNORE INTO main.required_heads (collection, name) VALUES (?, ?)`, []byte(collection), []byte(name))
	}
}

// DeleteCandidates removes rows of the output catalog. The publication records stay (PUB-LOG-2).
func (t tx) DeleteCandidates(ids []string) {
	if len(ids) == 0 {
		return
	}
	if t.s.role != "output" {
		ops.Raise(errNoCatalog)
	}
	if t.hasCatalogTable("candidates") {
		t.exec(`DELETE FROM main.candidates WHERE id IN (SELECT unhex(value) FROM json_each(?))`, hexList(ids))
	}
}

func (t tx) Publish(p ops.Publication) {
	if t.s.role != "output" {
		ops.Raise(errNoCatalog)
	}
	if len(t.RequiredHeads(p.Collection)) > 0 {
		if _, conditional := t.ConditionalCandidate(p.Candidate); !conditional {
			ops.ConditionRequired()
		}
	}
	t.exec(publicationTable)
	t.exec(`CREATE INDEX IF NOT EXISTS main.publications_collection ON publications (collection, seq)`)
	// The new publication is also the new head. Both become visible at the commit (PUB-HED-3).
	t.exec(`INSERT INTO main.publications (candidate, receipt, activation, collection, previous_head, head)
		VALUES (?, ?, ?, ?, ?, ?)`, key(p.Candidate), key(p.Receipt), optionalKey(p.Activation),
		[]byte(p.Collection), optionalKey(p.PreviousHead), key(p.Head))
}
