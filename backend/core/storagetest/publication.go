package storagetest

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// field returns the text of a field of an item: the string, or the canonical form of a different value.
func field(i envelope.Item, name string) string {
	for _, m := range i.Fields {
		if m.Key == name {
			if m.Val.Kind == jsontext.String {
				return m.Val.Str
			}
			return string(canon.Canonical(m.Val))
		}
	}
	return "absent"
}

// snapshotOf writes a unit with a parameter and returns a snapshot of the collection with that unit.
func snapshotOf(t *testing.T, f *fixture, collection, parameter string) string {
	t.Helper()
	set := `{` + profile + `,"kind":"binding-set","parameters":{"p":"` + parameter + `"}}`
	unit := `{` + profile + `,"kind":"knowledge-unit","binding_set":"` + revision(t, set) + `"}`
	if got := Summary(f.call("put", Put([]string{set, unit}))); !strings.HasPrefix(got, "ok") {
		t.Fatal(got)
	}
	e := f.call("create_snapshot", `{"collection":"`+collection+`","units":["`+revision(t, unit)+`"]}`)
	if e.Status != "ok" {
		t.Fatal(Summary(e))
	}
	return field(e.Items[0], "ref")
}

// receiptOf writes a receipt and returns its reference.
func receiptOf(t *testing.T, f *fixture) string {
	t.Helper()
	receipt := `{` + profile + `,"kind":"receipt","producer":"p","payload":{"digest":"` + jsontext.Digest([]byte("r")) +
		`","media_type":"text/plain","size":1}}`
	if got := Summary(f.call("put", Put([]string{receipt}, "r"))); !strings.HasPrefix(got, "ok") {
		t.Fatal(got)
	}
	return revision(t, receipt)
}

// candidateOf makes a candidate and returns its identity. An empty `expected` is no head.
func candidateOf(t *testing.T, f *fixture, snapshot, expected string) string {
	t.Helper()
	head := "null"
	if expected != "" {
		head = quote(expected)
	}
	e := f.call("create_candidate", `{"snapshot":"`+snapshot+`","policy":"pol","expected_head":`+head+`}`)
	if e.Status != "ok" {
		t.Fatal(Summary(e))
	}
	return field(e.Items[0], "candidate")
}

func publish(f *fixture, candidate, receipt string) envelope.Envelope {
	return f.call("publish", `{"candidate":"`+candidate+`","receipt":"`+receipt+`"}`)
}

