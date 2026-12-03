package storecheck

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// Each expected report comes from the rules of docs/how-to/check-a-store.md, not from a run of the check.

func ref(c string) string { return "sha256:" + strings.Repeat(c, 64) }

func digest(data string) string {
	sum := sha256.Sum256([]byte(data))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// source is the canonical text of a source whose payload has the bytes of `data`.
func source(data string) []byte {
	return []byte(fmt.Sprintf(`{"descriptor_profile":"aavanam/base/v1","kind":"source","payload":{"digest":%q,"media_type":"text/plain","size":%d}}`,
		digest(data), len(data)))
}

func snapshot(collection string) []byte {
	return []byte(fmt.Sprintf(`{"collection":%q,"descriptor_profile":"aavanam/base/v1","kind":"snapshot"}`, collection))
}

var (
	snapA, snapB       = ref("1"), ref("2") // the snapshots of `sample-evidence` and `sample-other`
	alpha, beta, gamma = ref("a"), ref("b"), ref("c")
)

// fixture is a store with two collections. The snapshot of `sample-evidence` names the sources alpha and beta.
// The snapshot of `sample-other` names the source gamma. Each source has one payload.
func fixture(t *testing.T) *memstore.Store {
	t.Helper()
	s := memstore.New()
	update(s, func(tx ops.Tx) {
		tx.DeclareSection("sample-evidence", "evidence")
		tx.DeclareSection("sample-other", "evidence")
		for _, o := range []struct{ ref, data string }{{alpha, "alpha"}, {beta, "beta"}, {gamma, "gamma"}} {
			tx.PutObject(ops.Object{Ref: o.ref, Kind: "source", Text: source(o.data)})
			tx.PutBlob(digest(o.data), []byte(o.data))
		}
		tx.PutObject(ops.Object{Ref: snapA, Kind: "snapshot", Text: snapshot("sample-evidence"), Targets: []string{alpha, beta},
			Collection: "sample-evidence"})
		tx.PutObject(ops.Object{Ref: snapB, Kind: "snapshot", Text: snapshot("sample-other"), Targets: []string{gamma},
			Collection: "sample-other"})
	})
	return s
}

func update(s *memstore.Store, fn func(tx ops.Tx)) { s.Session(context.Background()).Update(fn) }

func run(t *testing.T, s *memstore.Store, bound Bound) Report {
	t.Helper()
	before := s.Fingerprint()
	report, err := Run(s.Session(context.Background()), bound)
	if err != nil {
		t.Fatal(err)
	}
	if s.Fingerprint() != before {
		t.Fatal("the check changed the store")
	}
	return report
}

func expect(t *testing.T, got Report, counts Counts, problems ...Problem) {
	t.Helper()
	if problems == nil {
		problems = []Problem{}
	}
	if got.Format != Format || got.Counts != counts || !reflect.DeepEqual(got.Problems, problems) {
		t.Fatalf("the report is %+v, not counts %+v and problems %+v", got, counts, problems)
	}
}

func TestCleanStore(t *testing.T) {
	report := run(t, fixture(t), Bound{})
	expect(t, report, Counts{Snapshots: 2, Objects: 5, Payloads: 3})
	text, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "counts": {
    "objects": 5,
    "payloads": 3,
    "removed": 0,
    "snapshots": 2,
    "withheld": 0
  },
  "format": "aavanam/store-check/v1",
  "problems": [],
  "scope": {}
}`
	if string(text) != want {
		t.Fatalf("the JSON form of the report is:\n%s", text)
	}
}

func TestPayloadWithDifferentBytes(t *testing.T) {
	s := fixture(t)
	update(s, func(tx ops.Tx) {
		tx.DeleteBlobs([]string{digest("beta")})
		tx.PutBlob(digest("beta"), []byte("different bytes"))
	})
	expect(t, run(t, s, Bound{}), Counts{Snapshots: 2, Objects: 5, Payloads: 3},
		Problem{Problem: PayloadMismatch, Digest: digest("beta"), Found: digest("different bytes")})
}

func TestMissingPayload(t *testing.T) {
	s := fixture(t)
	update(s, func(tx ops.Tx) { tx.DeleteBlobs([]string{digest("alpha")}) })
	expect(t, run(t, s, Bound{}), Counts{Snapshots: 2, Objects: 5, Payloads: 2},
		Problem{Problem: MissingPayload, Digest: digest("alpha"), Ref: alpha})
}

func TestWithheldPayload(t *testing.T) { // BUN-IMP-9: the store keeps the descriptor without the bytes
	s := fixture(t)
	update(s, func(tx ops.Tx) {
		tx.DeleteBlobs([]string{digest("alpha")})
		tx.PutDeferred(digest("alpha"), alpha)
	})
	expect(t, run(t, s, Bound{}), Counts{Snapshots: 2, Objects: 5, Payloads: 2, Withheld: 1})
}

func TestRemovedObject(t *testing.T) { // REL-RMV-4: a removal takes the object and its payload
	s := fixture(t)
	update(s, func(tx ops.Tx) {
		tx.DeleteObjects([]string{alpha})
		tx.DeleteBlobs([]string{digest("alpha")})
		tx.PutRemoval(ops.RemovalRecord{Sequence: 1, Ref: alpha, Kind: "source", Time: "2026-01-01T00:00:00Z", Reason: "sample removal"})
	})
	expect(t, run(t, s, Bound{}), Counts{Snapshots: 2, Objects: 4, Payloads: 2, Removed: 1})
}

func TestMissingObject(t *testing.T) {
	s := fixture(t)
	update(s, func(tx ops.Tx) { tx.DeleteObjects([]string{alpha}) })
	// The check reads the payload that no object names now.
	expect(t, run(t, s, Bound{}), Counts{Snapshots: 2, Objects: 4, Payloads: 3},
		Problem{Problem: MissingObject, Ref: alpha, From: snapA})
}

func TestBound(t *testing.T) {
	s := fixture(t)
	update(s, func(tx ops.Tx) {
		tx.DeleteBlobs([]string{digest("gamma")})
		tx.PutBlob(digest("gamma"), []byte("different bytes"))
	})
	problem := Problem{Problem: PayloadMismatch, Digest: digest("gamma"), Found: digest("different bytes")}
	first := run(t, s, Bound{Collection: "sample-evidence", HasCollection: true})
	expect(t, first, Counts{Snapshots: 1, Objects: 3, Payloads: 2})
	if !reflect.DeepEqual(first.Scope, map[string]string{"collection": "sample-evidence"}) {
		t.Fatalf("the scope is %v", first.Scope)
	}
	expect(t, run(t, s, Bound{Collection: "sample-other", HasCollection: true}), Counts{Snapshots: 1, Objects: 2, Payloads: 1}, problem)
	section := run(t, s, Bound{Section: "evidence", HasSection: true})
	expect(t, section, Counts{Snapshots: 2, Objects: 5, Payloads: 3}, problem)
	if !reflect.DeepEqual(section.Scope, map[string]string{"section": "evidence"}) {
		t.Fatalf("the scope is %v", section.Scope)
	}
	expect(t, run(t, s, Bound{Section: "serving", HasSection: true}), Counts{})
	expect(t, run(t, s, Bound{}), Counts{Snapshots: 2, Objects: 5, Payloads: 3}, problem)
	if _, err := Run(s.Session(context.Background()), Bound{HasCollection: true, HasSection: true}); err == nil {
		t.Fatal("a check with two bounds gave no error")
	}
}

func TestProblemOrder(t *testing.T) {
	s := fixture(t)
	update(s, func(tx ops.Tx) {
		tx.DeleteObjects([]string{gamma})
		tx.DeleteBlobs([]string{digest("alpha"), digest("beta")})
		tx.PutBlob(digest("beta"), []byte("different bytes"))
	})
	expect(t, run(t, s, Bound{}), Counts{Snapshots: 2, Objects: 4, Payloads: 2},
		Problem{Problem: PayloadMismatch, Digest: digest("beta"), Found: digest("different bytes")},
		Problem{Problem: MissingPayload, Digest: digest("alpha"), Ref: alpha},
		Problem{Problem: MissingObject, Ref: gamma, From: snapB})
}
