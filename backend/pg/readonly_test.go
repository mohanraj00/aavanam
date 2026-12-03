package pg

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mohanraj00/aavanam/backend/cmd/aavanam-check/storecheck"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

func checkRef(c string) string { return "sha256:" + strings.Repeat(c, 64) }

func checkDigest(data string) string {
	sum := sha256.Sum256([]byte(data))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func checkSource(data string) []byte {
	return []byte(fmt.Sprintf(`{"descriptor_profile":"aavanam/base/v1","kind":"source","payload":{"digest":%q,"media_type":"text/plain","size":%d}}`,
		checkDigest(data), len(data)))
}

// The integrity check on PostgreSQL through a read-only open (docs/how-to/check-a-store.md). The store has
// one fault of each type, a withheld payload and a removed object. Each expected value comes from the rules
// of the guide. The check and the read-only open do not change the database.
func TestReadOnlyCheck(t *testing.T) {
	s := open(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	snap, alpha, beta, gamma, delta, epsilon := checkRef("1"), checkRef("a"), checkRef("b"), checkRef("c"), checkRef("d"), checkRef("e")
	update(s, func(tx ops.Tx) {
		tx.DeclareSection("sample-evidence", "evidence")
		for _, o := range []struct{ ref, data string }{{alpha, "alpha"}, {beta, "beta"}, {gamma, "gamma"}} {
			tx.PutObject(ops.Object{Ref: o.ref, Kind: "source", Text: checkSource(o.data)})
		}
		tx.PutBlob(checkDigest("beta"), []byte("different bytes")) // a payload with different bytes
		tx.PutDeferred(checkDigest("gamma"), gamma)                // a withheld payload (BUN-IMP-9)
		tx.PutRemoval(ops.RemovalRecord{Sequence: 1, Ref: delta, Kind: "source", Time: "2026-01-01T00:00:00Z", Reason: "sample removal"})
		tx.PutObject(ops.Object{Ref: snap, Kind: "snapshot", Collection: "sample-evidence",
			Text:    []byte(`{"collection":"sample-evidence","descriptor_profile":"aavanam/base/v1","kind":"snapshot"}`),
			Targets: []string{alpha, beta, gamma, delta, epsilon}}) // alpha has no payload bytes, and epsilon is not in the store
	})
	rows := func() (n int) {
		if err := s.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM closures) + (SELECT count(*) FROM schema_migrations)`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before, derived := s.Fingerprint(), rows()

	ro, err := OpenReadOnly(ctx, os.Getenv("AAVANAM_PG_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	want := storecheck.Report{
		Format: storecheck.Format,
		Scope:  map[string]string{"section": "evidence"},
		Counts: storecheck.Counts{Snapshots: 1, Objects: 4, Payloads: 1, Withheld: 1, Removed: 1},
		Problems: []storecheck.Problem{
			{Problem: storecheck.PayloadMismatch, Digest: checkDigest("beta"), Found: checkDigest("different bytes")},
			{Problem: storecheck.MissingPayload, Digest: checkDigest("alpha"), Ref: alpha},
			{Problem: storecheck.MissingObject, Ref: epsilon, From: snap},
		},
	}
	for _, bound := range []storecheck.Bound{{Section: "evidence", HasSection: true}, {}, {Collection: "sample-other", HasCollection: true}} {
		var got storecheck.Report
		var checkErr error
		if err := ro.Snapshot(ctx, func(r ops.Reader) { got, checkErr = storecheck.Run(r, bound) }); err != nil || checkErr != nil {
			t.Fatal(err, checkErr)
		}
		expected := want
		switch {
		case bound.HasCollection: // no snapshot of this collection is in the store
			expected = storecheck.Report{Format: storecheck.Format, Scope: map[string]string{"collection": "sample-other"}, Problems: []storecheck.Problem{}}
		case !bound.HasSection:
			expected.Scope = map[string]string{}
		}
		if !reflect.DeepEqual(got, expected) {
			t.Fatalf("bound %+v: the report is %+v, not %+v", bound, got, expected)
		}
	}

	// A write through the read-only store gives a storage fault, and it changes nothing.
	func() {
		defer func() {
			if _, ok := recover().(*ops.Fault); !ok {
				t.Fatal("a write through the read-only store gave no storage fault")
			}
		}()
		ro.Session(ctx).Update(func(tx ops.Tx) { tx.PutBlob(checkDigest("alpha"), []byte("alpha")) })
	}()
	if s.Fingerprint() != before || rows() != derived {
		t.Fatal("the read-only open or the check changed the database")
	}
}

// A read-only open does not make the schema. A database with no store schema gives an error.
func TestReadOnlyOpenNeedsTheSchema(t *testing.T) {
	s := open(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := s.pool.Exec(ctx, `CREATE SCHEMA IF NOT EXISTS aavanam_check_empty`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = s.pool.Exec(context.Background(), `DROP SCHEMA IF EXISTS aavanam_check_empty`) })
	dsn := os.Getenv("AAVANAM_PG_DSN")
	switch {
	case !strings.Contains(dsn, "://"):
		dsn += " search_path=aavanam_check_empty"
	case strings.Contains(dsn, "?"):
		dsn += "&search_path=aavanam_check_empty"
	default:
		dsn += "?search_path=aavanam_check_empty"
	}
	ro, err := OpenReadOnly(ctx, dsn)
	if err == nil {
		ro.Close()
		t.Fatal("a read-only open of a database with no store schema gave no error")
	}
	if !strings.Contains(err.Error(), "schema version 0") || strings.Contains(err.Error(), "://") {
		t.Fatalf("the error is %q", err)
	}
	var tables int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'aavanam_check_empty'`).Scan(&tables); err != nil || tables != 0 {
		t.Fatalf("the open made %d tables: %v", tables, err)
	}
	if _, err := OpenReadOnly(ctx, ""); err == nil {
		t.Fatal("a read-only open with no DSN gave no error")
	}
}