// PUB-CND-3, PUB-HED-3 to PUB-HED-5, PUB-RCP-2 to PUB-RCP-4 and PUB-LOG-2, PUB-LOG-3.
func publication(t *testing.T, f *fixture) {
	decision, calls := ops.Accepted, 0
	during := func() {}
	f.store.Accept("pol", func(_ context.Context, _, _, _ string) ops.Decision {
		calls++
		during()
		return decision
	})
	s1, s2, s3 := snapshotOf(t, f, "c", "1"), snapshotOf(t, f, "c", "2"), snapshotOf(t, f, "c", "3")
	receipt := receiptOf(t, f)

	first := candidateOf(t, f, s1, "")
	want := canon.Revision(jsontext.O(jsontext.M("format", jsontext.S("aavanam-candidate/v1")), jsontext.M("snapshot", jsontext.S(s1)),
		jsontext.M("checks", jsontext.A(nil)), jsontext.M("policy", jsontext.S("pol")), jsontext.M("expected_head", jsontext.Value{})))
	if first != want {
		t.Errorf("the identity of a candidate (PUB-CND-3): %s, not %s", first, want)
	}

	before := f.mem.Fingerprint()
	decision = ops.NoAnswer
	if got := Summary(publish(f, first, receipt)); got != "failed:deadline_exceeded" {
		t.Errorf("a validator with no answer (PUB-RCP-4): %s", got)
	}
	decision = ops.Rejected
	if got := Summary(publish(f, first, receipt)); got != "incompatible:receipt_rejected | incompatible:receipt_rejected" {
		t.Errorf("a validator that does not accept: %s", got)
	}
	if calls != 2 || f.mem.Fingerprint() != before {
		t.Errorf("a publish with no acceptance: %d validator calls, store changed: %v", calls, f.mem.Fingerprint() != before)
	}
	decision = ops.Accepted
	e := publish(f, first, receipt)
	if got := Summary(e); got != "ok | ok" || field(e.Items[0], "disposition") != "published" || field(e.Items[0], "head") != s1 {
		t.Errorf("the first publication: %s %+v", got, e.Items)
	}
	e = publish(f, first, receipt)
	if got := Summary(e); got != "ok | ok" || field(e.Items[0], "disposition") != "already_published" || calls != 3 {
		t.Errorf("a repeat publish (PUB-HED-5): %s %+v, %d validator calls", got, e.Items, calls)
	}

	// A competing publish changes the head while the validator of the second candidate runs. The store
	// keeps no update open in that time (PUB-RCP-3), so the competing call ends, and the second gets
	// `head_moved` with the current head.
	second, third := candidateOf(t, f, s2, s1), candidateOf(t, f, s3, s1)
	during = func() {
		during = func() {}
		if got := Summary(publish(f, third, receipt)); got != "ok | ok" {
			t.Errorf("the competing publish: %s", got)
		}
	}
	e = publish(f, second, receipt)
	if got := Summary(e); got != "incompatible:head_moved | incompatible:head_moved" || field(e.Items[0], "head") != s3 {
		t.Errorf("a head that moved in the validation: %s %+v", got, e.Items)
	}
	e = publish(f, first, receipt)
	if field(e.Items[0], "disposition") != "superseded" || field(e.Items[0], "head") != s3 {
		t.Errorf("a published candidate after a later publication (PUB-HED-4): %+v", e.Items)
	}

	e = f.call("publications", `{"collection":"c"}`)
	if got := Summary(e); got != "ok | ok | ok" {
		t.Fatalf("the publications: %s", got)
	}
	for i, want := range [][4]string{{first, "null", "null", s1}, {third, "null", s1, s3}} {
		item := e.Items[i]
		got := [4]string{field(item, "candidate"), field(item, "activation"), field(item, "previous_head"), field(item, "head")}
		if got != want || field(item, "receipt") != receipt {
			t.Errorf("publication %d (PUB-LOG-2): %v, not %v", i+1, got, want)
		}
	}
	if got := Summary(f.call("publications", `{"collection":"other"}`)); got != "ok" {
		t.Errorf("a collection with no publication: %s", got)
	}
}

// PUB-GAT-3: an open declares a gate while a publish of a different open runs its validator. The atomic
// step applies the gate check again, and the store does not change.
func gateDuringValidation(t *testing.T, f *fixture) {
	snapshot, receipt := snapshotOf(t, f, "g", "1"), receiptOf(t, f)
	f.store.Accept("pol", func(ctx context.Context, _, _, _ string) ops.Decision {
		if err := ops.New(ops.Writer, f.storage, Registry()).Gate(ctx, "g"); err != nil {
			t.Error(err)
		}
		return ops.Accepted
	})
	candidate := candidateOf(t, f, snapshot, "")
	before := f.mem.Fingerprint()
	if got := Summary(publish(f, candidate, receipt)); got != "incompatible:activation_required | incompatible:activation_required" {
		t.Errorf("a gate that starts in the validation: %s", got)
	}
	if f.mem.Fingerprint() != before {
		t.Error("a refused publish changed the store")
	}
	if got := Summary(f.call("publications", `{"collection":"g"}`)); got != "ok" {
		t.Errorf("a refused publish recorded a publication: %s", got)
	}
}

