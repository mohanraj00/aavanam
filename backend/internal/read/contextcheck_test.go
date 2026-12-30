package read

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/text"
	"github.com/mohanraj00/aavanam/backend/internal/write"
)

// observed is a storage with the optional parts of a Reader for lists. It counts the reads, and `before` runs
// before each read of descriptors.
type observed struct {
	ops.Storage
	counts *readCounts
}

type readCounts struct {
	descriptors, single, lists atomic.Int64
	blobs                      atomic.Int64 // the payloads whose bytes the storage read
	before                     func()
}

type observedSession struct {
	ops.Session
	counts *readCounts
}

func (s observed) Session(ctx context.Context) ops.Session {
	return observedSession{s.Storage.Session(ctx), s.counts}
}

func (s observedSession) Object(ref string) (string, []byte, bool) {
	s.counts.single.Add(1)
	return s.Session.Object(ref)
}

func (s observedSession) Objects(refs []string) map[string][]byte {
	if s.counts.before != nil {
		s.counts.before()
	}
	s.counts.lists.Add(1)
	s.counts.descriptors.Add(int64(len(refs)))
	out := map[string][]byte{}
	for _, ref := range refs {
		if _, text, ok := s.Session.Object(ref); ok {
			out[ref] = text
		}
	}
	return out
}

func (s observedSession) Blob(digest string) ([]byte, bool) {
	s.counts.single.Add(1)
	s.counts.blobs.Add(1)
	return s.Session.Blob(digest)
}

func (s observedSession) Blobs(digests []string) map[string][]byte {
	s.counts.lists.Add(1)
	s.counts.blobs.Add(int64(len(digests)))
	out := map[string][]byte{}
	for _, digest := range digests {
		if data, ok := s.Session.Blob(digest); ok {
			out[digest] = data
		}
	}
	return out
}

func (s observedSession) HasBlobs(digests []string) map[string]bool {
	s.counts.lists.Add(1)
	out := map[string]bool{}
	for _, digest := range digests {
		if _, ok := s.Session.Blob(digest); ok {
			out[digest] = true
		}
	}
	return out
}

func (s observedSession) Deferred(refs []string) map[string]bool {
	s.counts.lists.Add(1)
	return map[string]bool{}
}

func (s observedSession) MembersOf(id string, refs []string) map[string]bool {
	s.counts.lists.Add(1)
	out := map[string]bool{}
	for _, ref := range refs {
		if s.IsMember(id, ref) {
			out[ref] = true
		}
	}
	return out
}

func (s observedSession) SourcesOf(string, []string) map[string][]string { panic("not used") }

// checked is a store with one snapshot of `count` units, each with one document.
type checked struct {
	*bench
	storage   *memstore.Store
	counts    *readCounts
	snapshot  string
	documents []string
	id        string // a read context with the snapshot
}

func newChecked(t testing.TB, count int) *checked {
	t.Helper()
	c := &checked{bench: newBench(t), storage: memstore.New(), counts: &readCounts{}}
	c.open()
	var payloads [][]byte
	var documents []object
	for n := range count {
		data := []byte(fmt.Sprintf("page %d\n", n))
		payloads = append(payloads, data)
		documents = append(documents, object{"kind": "artifact", "artifact_type": "sample/document/v1",
			"payload": object{"digest": jsontext.Digest(data), "media_type": "text/plain", "size": len(data)}})
	}
	c.documents = c.put(payloads, documents...)
	var sets, units []object
	for _, document := range c.documents {
		sets = append(sets, object{"kind": "binding-set", "bindings": object{"doc": document}})
	}
	for n, set := range c.put(nil, sets...) {
		units = append(units, object{"kind": "knowledge-unit", "logical_id": fmt.Sprintf("unit-%04d", n), "binding_set": set})
	}
	c.snapshot = c.put(nil, object{"kind": "snapshot", "collection": "c", "units": c.put(nil, units...)})[0]
	c.id = c.context(c.snapshot)
	c.open()
	return c
}

// open makes a new store on the storage, as a process that starts again does.
func (c *checked) open() {
	registry := ops.NewRegistry()
	Register(registry)
	text.Register(registry)
	write.Register(registry)
	c.store = ops.New(ops.Writer, observed{c.storage, c.counts}, registry)
}

func (c *checked) listing(ctx context.Context) envelope.Envelope {
	text, _ := json.Marshal(object{"context": c.id, "subject": c.snapshot})
	return c.store.Call(ctx, jsontext.S("coverage"), text)
}

func (c *checked) damage(ref string) {
	c.storage.Session(context.Background()).Update(func(tx ops.Tx) {
		kind, text, _ := tx.Object(ref)
		text = bytes.Replace(text, []byte("aavanam/base/v1"), []byte("aavanam/base/v2"), 1)
		targets := tx.Targets(ref)
		tx.DeleteObjects([]string{ref})
		tx.PutObject(ops.Object{Ref: ref, Kind: kind, Text: text, Targets: targets})
	})
	c.store.Forget([]string{ref})
}

