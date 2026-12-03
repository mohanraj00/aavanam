// Package storecheck checks the integrity of a store through the read interface of its storage
// (docs/how-to/check-a-store.md).
//
// The check reads each payload of the store, calculates its SHA-256 digest and compares it with the digest
// that names the payload (IDN-CAN-2). It follows the references of each snapshot, and it checks that the
// store has each object that they name. It calls only read methods, so it does not change the store.
//
// A withheld payload (BUN-IMP-9) and a removed object (REL-RMV-7) are not problems. The report counts them
// apart. The check is a command, not an operation of the contract. Its report form is experimental.
package storecheck

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"

	"github.com/mohanraj00/aavanam/backend/core/check"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// Format is the form of the report.
const Format = "aavanam/store-check/v1"

// The problems of a report, in the order of the report.
const (
	PayloadMismatch = "payload_mismatch" // the bytes of a payload do not have its digest
	MissingPayload  = "missing_payload"  // an object names a payload, and the store has no bytes and no deferred record
	MissingObject   = "missing_object"   // an object in the references of a snapshot is not in the store
)

// Bound limits a check to the snapshots of one collection or of the collections of one section. The zero
// value is no bound. A bound has a collection or a section, not the two.
type Bound struct {
	Collection, Section       string
	HasCollection, HasSection bool
}

// Counts are the numbers of the things that the check read.
type Counts struct {
	Objects   int `json:"objects"`   // the objects of the store that the check read
	Payloads  int `json:"payloads"`  // the payloads whose bytes the check read
	Removed   int `json:"removed"`   // the removed objects in the references of the snapshots
	Snapshots int `json:"snapshots"` // the snapshots whose references the check followed
	Withheld  int `json:"withheld"`  // the payloads with a deferred record and no bytes
}

// Problem is one item of a report. A field that does not apply is empty.
type Problem struct {
	Digest  string `json:"digest,omitempty"` // the payload, for the two payload problems
	Found   string `json:"found,omitempty"`  // the digest of the stored bytes, for a payload_mismatch
	From    string `json:"from,omitempty"`   // one object that names the missing object
	Problem string `json:"problem"`
	Ref     string `json:"ref,omitempty"` // the missing object, or the first object that names the missing payload
}

// Report is the result of a check. The JSON fields are in ascending order of their names.
type Report struct {
	Counts   Counts            `json:"counts"`
	Format   string            `json:"format"`
	Problems []Problem         `json:"problems"`
	Scope    map[string]string `json:"scope"`
}

// Run checks the store of the reader. For one state of a store that other programs change, give it a
// reader of one read transaction. A storage fault of the reader comes back as the error.
func Run(r ops.Reader, bound Bound) (report Report, err error) {
	defer func() {
		if p := recover(); p != nil {
			fault, ok := p.(*ops.Fault)
			if !ok {
				panic(p)
			}
			err = fault
		}
	}()
	if bound.HasCollection && bound.HasSection {
		return Report{}, errors.New("a check has one bound: a collection or a section")
	}
	report = Report{Format: Format, Problems: []Problem{}, Scope: map[string]string{}}
	bounded := bound.HasCollection || bound.HasSection
	if bound.HasCollection {
		report.Scope["collection"] = bound.Collection
	}
	if bound.HasSection {
		report.Scope["section"] = bound.Section
	}

	listed := r.OwnObjects()
	var snapshots []string
	for _, o := range listed {
		if o.Kind != "snapshot" {
			continue
		}
		desc, err := descriptor(r, o.Ref)
		if err != nil {
			return Report{}, err
		}
		name, _ := desc.Get("collection")
		if bound.HasCollection && name.Str != bound.Collection {
			continue
		}
		if section, declared := r.Section(name.Str); bound.HasSection && (!declared || section != bound.Section) {
			continue
		}
		snapshots = append(snapshots, o.Ref)
	}
	removed := map[string]bool{}
	for _, ref := range r.RemovedRefs() {
		removed[ref] = true
	}

	// The references of each snapshot (KND-DEP-3). The walk follows the kept references of a removed object
	// (REL-RMV-8).
	seen := map[string]bool{}
	for _, ref := range snapshots {
		seen[ref] = true
	}
	gone := 0
	for todo := append([]string(nil), snapshots...); len(todo) > 0; todo = todo[1:] {
		for _, target := range r.Targets(todo[0]) {
			if seen[target] {
				continue
			}
			seen[target] = true
			todo = append(todo, target)
			// The reader finds an object of this store. A local output store also finds an object of its
			// device store (BUN-IMP-8).
			if _, _, has := r.Object(target); has {
				continue
			}
			if removed[target] {
				gone++
			} else {
				report.Problems = append(report.Problems, Problem{Problem: MissingObject, Ref: target, From: todo[0]})
			}
		}
	}

	// The payloads that the objects name. With a bound, the objects are the objects of the snapshots.
	named := map[string]string{} // each digest and the first object that names it
	for _, o := range listed {
		if bounded && !seen[o.Ref] {
			continue
		}
		report.Counts.Objects++
		desc, err := descriptor(r, o.Ref)
		if err != nil {
			return Report{}, err
		}
		for _, payload := range check.Payloads(desc) {
			if _, has := named[payload.Digest]; !has {
				named[payload.Digest] = o.Ref
			}
		}
	}
	digests := make([]string, 0, len(named))
	for digest := range named {
		digests = append(digests, digest)
	}
	sort.Strings(digests)
	read := map[string]bool{}
	compare := func(digest string) {
		data, ok := r.Blob(digest)
		if !ok || read[digest] {
			return
		}
		read[digest] = true
		sum := sha256.Sum256(data)
		if found := "sha256:" + hex.EncodeToString(sum[:]); found != digest {
			report.Problems = append(report.Problems, Problem{Problem: PayloadMismatch, Digest: digest, Found: found})
		}
	}
	if !bounded { // each payload that this store keeps, also one that no object names
		for _, digest := range r.OwnBlobs() {
			compare(digest)
		}
	}
	for _, digest := range digests {
		compare(digest) // also the bytes that a device store keeps for an object of its local output store
		switch {
		case read[digest]:
		case len(r.DeferredRefs(digest)) > 0: // BUN-IMP-9
			report.Counts.Withheld++
		default:
			report.Problems = append(report.Problems, Problem{Problem: MissingPayload, Digest: digest, Ref: named[digest]})
		}
	}

	report.Counts.Snapshots, report.Counts.Payloads, report.Counts.Removed = len(snapshots), len(read), gone
	order := map[string]int{PayloadMismatch: 0, MissingPayload: 1, MissingObject: 2}
	key := func(p Problem) string {
		if p.Problem == MissingObject {
			return p.Ref
		}
		return p.Digest
	}
	sort.SliceStable(report.Problems, func(a, b int) bool {
		x, y := report.Problems[a], report.Problems[b]
		if x.Problem != y.Problem {
			return order[x.Problem] < order[y.Problem]
		}
		if key(x) != key(y) {
			return key(x) < key(y)
		}
		return x.From < y.From
	})
	return report, nil
}

// descriptor returns the value of the canonical text of an object of the store.
func descriptor(r ops.Reader, ref string) (jsontext.Value, error) {
	_, text, ok := r.Object(ref)
	if !ok {
		return jsontext.Value{}, fmt.Errorf("the store listed the object %s, and it has no descriptor", ref)
	}
	desc, formError := jsontext.Parse(text, jsontext.Strict)
	if formError != nil {
		return jsontext.Value{}, fmt.Errorf("the descriptor of the object %s is not a canonical text", ref)
	}
	return desc, nil
}
