package memstore

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/storagetest"
)

func update(s *Store, fn func(tx ops.Tx)) { s.Session(context.Background()).Update(fn) }

// An update gives the store each of its writes or none (STS-MAL-2).
func TestUpdateIsAtomic(t *testing.T) {
	s := New()
	update(s, func(tx ops.Tx) {
		tx.PutObject(ops.Object{Ref: "a", Kind: "source", Text: []byte(`{"k":1}`)})
	})
	before := s.Fingerprint()
	func() {
		defer func() { recover() }()
		update(s, func(tx ops.Tx) {
			tx.PutObject(ops.Object{Ref: "b", Kind: "reading", Text: []byte(`{}`), Targets: []string{"a"}})
			tx.PutBlob("d", []byte("bytes"))
			tx.PutDeferred("d2", "b")
			tx.Publish(ops.Publication{Candidate: "c", Collection: "col", Head: "b"})
			if _, _, ok := tx.Object("b"); !ok {
				t.Error("an update does not read its own write")
			}
			panic("stop")
		})
	}()
	r := s.Session(context.Background())
	if _, _, ok := r.Object("b"); ok || len(r.Sources("a")) != 0 || s.Fingerprint() != before {
		t.Error("an update that did not commit changed the store")
	}
	if _, ok := r.Blob("d"); ok || r.HasDeferred("b") || len(r.Heads([]string{"col"})) != 0 {
		t.Error("an update that did not commit changed the store")
	}
}

func TestContentAndCatalog(t *testing.T) {
	s := New()
	update(s, func(tx ops.Tx) {
		tx.PutObject(ops.Object{Ref: "a", Kind: "source", Text: []byte("A")})
		tx.PutObject(ops.Object{Ref: "s", Kind: "snapshot", Text: []byte("S"), Targets: []string{"b", "a"}, Collection: "col"})
		tx.PutObject(ops.Object{Ref: "a", Kind: "other", Text: []byte("changed")}) // IDN-CAN-3: no change
		tx.PutBlob("d", []byte("one"))
		tx.PutBlob("d", []byte("two"))
		tx.PutDeferred("w", "s")
		tx.PutDeferred("w", "a")
		tx.PutCandidate(ops.Candidate{ID: "c1", Snapshot: "s", Collection: "col", Policy: "p"})
		tx.Publish(ops.Publication{Candidate: "c1", Receipt: "r", Collection: "col", Head: "s"})
		tx.Publish(ops.Publication{Candidate: "c2", Receipt: "r", Collection: "other", Head: "x"})
		tx.Publish(ops.Publication{Candidate: "c3", Receipt: "r", Collection: "col", PreviousHead: "s", Head: "s2"})
		tx.PutContext("ctx", ops.ContextRecord{Roots: []string{"s"}, Capabilities: []string{"x"}})
	})
	r := s.Session(context.Background())
	if kind, text, _ := r.Object("a"); kind != "source" || string(text) != "A" {
		t.Errorf("a second write changed a descriptor: %s %s", kind, text)
	}
	if data, _ := r.Blob("d"); string(data) != "one" {
		t.Errorf("a second write changed bytes: %s", data)
	}
	if got := r.Targets("s"); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("targets: %v", got)
	}
	if got := r.Sources("a"); !reflect.DeepEqual(got, []string{"s"}) || !r.HasSnapshot("col") || r.HasSnapshot("other") {
		t.Errorf("sources: %v", got)
	}
	if got := r.DeferredRefs("w"); !reflect.DeepEqual(got, []string{"a", "s"}) || !r.HasDeferred("s") || r.HasDeferred("x") {
		t.Errorf("deferred: %v", got)
	}
	if got := r.Heads([]string{"col", "none", "other"}); !reflect.DeepEqual(got, map[string]string{"col": "s2", "other": "x"}) {
		t.Errorf("heads: %v", got)
	}
	log := r.Publications("col")
	if len(log) != 2 || log[0].Candidate != "c1" || log[1].PreviousHead != "s" || !r.Published("c2") || r.Published("c9") {
		t.Errorf("publications in the order of the head updates: %+v", log)
	}
	if c, ok := r.Candidate("c1"); !ok || c.Policy != "p" {
		t.Errorf("candidate: %+v", c)
	}
	if record, ok := r.Context("ctx"); !ok || record.Roots[0] != "s" || !r.IsMember("ctx", "a") || r.IsMember("ctx", "d") ||
		!reflect.DeepEqual(r.Members("ctx"), []string{"a", "b", "s"}) { // the closure of the root (CTX-OPN-2)
		t.Errorf("context: %+v", record)
	}
	before := s.Fingerprint()
	update(s, func(tx ops.Tx) {
		tx.ClearDeferred("w")
		tx.PutContext("ctx2", ops.ContextRecord{})
		tx.DeclareGate("col")
	})
	if r.HasDeferred("s") || len(r.DeferredRefs("w")) != 0 {
		t.Error("ClearDeferred kept a record")
	}
	if s.Fingerprint() == before {
		t.Error("a removed deferred record did not change the fingerprint")
	}
	before = s.Fingerprint()
	update(s, func(tx ops.Tx) { tx.PutContext("ctx3", ops.ContextRecord{Roots: []string{"a"}}) })
	if s.Fingerprint() != before {
		t.Error("a read context changed the fingerprint")
	}
	s.Reset()
	if _, _, ok := r.Object("a"); ok || s.Fingerprint() == before {
		t.Error("Reset kept content")
	}
}