// LIF-GC-5, PUB-HED-3: a `gc_collect` removes the receipt while a publish runs its validator. No retained
// root reaches the receipt of a publication that the store did not record (LIF-GC-2). The atomic step finds
// that the receipt is not in the store, the call runs again, and step 1 gives the result.
func collectDuringValidation(t *testing.T, f *fixture) {
	snapshot, receipt := snapshotOf(t, f, "g", "1"), receiptOf(t, f)
	calls := 0
	f.store.Accept("pol", func(context.Context, string, string, string) ops.Decision {
		calls++
		if e := f.call("gc_collect", `{}`); e.Status != "ok" || len(e.Items) != 1 || field(e.Items[0], "ref") != receipt {
			t.Errorf("gc_collect in the validation: %s", Summary(e))
		}
		return ops.Accepted
	})
	candidate := candidateOf(t, f, snapshot, "")
	if got := Summary(publish(f, candidate, receipt)); got != "not_found:unknown_ref | not_found:unknown_ref" {
		t.Errorf("a publish with a receipt that a gc_collect removed: %s", got)
	}
	if calls != 1 {
		t.Errorf("the validator ran %d times", calls)
	}
	if got := Summary(f.call("publications", `{"collection":"g"}`)); got != "ok" {
		t.Errorf("a refused publish recorded a publication: %s", got)
	}
}

// racing is a storage whose updates run a step of the test first. Thus the step runs after the checks of
// a call and before its update, as an update of a different call can.
type racing struct {
	ops.Storage
	before func()
}

type racingSession struct {
	ops.Session
	before func()
}

// Racing returns the storage with a step that runs before each update.
func Racing(storage ops.Storage, before func()) ops.Storage { return racing{storage, before} }

func (r racing) Session(ctx context.Context) ops.Session {
	return racingSession{r.Storage.Session(ctx), r.before}
}

func (s racingSession) Update(fn func(tx ops.Tx)) {
	s.before()
	s.Session.Update(fn)
}

func (s racingSession) RemovalEpoch() int64 {
	if source, has := s.Session.(ops.RemovalEpoch); has {
		return source.RemovalEpoch()
	}
	return 0
}

func (s racingSession) SeeRemovalEpoch(epoch int64) {
	if carrier, has := s.Session.(ops.RemovalSeen); has {
		carrier.SeeRemovalEpoch(epoch)
	}
}

// REL-RMV-4, LIF-GC-5: a `gc_collect` or a `remove` commits after the checks of a different call and before
// its update. The update does not write, and the call runs again on the content that the store has.
func removalBeforeTheUpdate(t *testing.T, f *fixture) {
	snapshot := snapshotOf(t, f, "g", "1")
	ran := false
	collect := Racing(f.storage, func() {
		if ran {
			return
		}
		ran = true
		if e := f.call("gc_collect", `{}`); e.Status != "ok" || len(e.Items) != 3 {
			t.Errorf("gc_collect before the update: %s", Summary(e))
		}
	})
	e := ops.New(ops.Writer, collect, Registry()).Call(context.Background(), jsontext.S("open_context"), []byte(`{"roots":["`+snapshot+`"]}`))
	if got := Summary(e); !ran || got != "not_found:unknown_ref | not_found:unknown_ref" {
		t.Errorf("open_context on a snapshot that a gc_collect removed before the update: %s", got)
	}
	if e := f.call("put", Put([]string{Source("alpha")}, "alpha")); e.Status != "ok" {
		t.Fatal(Summary(e))
	}
	ran = false
	remove := Racing(f.storage, func() {
		if ran {
			return
		}
		ran = true
		if e := f.call("remove", `{"ref":"`+revision(t, Source("alpha"))+`","reason":"sample request"}`); e.Status != "ok" {
			t.Errorf("remove before the update: %s", Summary(e))
		}
	})
	e = ops.New(ops.Writer, remove, Registry()).Call(context.Background(), jsontext.S("put"), []byte(Put([]string{Source("beta")}, "beta")))
	if got := Summary(e); !ran || got != "ok | ok" {
		t.Errorf("a put after a removal of a different call: %s", got)
	}
}

