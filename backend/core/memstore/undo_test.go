package memstore

import (
	"fmt"
	"reflect"
	"runtime"
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// fields returns the content of each field of the state. The printed form of a map has a fixed order.
func fields(s *Store) map[string]string {
	out := map[string]string{}
	v := reflect.ValueOf(*s.st)
	for i := range v.NumField() {
		out[v.Type().Field(i).Name] = fmt.Sprintf("%v", v.Field(i))
	}
	return out
}

func filled() *Store {
	s := New()
	update(s, func(w ops.Tx) {
		w.PutObject(ops.Object{Ref: "a", Kind: "source", Text: []byte(`{}`)})
		w.PutObject(ops.Object{Ref: "s", Kind: "snapshot", Text: []byte(`{}`), Targets: []string{"a"}, Collection: "col"})
		w.PutObject(ops.Object{Ref: "l", Kind: "layer", Text: []byte(`{}`), Targets: []string{"a"}, Collection: "col"})
		w.PutBlob("b1", []byte("one"))
		w.PutDeferred("d1", "a")
		w.PutDeferred("d2", "a")
		w.PutCandidate(ops.Candidate{ID: "c1"})
		w.PutContext("ctx", ops.ContextRecord{Roots: []string{"s"}})
		t := w.(tx)
		t.PutConditionalCandidate(ops.ConditionalCandidate{Candidate: ops.Candidate{ID: "cc1"}})
		t.DeclareRequiredHeads("other", []string{"n1"})
		t.PutRequired("st1", []string{"r1", "r2"}, []string{"q1"})
		t.PutRequired("st2", []string{"r1"}, []string{"q1"})
		t.PutTextTokens("b1", []string{"t0000000000000001"})
		t.PutWordTokens("b1", nil, true)
		t.PutTable("b1", []string{"c"}, [][]byte{[]byte("r")})
		t.PutTrust("part", "old")
		t.PutActiveSet("set1", []string{"s"})
		t.PutImport([]string{"s"})
		t.PutProducerObject("p", "k", []byte("v"))
		t.PutProducerRemoval("p", ops.Removal{Key: "x"})
		t.PutProducerEntry("p", "log", ops.Entry{Sequence: 1, Data: []byte("e")})
	})
	return s
}

// changes changes each field of the state: it adds, replaces and deletes entries, and it changes one entry
// two times.
func changes(w ops.Tx) {
	t := w.(tx)
	w.PutObject(ops.Object{Ref: "n", Kind: "snapshot", Text: []byte(`{}`), Targets: []string{"a"}, Collection: "new"})
	w.PutObject(ops.Object{Ref: "m", Kind: "layer", Text: []byte(`{}`), Targets: []string{"n"}, Collection: "new"})
	t.DeleteEdges([]string{"l", "m"})
	t.DeleteObjects([]string{"s", "m"})
	t.DeleteBlobs([]string{"b1"})
	w.PutBlob("b1", []byte("again"))
	w.PutBlob("b2", []byte("two"))
	w.PutDeferred("d1", "n")
	w.ClearDeferred("d2")
	t.DeleteDeferred([]string{"a"})
	w.DeclareGate("col")
	w.DeclareSection("col", "evidence")
	t.DeleteCandidates([]string{"c1"})
	w.PutCandidate(ops.Candidate{ID: "c2"})
	t.DeleteConditionalCandidates([]string{"cc1"})
	t.DeclareRequiredHeads("other", []string{"n2"})
	w.Publish(ops.Publication{Candidate: "c2", Collection: "col", Head: "n"})
	w.Publish(ops.Publication{Candidate: "c3", Collection: "col", Head: "m"})
	w.DeleteContexts([]string{"ctx"})
	w.PutContext("ctx2", ops.ContextRecord{Roots: []string{"n"}})
	t.PutRequired("st3", []string{"r3"}, []string{"q2"})
	t.DeleteRequired([]string{"r1"})
	t.PutTextTokens("b2", []string{"t0000000000000002"})
	t.PutWordTokens("b2", []string{"t0000000000000003"}, false)
	t.PutTable("b2", []string{"c"}, nil)
	t.PutTrust("part", "new")
	t.PutActiveSet("set2", []string{"n"})
	t.PutImport([]string{"n"})
	t.PutRemoval(ops.RemovalRecord{Ref: "s"})
	t.DeleteProducerObject("p", "k")
	t.PutProducerObject("p", "k2", []byte("v2"))
	t.PutProducerRemoval("p", ops.Removal{Key: "y"})
	t.PutProducerEntry("p", "log", ops.Entry{Sequence: 2, Data: []byte("f")})
	t.AdvanceEpoch()
}

// The changes of this test touch each field of the state. A new field without a change here fails.
func TestChangesTouchEachField(t *testing.T) {
	s := filled()
	before := fields(s)
	update(s, changes)
	for name, value := range fields(s) {
		if name != "advance" && value == before[name] {
			t.Errorf("the update did not change the field %s", name)
		}
	}
	if s.epoch.Load() != 1 {
		t.Error("the update did not increment the removal epoch one time")
	}
}

// An update that does not return gives back each field of the state and the removal epoch (STS-MAL-2).
func TestStoppedUpdateRestoresEachField(t *testing.T) {
	for name, stop := range map[string]func(){"panic": func() { panic("stop") }, "exit": runtime.Goexit} {
		t.Run(name, func(t *testing.T) {
			s := filled()
			before, print := fields(s), s.Fingerprint()
			ended := make(chan struct{})
			go func() {
				defer close(ended)
				defer func() { recover() }()
				update(s, func(w ops.Tx) { changes(w); stop() })
			}()
			<-ended
			if after := fields(s); !reflect.DeepEqual(after, before) {
				t.Errorf("the state changed:\n%v\n%v", before, after)
			}
			if s.Fingerprint() != print || s.epoch.Load() != 0 {
				t.Error("the fingerprint or the removal epoch changed")
			}
			update(s, changes) // the lock is free, and the next update starts from the old state
			want := filled()
			update(want, changes)
			if s.Fingerprint() != want.Fingerprint() {
				t.Error("an update after a stopped update gave a different store")
			}
		})
	}
}

// shared returns a store with one object that `size` snapshots refer to.
func shared(size int) *Store {
	s := New()
	update(s, func(w ops.Tx) {
		w.PutObject(ops.Object{Ref: "a", Kind: "source", Text: []byte(`{}`)})
		for i := range size {
			w.PutObject(ops.Object{Ref: fmt.Sprint("s", i), Kind: "snapshot", Text: []byte(`{}`), Targets: []string{"a"}, Collection: "col"})
		}
	})
	return s
}

// One more reference to an object must not copy the set of all references to it.
func TestCostOfAReferenceToASharedObject(t *testing.T) {
	cost := func(size int) uint64 {
		s := shared(size)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		update(s, func(w ops.Tx) {
			for i := range 20 {
				w.PutObject(ops.Object{Ref: fmt.Sprint("n", i), Kind: "source", Text: []byte(`{}`), Targets: []string{"a"}})
			}
			w.(tx).DeleteEdges([]string{"n1", "n2", "n3"})
		})
		runtime.ReadMemStats(&after)
		if got := len(s.st.sources["a"]); got != size+17 {
			t.Errorf("%d references, want %d", got, size+17)
		}
		return after.TotalAlloc - before.TotalAlloc
	}
	// One copy of a set of 2,000 references needs more than 50 KB, and the update has 23 changes.
	if got := cost(2000); got > 256<<10 {
		t.Errorf("the update allocated %d bytes", got)
	}
}

// A stopped update gives back the set of the references, also if it made the set or made it empty.
func TestStoppedUpdateRestoresTheReferences(t *testing.T) {
	s := shared(2)
	before := fields(s)["sources"]
	func() {
		defer func() { recover() }()
		update(s, func(w ops.Tx) {
			w.PutObject(ops.Object{Ref: "n", Kind: "source", Text: []byte(`{}`), Targets: []string{"a", "b"}})
			w.(tx).DeleteEdges([]string{"s0", "s1", "n"})
			w.PutObject(ops.Object{Ref: "m", Kind: "source", Text: []byte(`{}`), Targets: []string{"a"}})
			panic("stop")
		})
	}()
	if after := fields(s)["sources"]; after != before {
		t.Errorf("the references changed:\n%s\n%s", before, after)
	}
}

// The cost of a reference must not increase with the number of the references to the same object.
func BenchmarkReferenceToASharedObject(b *testing.B) {
	for _, size := range []int{1000, 10000, 100000} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			s := shared(size)
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				update(s, func(w ops.Tx) {
					w.PutObject(ops.Object{Ref: fmt.Sprint("n", i), Kind: "source", Text: []byte(`{}`), Targets: []string{"a"}})
				})
			}
		})
	}
}

// The cost of a small update must not increase with the size of the store.
func BenchmarkSmallUpdate(b *testing.B) {
	for _, size := range []int{1000, 10000, 100000} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			s := New()
			update(s, func(w ops.Tx) {
				for i := range size {
					w.PutObject(ops.Object{Ref: fmt.Sprint("o", i), Kind: "source", Text: []byte(`{}`), Targets: []string{fmt.Sprint("t", i)}})
				}
			})
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				update(s, func(w ops.Tx) { w.PutCandidate(ops.Candidate{ID: fmt.Sprint("c", i)}) })
			}
		})
	}
}