func TestProducerRecords(t *testing.T) {
	s := New()
	update(s, func(tx ops.Tx) {
		tx.PutProducerObject("p", "k", []byte("v"))
		tx.PutProducerObject("p", "gone", []byte("v"))
		tx.DeleteProducerObject("p", "gone")
		tx.PutProducerRemoval("p", ops.Removal{Sequence: 1, Key: "gone", Time: "t", Reason: "r"})
		tx.PutProducerEntry("p", "log", ops.Entry{Sequence: 1, Data: []byte("e1")})
		tx.PutProducerEntry("p", "log", ops.Entry{Sequence: 2, Data: []byte("e2")})
	})
	r := s.Session(context.Background())
	if data, ok := r.ProducerObject("p", "k"); !ok || string(data) != "v" {
		t.Error("producer object")
	}
	if _, ok := r.ProducerObject("p", "gone"); ok || !r.ProducerRemoved("p", "gone") || r.ProducerRemoved("p", "k") || r.ProducerRemoved("q", "gone") {
		t.Error("producer removal")
	}
	if got := r.ProducerRemovals("p"); len(got) != 1 || got[0].Key != "gone" {
		t.Errorf("removals: %+v", got)
	}
	if got := r.ProducerEntries("p", "log"); len(got) != 2 || string(got[1].Data) != "e2" || len(r.ProducerEntries("p", "other")) != 0 {
		t.Errorf("entries: %+v", got)
	}
}