// REL-RMV-7: in one result, only the reference of a removed object has the reason `removed`. After a `put` adds the
// object again, the reference has no such reason.
func removedReason(t *testing.T, f *fixture) {
	source := Source("alpha")
	removed, unknown := revision(t, source), revision(t, Source("beta"))
	if e := f.call("put", Put([]string{source}, "alpha")); e.Status != "ok" {
		t.Fatal(Summary(e))
	}
	if e := f.call("remove", `{"ref":"`+removed+`","reason":"sample request"}`); e.Status != "ok" {
		t.Fatal(Summary(e))
	}
	code := func(ref string) string {
		e := f.call("open_context", `{"roots":["`+removed+`","`+unknown+`"]}`)
		for _, i := range e.Items {
			for _, r := range i.Reasons {
				if len(r.Refs) == 1 && r.Refs[0] == ref {
					return i.Status + ":" + r.Code
				}
			}
		}
		return Summary(e)
	}
	if got := code(removed); got != "not_found:removed" {
		t.Errorf("the removed object: %s", got)
	}
	if got := code(unknown); got != "not_found:unknown_ref" {
		t.Errorf("an object that the store never had: %s", got)
	}
	if e := f.call("put", Put([]string{source}, "alpha")); e.Status != "ok" {
		t.Fatal(Summary(e))
	}
	if got := code(removed); got == "not_found:removed" {
		t.Errorf("the object after a second put: %s", got)
	}
}

// REL-RMV-9, REL-RMV-11, REL-RMV-13: a `put` adds a removed object again after the checks of an `open_context`
// of a different call and before its update. The item reports the object in `removed` only if the context
// does not have the object as a member.
func putAgainBeforeTheUpdate(t *testing.T, f *fixture) {
	data := "alpha"
	set := `{` + profile + `,"kind":"binding-set","parameters":{"p":"1"}}`
	reading := `{` + profile + `,"kind":"reading","source":"` + revision(t, Source(data)) + `","producer":"p","coverage_profile":"c/c/v1","payload":{"digest":"` +
		jsontext.Digest([]byte(data)) + `","media_type":"text/plain","size":5}}`
	record := `{` + profile + `,"kind":"evidence","subject":"` + revision(t, set) + `","supports":"` + revision(t, reading) + `","origin":"o/o/v1"}`
	relations := `{` + profile + `,"kind":"relation-set","members":["` + revision(t, record) + `"]}`
	if got := Summary(f.call("put", Put([]string{set, Source(data), reading, record, relations}, data))); !strings.HasPrefix(got, "ok") {
		t.Fatal(got)
	}
	made := f.call("create_snapshot", `{"collection":"e","relation_sets":["`+revision(t, relations)+`"]}`)
	if made.Status != "ok" {
		t.Fatal(Summary(made))
	}
	snapshot, removed := field(made.Items[0], "ref"), revision(t, record)
	if e := f.call("remove", `{"ref":"`+removed+`","reason":"sample request"}`); e.Status != "ok" {
		t.Fatal(Summary(e))
	}
	ran := false
	again := Racing(f.storage, func() {
		if ran {
			return
		}
		ran = true
		if e := f.call("put", Put([]string{record})); e.Status != "ok" {
			t.Errorf("put of the removed descriptor before the update: %s", Summary(e))
		}
	})
	opened := ops.New(ops.Writer, again, Registry()).Call(context.Background(), jsontext.S("open_context"), []byte(`{"roots":["`+snapshot+`"]}`))
	if opened.Status != "ok" || !ran {
		t.Fatalf("open_context with a put before its update: %s", Summary(opened))
	}
	reported := field(opened.Items[0], "removed") != "[]"
	support := f.call("evidence", `{"context":"`+opened.Context.Str+`","subject":"`+revision(t, set)+`"}`)
	if support.Status != "ok" {
		t.Fatal(Summary(support))
	}
	if member := len(support.Items) == 1; reported == member {
		t.Errorf("the item reports the object in removed: %v, and the context has the object as a member: %v", reported, member)
	}
}