func outcome(e envelope.Envelope) string {
	if len(e.Reasons) == 0 {
		return e.Status
	}
	return e.Status + ":" + e.Reasons[0].Code
}

func want(t *testing.T, what string, e envelope.Envelope, expected string) {
	t.Helper()
	if got := outcome(e); got != expected {
		t.Errorf("%s: %s, not %s", what, got, expected)
	}
}

// Calls at the same time make one check, and a later call makes none (CTX-CHK-5).
func TestOneCheckForCallsAtTheSameTime(t *testing.T) {
	c := newChecked(t, 600) // 1801 members, so the check reads several descriptor parts
	var wait sync.WaitGroup
	for range 16 {
		wait.Go(func() { want(t, "a listing", c.listing(context.Background()), "ok") })
	}
	wait.Wait()
	if got := c.counts.descriptors.Load(); got != 1801 {
		t.Errorf("the calls read %d descriptors, not 1801", got)
	}
	want(t, "a later listing", c.listing(context.Background()), "ok")
	if got := c.counts.descriptors.Load(); got != 1801 {
		t.Errorf("a later call read %d descriptors again", got-1801)
	}
}

// A stopped check has no outcome (CTX-CHK-5). A call that waits for a check keeps its own deadline.
func TestStoppedCheckHasNoOutcome(t *testing.T) {
	c := newChecked(t, 600)
	stops := 0
	for ; stops < 100; stops++ {
		ctx := &ending{Context: context.Background(), last: stops + 1}
		e := c.listing(ctx)
		if ctx.checks < ctx.last {
			break
		}
		want(t, fmt.Sprintf("a stop at check %d", ctx.last), e, "failed:deadline_exceeded")
	}
	if stops < 4 {
		t.Errorf("the check of the context looks at the deadline %d times, not 4 or more", stops)
	}
	want(t, "the listing after the stops", c.listing(context.Background()), "ok")

	c.open()
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	c.counts.before = func() { once.Do(func() { close(started); <-release }) }
	first := make(chan envelope.Envelope)
	go func() { first <- c.listing(context.Background()) }()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	want(t, "a call that waits", c.listing(ctx), "failed:deadline_exceeded")
	close(release)
	want(t, "the call that checks", <-first, "ok")
}

// The store keeps a failed check while the context is open, and an exact read of a different member stays `ok`
// (CTX-CHK-3, CRD-READ-6).
func TestDamagedMember(t *testing.T) {
	c := newChecked(t, 3)
	c.damage(c.documents[1])
	want(t, "a listing", c.listing(context.Background()), "failed:descriptor_mismatch")
	want(t, "the listing again", c.listing(context.Background()), "failed:descriptor_mismatch")
	want(t, "a read of a different member", c.call("read", object{"context": c.id, "ref": c.documents[0]}), "ok")
	want(t, "a read of the damaged member", c.call("read", object{"context": c.id, "ref": c.documents[1]}), "failed:descriptor_mismatch")
	many := c.call("read_many", object{"context": c.id, "refs": c.documents})
	if many.Status != "partial" || many.Items[0].Status != "ok" || many.Items[1].Status != "failed" || many.Items[2].Status != "ok" {
		t.Errorf("read_many: %s", many.JSON())
	}
	want(t, "the end of the context", c.call("close_context", object{"context": c.id}), "ok")
	want(t, "a listing of a closed context", c.listing(context.Background()), "failed:context_expired")
}

// A member with no descriptor and no removal record makes the check fail (CTX-CHK-3).
func TestAbsentMember(t *testing.T) {
	c := newChecked(t, 3)
	c.storage.Session(context.Background()).Update(func(tx ops.Tx) { tx.DeleteObjects(c.documents[:1]) })
	want(t, "a listing", c.listing(context.Background()), "failed:descriptor_mismatch")
	want(t, "a read", c.call("read", object{"context": c.id, "ref": c.documents[0]}), "failed:descriptor_mismatch")
}

// A context that a removal ends during the check has no outcome, and the call gives `context_expired` (CTX-CHK-5).
func TestContextEndsDuringTheCheck(t *testing.T) {
	c := newChecked(t, 3)
	var once sync.Once
	c.counts.before = func() {
		once.Do(func() {
			c.storage.Session(context.Background()).Update(func(tx ops.Tx) {
				tx.DeleteContexts([]string{c.id})
				tx.DeleteObjects(c.documents[:1])
			})
		})
	}
	want(t, "the listing", c.listing(context.Background()), "failed:context_expired")
}

// A context that ends during a check that passes also has no outcome (CTX-CHK-5).
func TestContextEndsDuringACheckThatPasses(t *testing.T) {
	c := newChecked(t, 3)
	var once sync.Once
	c.counts.before = func() {
		once.Do(func() {
			c.storage.Session(context.Background()).Update(func(tx ops.Tx) { tx.DeleteContexts([]string{c.id}) })
		})
	}
	want(t, "the listing", c.listing(context.Background()), "failed:context_expired")
}