// A local output store reads the content of its device store, and keeps only what the device store does
// not have (BUN-IMP-8).
func TestOutputStoreReadsItsDeviceStore(t *testing.T) {
	device := New()
	output := device.Output()
	update(device, func(tx ops.Tx) {
		tx.PutObject(ops.Object{Ref: "a", Kind: "source", Text: []byte("A")})
		tx.PutObject(ops.Object{Ref: "b", Kind: "reading", Text: []byte("B"), Targets: []string{"a"}})
		tx.PutBlob("d", []byte("device bytes"))
		tx.PutDeferred("w", "b")
	})
	empty := output.Fingerprint()
	update(output, func(tx ops.Tx) {
		tx.PutObject(ops.Object{Ref: "a", Kind: "source", Text: []byte("A")})
		tx.PutBlob("d", []byte("device bytes"))
	})
	if output.Fingerprint() != empty {
		t.Error("the output store kept content that its device store has")
	}
	update(output, func(tx ops.Tx) {
		tx.PutObject(ops.Object{Ref: "lock", Kind: "execution-lock", Text: []byte("L"), Targets: []string{"a"}})
		tx.PutDeferred("w", "lock")
	})
	r := output.Session(context.Background())
	if _, _, ok := r.Object("b"); !ok {
		t.Error("the output store does not read a device descriptor")
	}
	if data, ok := r.Blob("d"); !ok || string(data) != "device bytes" {
		t.Error("the output store does not read device bytes")
	}
	if got := r.Sources("a"); !reflect.DeepEqual(got, []string{"b", "lock"}) {
		t.Errorf("sources over the two stores: %v", got)
	}
	if got := r.Targets("b"); !reflect.DeepEqual(got, []string{"a"}) || !r.HasDeferred("b") {
		t.Errorf("targets of a device descriptor: %v", got)
	}
	if got := r.DeferredRefs("w"); !reflect.DeepEqual(got, []string{"b", "lock"}) {
		t.Errorf("deferred records over the two stores: %v", got)
	}
	if _, _, ok := device.Session(context.Background()).Object("lock"); ok {
		t.Error("the device store has a descriptor of its output store")
	}
}

// Updates of different goroutines do not mix (the race detector checks the locks).
func TestUpdatesFromManyGoroutines(t *testing.T) {
	device := New()
	output := device.Output()
	var wg sync.WaitGroup
	for n := 0; n < 8; n++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				ref := string(rune('a'+n)) + string(rune('0'+i%10))
				update(device, func(tx ops.Tx) { tx.PutObject(ops.Object{Ref: ref, Kind: "source", Text: []byte(ref)}) })
				update(output, func(tx ops.Tx) { tx.PutObject(ops.Object{Ref: "o" + ref, Kind: "source", Text: []byte(ref)}) })
				output.Session(context.Background()).Object(ref)
				device.Fingerprint()
			}
		}(n)
	}
	wg.Wait()
	if _, _, ok := output.Session(context.Background()).Object("h9"); !ok {
		t.Error("a write is not in the store")
	}
}

// The contract that each storage of the core passes.
func TestStorageContract(t *testing.T) {
	storagetest.Storage(t, func(*testing.T) storagetest.Backing { return New() })
	storagetest.Removal(t, func(*testing.T) storagetest.Backing { return New() }, true, true)
}

// The reads and the export with a filter give the result of a full evaluation.
func TestFilterPaths(t *testing.T) {
	store := ops.New(ops.Writer, New(), storagetest.FilterRegistry())
	storagetest.FilterPaths(t, store, storagetest.PutFilterContent(t, store, 18))
}

// A filter makes the reasons of a failed check only for the items of the result.
func TestFilterAllocations(t *testing.T) {
	storagetest.FilterAllocations(t, ops.New(ops.Writer, New(), storagetest.FilterRegistry()))
}

// SGN-IMP-1: the session of a device store, and the session of its local output store, read the trust state
// that an update wrote (ops.TrustState). The import checks read the trust state through the session.
func TestSessionReadsTheTrustState(t *testing.T) {
	s := New()
	for name, storage := range map[string]*Store{"device": s, "output": s.Output()} {
		reader, ok := storage.Session(context.Background()).(ops.TrustState)
		if !ok {
			t.Fatalf("the session of the %s store has no Trust method", name)
		}
		if _, has := reader.Trust()[ops.TrustRoot]; has {
			t.Fatalf("a new %s store has a root key", name)
		}
	}
	update(s, func(tx ops.Tx) { tx.(ops.TrustUpdate).PutTrust(ops.TrustRoot, "key") })
	for name, storage := range map[string]*Store{"device": s, "output": s.Output()} {
		if root, has := storage.Session(context.Background()).(ops.TrustState).Trust()[ops.TrustRoot]; !has || root != "key" {
			t.Errorf("the session of the %s store reads the root key %q %v", name, root, has)
		}
	}
}

