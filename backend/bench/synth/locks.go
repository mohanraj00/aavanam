package synth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// The dimensions of the shape S3: saved plans with one input lock each, on fee tables that one collection publishes.
const (
	S3Tables  = 40 // the fee tables of the collection
	S3Inputs  = 4  // the tables of one lock
	S3Revised = 2  // the tables with a new revision in the second snapshot
)

// S3Store is the store of the shape S3.
type S3Store struct {
	First, Second string   // the two snapshots
	Locks         []string // one lock for each plan
	store         *Store
}

// Changed tells if a plan has a table with a new revision. Plan n has the tables n, n+10, n+20 and n+30 (modulo 40),
// and the tables 0 and 1 have a new revision. Thus 2 of each 10 plans have one changed input.
func (s *S3Store) Changed(plan int) bool { return plan%(S3Tables/S3Inputs) < S3Revised }

// S3Summary is the record of the store.
type S3Summary struct {
	Locks         int    `json:"locks"`
	ChangedLocks  int    `json:"changed_locks"`
	Tables        int    `json:"tables"`
	TablesOfLock  int    `json:"tables_of_each_lock"`
	Revised       int    `json:"revised_tables"`
	Descriptors   int    `json:"descriptors"`
	PayloadBytes  int64  `json:"payload_bytes"`
	RequestDigest string `json:"request_digest"`
}

// Summary returns the record of the store.
func (s *S3Store) Summary() S3Summary {
	changed := 0
	for n := range s.Locks {
		if s.Changed(n) {
			changed++
		}
	}
	return S3Summary{Locks: len(s.Locks), ChangedLocks: changed, Tables: S3Tables, TablesOfLock: S3Inputs, Revised: S3Revised,
		Descriptors: s.store.Descriptors, PayloadBytes: s.store.PayloadBytes, RequestDigest: hex.EncodeToString(s.store.digest.Sum(nil))}
}

func feeTable(table, version int) desc {
	text := fmt.Sprintf(`{"columns": ["days", "fee"], "key": ["days"], "rows": [[7, "%d.00"], [14, "%d.50"]]}`, table, table+version)
	return desc{value: map[string]any{"kind": "artifact", "artifact_type": "sample/document/v1", "logical_id": fmt.Sprintf("fees:%02d", table)},
		payload: []byte(text), media: "application/json"}
}

// snapshot writes one unit for each table, and a snapshot of the units.
func (s *S3Store) snapshot(w *writer, tables []string) string {
	bindings, units := make([]desc, len(tables)), make([]desc, len(tables))
	for n, table := range tables {
		bindings[n] = desc{value: map[string]any{"kind": "binding-set", "logical_id": fmt.Sprintf("bindings:%02d", n), "bindings": map[string]any{"fees": table}}}
	}
	for n, ref := range w.put(bindings) {
		units[n] = desc{value: map[string]any{"kind": "knowledge-unit", "logical_id": fmt.Sprintf("unit:%02d", n), "binding_set": ref}}
	}
	if w.err != nil {
		return ""
	}
	ref := w.ref("create_snapshot", "ref", map[string]any{"collection": "sample-fees", "units": w.put(units)})
	s.store.Descriptors++
	return ref
}

// BuildS3 makes the store: the first snapshot, one lock for each plan, and the second snapshot with the revised tables.
func BuildS3(ctx context.Context, store *ops.Store, plans int) (*S3Store, error) {
	s := &S3Store{store: &Store{digest: sha256.New()}}
	w := &writer{ctx: ctx, store: store, s: s.store}
	list := make([]desc, S3Tables)
	for n := range list {
		list[n] = feeTable(n, 0)
	}
	tables := w.put(list)
	if w.err != nil {
		return nil, w.err
	}
	s.First = s.snapshot(w, tables)
	locks := make([]desc, plans)
	for n := range locks {
		inputs := make([]string, S3Inputs)
		for k := range inputs {
			inputs[k] = tables[(n+k*S3Tables/S3Inputs)%S3Tables]
		}
		locks[n] = desc{value: map[string]any{"kind": "build-lock", "inputs": inputs, "consumer": fmt.Sprintf("plan-%05d", n),
			"completeness": "aavanam/closure-only/v1"}}
	}
	s.Locks = w.put(locks)
	later := append([]string(nil), tables...)
	revised := make([]desc, S3Revised)
	for n := range revised {
		revised[n] = feeTable(n, 1)
	}
	copy(later, w.put(revised))
	s.Second = s.snapshot(w, later)
	return s, w.err
}