// The end of a declared life during a check removes no record, and the check has no outcome (CTX-LIF-2, CTX-CHK-5).
func TestLifeEndsDuringTheCheck(t *testing.T) {
	c := newChecked(t, 3)
	opened := c.call("open_context", object{"roots": []string{c.snapshot}, "life": 60})
	want(t, "the context", opened, "ok")
	c.id = opened.Context.Str
	var late atomic.Bool
	c.store.Clock = func() time.Time {
		if late.Load() {
			return time.Now().Add(61 * time.Second)
		}
		return time.Now()
	}
	c.counts.before = func() { late.Store(true) }
	want(t, "the listing", c.listing(context.Background()), "failed:context_expired")
	late.Store(false)
	c.counts.before = nil
	want(t, "a listing at an earlier time makes the check again", c.listing(context.Background()), "ok")
}

// read_many reads bounded descriptor parts, and it reads the bytes only for a request that returns them
// (CRD-MANY-3, CRD-MANY-4).
func TestReadManyReads(t *testing.T) {
	c := newChecked(t, 900)
	for _, only := range []bool{true, false} {
		c.open()
		c.counts.single.Store(0)
		c.counts.lists.Store(0)
		c.counts.blobs.Store(0)
		e := c.call("read_many", object{"context": c.id, "refs": c.documents, "descriptors_only": only})
		if e.Status != "ok" || len(e.Items) != 900 {
			t.Fatalf("read_many: %.300s", e.JSON())
		}
		blobs := map[bool]int64{true: 0, false: 900}[only]
		parts := (len(c.documents) + readManyDescriptorBatch - 1) / readManyDescriptorBatch
		maxLists := int64(4*parts + 1) // membership, descriptors, presence, deferred; then the payloads
		if single, lists := c.counts.single.Load(), c.counts.lists.Load(); single != 0 || lists > maxLists || c.counts.blobs.Load() != blobs {
			t.Errorf("descriptors_only %v: %d single reads, %d list reads, %d payloads", only, single, lists, c.counts.blobs.Load())
		}
	}
}

// The descriptor sum counts each entry, and its limit stops the operation before the store reads the bytes (CRD-MANY-4).
func TestReadManyDescriptorLimit(t *testing.T) {
	c := newChecked(t, 1)
	data := []byte("page 0\n")
	note := func(size int) object { // an artifact whose canonical descriptor has `size` bytes
		out := object{"descriptor_profile": "aavanam/base/v1", "kind": "artifact", "artifact_type": "sample/document/v1", "logical_id": "",
			"payload": object{"digest": jsontext.Digest(data), "media_type": "text/plain", "size": len(data)}}
		text, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		out["logical_id"] = strings.Repeat("n", size-len(text))
		return out
	}
	notes := c.put([][]byte{data}, note(ops.ReadManyMaxDescriptorBytes/16), note(1024))
	set := c.put(nil, object{"kind": "binding-set", "bindings": object{"large": notes[0], "small": notes[1]}})
	c.id = c.context(c.put(nil, object{"kind": "snapshot", "collection": "d", "units": c.put(nil, object{"kind": "knowledge-unit", "binding_set": set[0]})})[0])
	full := slices.Repeat(notes[:1], 16)
	for _, only := range []bool{true, false} {
		c.counts.blobs.Store(0)
		want(t, "a sum above the limit", c.call("read_many", object{"context": c.id, "refs": append(slices.Clone(full), notes[1]), "descriptors_only": only}), "failed:incomplete_result")
		if got := c.counts.blobs.Load(); got != 0 {
			t.Errorf("the refused call read %d payloads", got)
		}
		want(t, "a sum at the limit", c.call("read_many", object{"context": c.id, "refs": full, "descriptors_only": only}), "ok")
	}
}

// The payload limit stops the operation before the store reads the bytes (CRD-MANY-4).
func TestReadManyPayloadLimit(t *testing.T) {
	c := newChecked(t, 1)
	data := bytes.Repeat([]byte("x"), ops.ReadManyMaxPayloadBytes/2)
	large := c.put([][]byte{data}, object{"kind": "artifact", "artifact_type": "sample/document/v1",
		"payload": object{"digest": jsontext.Digest(data), "media_type": "text/plain", "size": len(data)}})[0]
	set := c.put(nil, object{"kind": "binding-set", "bindings": object{"large": large, "small": c.documents[0]}})
	c.id = c.context(c.put(nil, object{"kind": "snapshot", "collection": "d", "units": c.put(nil, object{"kind": "knowledge-unit", "binding_set": set[0]})})[0])
	c.counts.blobs.Store(0)
	want(t, "a sum above the limit", c.call("read_many", object{"context": c.id, "refs": []string{large, large, c.documents[0]}}), "failed:incomplete_result")
	if got := c.counts.blobs.Load(); got != 0 {
		t.Errorf("the refused call read %d payloads", got)
	}
	e := c.call("read_many", object{"context": c.id, "refs": []string{large, large}})
	want(t, "a sum at the limit", e, "ok")
	if got := c.counts.blobs.Load(); got != 1 {
		t.Errorf("the call read %d payloads, not 1", got)
	}
}