// BUN-SET-5: the session of a device store reads the active set that an update wrote (ops.ActiveSetReader).
func TestSessionReadsTheActiveSet(t *testing.T) {
	s := New()
	reader, ok := s.Session(context.Background()).(ops.ActiveSetReader)
	if !ok {
		t.Fatal("the session has no ActiveSet method")
	}
	if _, _, has := reader.ActiveSet(); has {
		t.Fatal("a new store has an active set")
	}
	update(s, func(tx ops.Tx) {
		tx.(ops.ActiveSetWriter).PutActiveSet("night-1", []string{"sha256:" + strings.Repeat("a", 64)})
	})
	id, roots, has := s.Session(context.Background()).(ops.ActiveSetReader).ActiveSet()
	if !has || id != "night-1" || len(roots) != 1 {
		t.Errorf("the session reads the active set %q %v %v", id, roots, has)
	}
}

// SGN-SET-5: an entry keeps each root and each required root one time. The record grows with the number of
// different values, not with the number of pairs or of repeated values. DeleteRequired removes a root from
// each entry, then each entry with no root (SGN-SET-2).
func TestRequirementEntries(t *testing.T) {
	s := New()
	value := func(i int) string { return fmt.Sprintf("sha256:%064x", i) }
	list := func(from, count, repeat int) (out []string) {
		for r := 0; r < repeat; r++ {
			for i := from; i < from+count; i++ {
				out = append(out, value(i))
			}
		}
		return out
	}
	size := func() (roots, required int) {
		for _, e := range s.st.requires {
			roots, required = roots+len(e.roots), required+len(e.required)
		}
		return roots, required
	}
	first, second := value(9001), value(9002)
	update(s, func(tx ops.Tx) { tx.(ops.RequirementWriter).PutRequired(first, list(1, 1, 800), list(2001, 800, 1)) })
	if r, q := size(); r != 1 || q != 800 {
		t.Fatalf("one root 800 times and 800 required roots keep %d and %d values, not 1 and 800", r, q)
	}
	update(s, func(tx ops.Tx) {
		tx.(ops.RequirementWriter).PutRequired(second, list(1001, 800, 1), list(2001, 800, 1))
	})
	if r, q := size(); r != 801 || q != 1600 {
		t.Fatalf("800 different roots and 800 required roots keep %d and %d values, not 801 and 1600", r, q)
	}
	view := s.Session(context.Background()).(ops.Requirements)
	if got := view.Required(value(1500)); !reflect.DeepEqual(got, list(2001, 800, 1)) {
		t.Fatalf("the required roots of a root: %d values", len(got))
	}
	update(s, func(tx ops.Tx) { tx.(ops.RequirementWriter).DeleteRequired(list(1001, 800, 1)) })
	if _, has := s.st.requires[second]; has || len(view.Required(value(1500))) != 0 {
		t.Fatal("an entry with no root stays")
	}
	if got := s.Session(context.Background()).(ops.Requirements).Required(value(1)); len(got) != 800 {
		t.Fatalf("DeleteRequired changed a different entry: %d required roots", len(got))
	}
}

// SGN-IMP-1: one read of the trust state gives one committed state. Each update changes two parts together,
// and each read of a session gives the two parts of the same update, also while the updates run.
func TestTrustIsOneState(t *testing.T) {
	s := New()
	put := func(n int) {
		update(s, func(tx ops.Tx) {
			tx.(ops.TrustUpdate).PutTrust(ops.TrustKeys, fmt.Sprint("keys ", n))
			tx.(ops.TrustUpdate).PutTrust(ops.TrustCompromised, fmt.Sprint("marks ", n))
		})
	}
	put(0)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for n := 1; n <= 2000; n++ {
			put(n)
		}
	}()
	for running := true; running; {
		select {
		case <-done:
			running = false
		default:
		}
		for _, storage := range []*Store{s, s.Output()} {
			state := storage.Session(context.Background()).(ops.TrustState).Trust()
			if strings.TrimPrefix(state[ops.TrustKeys], "keys ") != strings.TrimPrefix(state[ops.TrustCompromised], "marks ") {
				t.Fatalf("one read gave parts of two states: %v", state)
			}
		}
	}
}