// A gate declaration of a different open waits for an update that has the lock of the collection, as the
// atomic step of a `publish` has (PUB-GAT-3, PUB-HED-3 step 5). Thus no declaration ends between the gate
// check of that step and its commit.
func gateWaits(t *testing.T, f *fixture) {
	locked, release, declared := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		f.storage.Session(context.Background()).Update(func(tx ops.Tx) {
			tx.LockCollections([]string{"g"})
			if tx.Gated("g") {
				t.Error("the collection has a gate before the declaration")
			}
			close(locked)
			<-release
		})
	}()
	<-locked
	go func() { declared <- ops.New(ops.Writer, f.storage, Registry()).Gate(context.Background(), "g") }()
	early := false
	select {
	case err := <-declared:
		early = true
		t.Errorf("the declaration did not wait for the update that has the collection lock: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	wg.Wait()
	if !early {
		select {
		case err := <-declared:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the declaration did not end after the update")
		}
	}
	if !f.storage.Session(context.Background()).Gated("g") {
		t.Error("the store does not have the declaration")
	}
}

// Two calls publish two candidates with one expected head at the same time. One call publishes its
// candidate, and the other gets `head_moved` (PUB-HED-3 step 5, PUB-RCP-3).
func concurrentPublish(t *testing.T, f *fixture) {
	f.store.Accept("pol", func(context.Context, string, string, string) ops.Decision { return ops.Accepted })
	receipt := receiptOf(t, f)
	candidates := []string{candidateOf(t, f, snapshotOf(t, f, "c", "1"), ""), candidateOf(t, f, snapshotOf(t, f, "c", "2"), "")}
	got := together(len(candidates), func(n int) string { return Summary(publish(f, candidates[n], receipt)) })
	if got["ok | ok"] != 1 || got["incompatible:head_moved | incompatible:head_moved"] != 1 {
		t.Errorf("two publications with one expected head: %v", got)
	}
	if e := f.call("publications", `{"collection":"c"}`); len(e.Items) != 1 {
		t.Errorf("the store recorded %d publications", len(e.Items))
	}
}

// together runs fn in n calls at the same time and counts each result.
func together(n int, fn func(n int) string) map[string]int {
	var wg sync.WaitGroup
	var mu sync.Mutex
	out := map[string]int{}
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			result := fn(i)
			mu.Lock()
			out[result]++
			mu.Unlock()
		}(i)
	}
	close(start)
	wg.Wait()
	return out
}

