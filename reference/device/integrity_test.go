package device

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/mohanraj00/aavanam/backend/cmd/aavanam-check/storecheck"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// Each expected report comes from the rules of docs/how-to/check-a-store.md, not from a run of the check.

func payloadDigest(data string) string {
	sum := sha256.Sum256([]byte(data))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// sourceText is the canonical text of a source whose payload has the bytes of `data`.
func sourceText(data string) []byte {
	return []byte(fmt.Sprintf(`{"descriptor_profile":"aavanam/base/v1","kind":"source","payload":{"digest":%q,"media_type":"text/plain","size":%d}}`,
		payloadDigest(data), len(data)))
}

// snapshotText is the canonical text of a snapshot with the units `units`.
func snapshotText(collection string, units ...string) []byte {
	text, err := json.Marshal(units)
	if err != nil {
		panic(err)
	}
	return []byte(fmt.Sprintf(`{"collection":%q,"descriptor_profile":"aavanam/base/v1","kind":"snapshot","units":%s}`, collection, text))
}

func checked(t *testing.T, s *Store, collection string, bounded bool) storecheck.Report {
	t.Helper()
	before := s.Fingerprint()
	report, err := s.CheckIntegrity(context.Background(), storecheck.Bound{Collection: collection, HasCollection: bounded})
	if err != nil {
		t.Fatal(err)
	}
	if s.Fingerprint() != before {
		t.Fatal("the check changed the store")
	}
	return report
}

func TestCheckIntegrity(t *testing.T) {
	dir, dev, out := open(t)
	snap, alpha, beta, gamma, delta, epsilon := ref(1), ref(10), ref(11), ref(12), ref(13), ref(14)
	dev.Session(context.Background()).Update(func(tx ops.Tx) {
		for _, o := range []struct{ ref, data string }{{alpha, "alpha"}, {beta, "beta"}, {gamma, "gamma"}, {delta, "delta"}} {
			tx.PutObject(ops.Object{Ref: o.ref, Kind: "source", Text: sourceText(o.data)})
		}
		tx.PutBlob(payloadDigest("alpha"), []byte("alpha"))
		tx.PutBlob(payloadDigest("beta"), []byte("different bytes")) // a payload with different bytes
		tx.PutDeferred(payloadDigest("gamma"), gamma)                // a withheld payload (BUN-IMP-9)
		// delta has no payload bytes and no deferred record, and epsilon is not in the store.
		tx.PutObject(ops.Object{Ref: snap, Kind: "snapshot", Collection: "sample-catalog", Text: snapshotText("sample-catalog", alpha, beta, gamma, delta, epsilon)})
	})
	want := storecheck.Report{
		Format: storecheck.Format,
		Scope:  map[string]string{},
		Counts: storecheck.Counts{Snapshots: 1, Objects: 5, Payloads: 2, Withheld: 1},
		Problems: []storecheck.Problem{
			{Problem: storecheck.PayloadMismatch, Digest: payloadDigest("beta"), Found: payloadDigest("different bytes")},
			{Problem: storecheck.MissingPayload, Digest: payloadDigest("delta"), Ref: delta},
			{Problem: storecheck.MissingObject, Ref: epsilon, From: snap},
		},
	}
	if got := checked(t, dev, "", false); !reflect.DeepEqual(got, want) {
		t.Fatalf("the report is %+v, not %+v", got, want)
	}
	want.Scope = map[string]string{"collection": "sample-catalog"}
	if got := checked(t, dev, "sample-catalog", true); !reflect.DeepEqual(got, want) {
		t.Fatalf("the report with the bound is %+v, not %+v", got, want)
	}
	none := storecheck.Report{Format: storecheck.Format, Scope: map[string]string{"collection": "sample-other"}, Problems: []storecheck.Problem{}}
	if got := checked(t, dev, "sample-other", true); !reflect.DeepEqual(got, none) {
		t.Fatalf("the report of a collection with no snapshot is %+v", got)
	}

	// The local output store. Its object zeta names bytes that the device store keeps, and its snapshot names
	// an object of the device store (BUN-IMP-8). The two are not problems.
	top, zeta := ref(2), ref(15)
	out.Session(context.Background()).Update(func(tx ops.Tx) {
		tx.PutObject(ops.Object{Ref: zeta, Kind: "source", Text: []byte(`{"descriptor_profile":"aavanam/base/v1","kind":"source","logical_id":"zeta","payload":{"digest":"` +
			payloadDigest("alpha") + `","media_type":"text/plain","size":5}}`)})
		tx.PutObject(ops.Object{Ref: top, Kind: "snapshot", Collection: "sample-output", Text: snapshotText("sample-output", zeta, alpha)})
	})
	output := storecheck.Report{Format: storecheck.Format, Scope: map[string]string{}, Problems: []storecheck.Problem{},
		Counts: storecheck.Counts{Snapshots: 1, Objects: 2, Payloads: 1}}
	if got := checked(t, out, "", false); !reflect.DeepEqual(got, output) {
		t.Fatalf("the report of the local output store is %+v, not %+v", got, output)
	}

	// The check runs on a read-only open (DEV-RO-1), and it gives the same report.
	dev.Close()
	out.Close()
	roDev, roOut, err := OpenReadOnly(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer roDev.Close()
	defer roOut.Close()
	if got := checked(t, roDev, "sample-catalog", true); !reflect.DeepEqual(got, want) {
		t.Fatalf("the report of the read-only open is %+v, not %+v", got, want)
	}
	if got := checked(t, roOut, "", false); !reflect.DeepEqual(got, output) {
		t.Fatalf("the report of the read-only local output store is %+v, not %+v", got, output)
	}
}

// The JSON form of the report is the form of the check of the backend.
func TestIntegrityReportForm(t *testing.T) {
	_, dev, _ := open(t)
	dev.Session(context.Background()).Update(func(tx ops.Tx) {
		tx.PutObject(ops.Object{Ref: ref(10), Kind: "source", Text: sourceText("alpha")})
		tx.PutBlob(payloadDigest("alpha"), []byte("alpha"))
		tx.PutObject(ops.Object{Ref: ref(1), Kind: "snapshot", Collection: "sample-catalog", Text: snapshotText("sample-catalog", ref(10))})
	})
	text, err := json.MarshalIndent(checked(t, dev, "sample-catalog", true), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "counts": {
    "objects": 2,
    "payloads": 1,
    "removed": 0,
    "snapshots": 1,
    "withheld": 0
  },
  "format": "aavanam/store-check/v1",
  "problems": [],
  "scope": {
    "collection": "sample-catalog"
  }
}`
	if string(text) != want {
		t.Fatalf("the JSON form of the report is:\n%s", text)
	}
}