// PRD-OBJ-1 to PRD-OBJ-4, PRD-LOG-1 to PRD-LOG-3 and PRD-RMV-1 to PRD-RMV-4, with the store clock.
func producer(t *testing.T, f *fixture) {
	f.store.Clock = func() time.Time { return time.Date(2026, 3, 4, 1, 6, 7, 999, time.FixedZone("east", 5*3600)) }
	data := func(text string) string { return quote(ops.B64([]byte(text))) }
	steps := []struct{ operation, request, want, name, value string }{
		{"producer_put", `{"producer":"p","key":"k","data":` + data("one") + `}`, "ok | ok", "size", "3"},
		{"producer_put", `{"producer":"p","key":"k","data":` + data("one") + `}`, "ok | ok", "size", "3"},
		{"producer_put", `{"producer":"p","key":"k","data":` + data("two") + `}`, "incompatible:producer_key_conflict", "", ""},
		{"producer_get", `{"producer":"p","key":"k"}`, "ok | ok", "data", ops.B64([]byte("one"))},
		{"producer_get", `{"producer":"q","key":"k"}`, "not_found:unknown_producer_key", "", ""},
		{"producer_forget", `{"producer":"p","key":"k","reason":"a request"}`, "ok | ok", "time", "2026-03-03T20:06:07Z"},
		{"producer_forget", `{"producer":"p","key":"k","reason":"a request"}`, "not_found:producer_removed", "", ""},
		{"producer_get", `{"producer":"p","key":"k"}`, "not_found:producer_removed", "", ""},
		{"producer_put", `{"producer":"p","key":"k","data":` + data("two") + `}`, "ok | ok", "size", "3"},
		{"producer_forget", `{"producer":"p","key":"k","reason":"again"}`, "ok | ok", "sequence", "2"},
		{"producer_removals", `{"producer":"p"}`, "ok | ok | ok", "reason", "a request"},
		{"producer_removals", `{"producer":"q"}`, "ok", "", ""},
		{"producer_append", `{"producer":"p","log":["a","b"],"sequence":2,"entry":` + data("e") + `}`, "incompatible:log_moved", "", ""},
		{"producer_append", `{"producer":"p","log":["a","b"],"sequence":1,"entry":` + data("e") + `}`, "ok | ok", "sequence", "1"},
		{"producer_append", `{"producer":"p","log":["a","b"],"sequence":1,"entry":` + data("e") + `}`, "incompatible:log_moved", "", ""},
		{"producer_append", `{"producer":"p","log":["a","b"],"sequence":2,"entry":` + data("") + `}`, "ok | ok", "sequence", "2"},
		{"producer_append", `{"producer":"p","log":["a,b"],"sequence":1,"entry":` + data("x") + `}`, "ok | ok", "sequence", "1"},
		{"producer_append", `{"producer":"p","log":["a"],"sequence":1,"entry":` + data("y") + `}`, "ok | ok", "sequence", "1"},
		{"producer_read", `{"producer":"p","log":["a","b"]}`, "ok | ok | ok", "entry", ops.B64([]byte("e"))},
		{"producer_read", `{"producer":"p","log":["b","a"]}`, "ok", "", ""},
	}
	for i, step := range steps {
		e := f.call(step.operation, step.request)
		if got := Summary(e); got != step.want {
			t.Errorf("step %d, %s %s: %s, not %s", i+1, step.operation, step.request, got, step.want)
		} else if step.name != "" && field(e.Items[0], step.name) != step.value {
			t.Errorf("step %d, %s: the field %s is %s, not %s", i+1, step.operation, step.name, field(e.Items[0], step.name), step.value)
		}
	}
}

// Two writers of one producer at the same time: only one adds a sequence number (PRD-LOG-2), only one
// adds an object of a key (PRD-OBJ-2), and only one removes it (PRD-RMV-1). No call gives a storage fault.
func concurrentProducer(t *testing.T, f *fixture) {
	const writers = 6
	for round := 1; round <= 3; round++ {
		got := together(writers, func(int) string {
			return Summary(f.call("producer_append", `{"producer":"p","log":["l"],"sequence":`+jsontext.ESNumber(float64(round))+`,"entry":"ZQ=="}`))
		})
		if got["ok | ok"] != 1 || got["incompatible:log_moved"] != writers-1 {
			t.Errorf("appends of sequence %d at the same time: %v", round, got)
		}
	}
	got := together(writers, func(n int) string {
		return Summary(f.call("producer_put", `{"producer":"p","key":"k","data":`+quote(ops.B64([]byte{byte(n)}))+`}`))
	})
	if got["ok | ok"] != 1 || got["incompatible:producer_key_conflict"] != writers-1 {
		t.Errorf("puts of one key with different bytes at the same time: %v", got)
	}
	got = together(writers, func(int) string {
		return Summary(f.call("producer_forget", `{"producer":"p","key":"k","reason":"r"}`))
	})
	if got["ok | ok"] != 1 || got["not_found:producer_removed"] != writers-1 {
		t.Errorf("removals of one key at the same time: %v", got)
	}
	if e := f.call("producer_removals", `{"producer":"p"}`); len(e.Items) != 1 || field(e.Items[0], "sequence") != "1" {
		t.Errorf("the removal records: %+v", e.Items)
	}
}
