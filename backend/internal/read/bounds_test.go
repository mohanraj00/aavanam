package read

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/check"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/internal/write"
)

type object = map[string]any

// metered is a storage with SelectiveReader. It records the length of the longest list of a read, and the
// descriptors that a call reads.
type metered struct {
	ops.Storage
	longest *int
	objects map[string]int
	hidden  map[string]bool // the digests of the bytes that the storage does not give
}

type meteredSession struct {
	ops.Session
	metered
}

func (s metered) Session(ctx context.Context) ops.Session {
	return meteredSession{s.Storage.Session(ctx), s}
}

func (s meteredSession) Object(ref string) (string, []byte, bool) {
	s.objects[ref]++
	return s.Session.Object(ref)
}

func (s meteredSession) Blob(digest string) ([]byte, bool) {
	if s.hidden[digest] {
		return nil, false
	}
	return s.Session.Blob(digest)
}

func (s meteredSession) MembersOf(id string, refs []string) map[string]bool {
	*s.longest = max(*s.longest, len(refs))
	out := map[string]bool{}
	for _, ref := range refs {
		if s.IsMember(id, ref) {
			out[ref] = true
		}
	}
	return out
}

func (s meteredSession) SourcesOf(kind string, refs []string) map[string][]string {
	*s.longest = max(*s.longest, len(refs))
	out := map[string][]string{}
	for _, ref := range refs {
		for _, source := range s.Sources(ref) {
			if found, _, ok := s.Session.Object(source); ok && found == kind {
				out[ref] = append(out[ref], source)
			}
		}
	}
	return out
}

// bench is a store with the content of a test.
type bench struct {
	t testing.TB
	metered
	store *ops.Store
}

func newBench(t testing.TB) *bench {
	b := &bench{t: t, metered: metered{memstore.New(), new(int), map[string]int{}, map[string]bool{}}}
	b.open()
	return b
}

// open makes a new store on the storage, with no parsed descriptor and no cached bytes.
func (b *bench) open() {
	registry := ops.NewRegistry()
	Register(registry)
	write.Register(registry)
	b.store = ops.New(ops.Writer, b.metered, registry)
	b.store.Profiles = kinds.Profiles{kinds.IndexProfile: true}
}

func (b *bench) call(operation string, request object) envelope.Envelope {
	text, err := json.Marshal(request)
	if err != nil {
		b.t.Fatal(err)
	}
	return b.store.Call(context.Background(), jsontext.S(operation), text)
}

// put writes descriptors with their bytes and returns their revisions.
func (b *bench) put(payloads [][]byte, descriptors ...object) []string {
	b.t.Helper()
	var texts []string
	for _, d := range descriptors {
		d["descriptor_profile"] = "aavanam/base/v1"
		text, err := json.Marshal(d)
		if err != nil {
			b.t.Fatal(err)
		}
		texts = append(texts, string(text))
	}
	data := object{}
	for _, p := range payloads {
		data[jsontext.Digest(p)] = ops.B64(p)
	}
	e := b.call("put", object{"descriptors": texts, "payloads": data})
	if e.Status != "ok" {
		b.t.Fatalf("put: %.2000s", e.JSON())
	}
	var refs []string
	for _, i := range e.Items {
		refs = append(refs, i.Fields[0].Val.Str)
	}
	return refs
}

func (b *bench) context(roots ...string) string {
	b.t.Helper()
	e := b.call("open_context", object{"roots": roots})
	if e.Status != "ok" {
		b.t.Fatalf("open_context: %s", e.JSON())
	}
	return e.Context.Str
}

// vectorIndex writes the units `unit-0000`, `unit-0001` and so on, with one vector and one tag for each, and their
// index. It returns the snapshot and the index.
func (b *bench) vectorIndex(count int, vector func(n int) []int8) (snapshot, index string) {
	b.t.Helper()
	set := b.put(nil, object{"kind": "binding-set"})[0]
	var units, overlays []object
	for n := range count {
		units = append(units, object{"kind": "knowledge-unit", "logical_id": fmt.Sprintf("unit-%04d", n), "binding_set": set})
	}
	refs := b.put(nil, units...)
	records := map[string][]byte{}
	for n, ref := range refs {
		overlays = append(overlays, object{"kind": "overlay", "subject": ref, "origin": "o", "values": object{"tag": "red"}})
		key, _ := hex.DecodeString(strings.TrimPrefix(ref, "sha256:"))
		for _, x := range vector(n) {
			key = append(key, byte(x))
		}
		records[ref] = key
	}
	overlaySet := b.put(nil, object{"kind": "overlay-set", "members": b.put(nil, overlays...)})
	slices.Sort(refs)
	var data []byte
	for _, ref := range refs {
		data = append(data, records[ref]...)
	}
	snapshot = b.put(nil, object{"kind": "snapshot", "collection": "c", "units": refs, "overlay_sets": overlaySet})[0]
	index = b.put([][]byte{data}, object{"kind": "retrieval-index", "snapshot": snapshot, "method": kinds.SuppliedVectors,
		"parameters": object{"model": object{"name": "sample", "digest": "m1"}, "dimensions": len(vector(0)), "element": "int8", "similarity": "dot"},
		"vectors":    object{"digest": jsontext.Digest(data), "media_type": "application/octet-stream", "size": len(data)}})[0]
	return snapshot, index
}

// rows returns the status of an envelope, and the logical ID and the score of each item.
func rows(e envelope.Envelope) string {
	out := []string{e.Status}
	for _, i := range e.Items {
		if i.Status != "ok" {
			out = append(out, i.Reasons[0].Code+" "+i.Reasons[0].Refs[0])
			continue
		}
		row := map[string]jsontext.Value{}
		for _, f := range i.Fields {
			row[f.Key] = f.Val
		}
		out = append(out, fmt.Sprintf("%s %v", row["logical_id"].Str, row["score"].Num))
	}
	return strings.Join(out, ", ")
}

// A search reads the candidates in blocks of 1024 items or fewer. This is also true if all the items have one score,
// if `offset` is large, and if there is no `limit`. The expected items come from IDX-SRC-6: the vector of unit n is
// n/100 and n%100, so its score is n for the query 100, 1, and 0 for the query 0, 0.
func TestSearchReadsBlocks(t *testing.T) {
	b := newBench(t)
	_, index := b.vectorIndex(3000, func(n int) []int8 { return []int8{int8(n / 100), int8(n % 100)} })
	id := b.context(index)
	red, none := object{"equals": object{"tag": "red"}}, object{"equals": object{"tag": "blue"}}
	zero, rising := []int{0, 0}, []int{100, 1}
	first := "partial" // the 64 highest scores: the first block has no more items than the window
	for n := 2999; n > 2999-64; n-- {
		first += fmt.Sprintf(", unit-%d %d", n, n)
	}
	for _, c := range []struct {
		name    string
		request object
		want    string
	}{
		{"one score", object{"vector": zero, "limit": 1}, "partial, unit-0000 0"},
		{"one score and a filter", object{"vector": zero, "limit": 2, "filter": red}, "partial, unit-0000 0, unit-0001 0"},
		{"one score and an offset", object{"vector": zero, "limit": 1, "offset": 2500}, "partial, unit-2500 0"},
		{"one score and the last item", object{"vector": zero, "limit": 1, "offset": 2999}, "ok, unit-2999 0"},
		{"different scores and an offset", object{"vector": rising, "limit": 2, "offset": 2000}, "partial, unit-0999 999, unit-0998 998"},
		{"a window of one block", object{"vector": rising, "limit": 64}, first},
		{"a filter that refuses each item", object{"vector": rising, "filter": none}, "ok"},
		{"the largest limit", object{"vector": rising, "offset": 2999, "limit": 1<<53 - 1}, "ok, unit-0000 0"},
		{"the largest offset", object{"vector": rising, "offset": 1<<53 - 1, "limit": 1<<53 - 1}, "ok"},
	} {
		c.request["context"], c.request["index"], c.request["model"] = id, index, "m1"
		*b.longest = 0
		if got := rows(b.call("semantic_search", c.request)); got != c.want {
			t.Errorf("%s: %.300s, not %s", c.name, got, c.want)
		}
		if *b.longest > 1024 {
			t.Errorf("%s: a read of %d items, not 1024 or fewer", c.name, *b.longest)
		}
	}
}

// direct returns a search of a synthetic index of one dimension with the query 1, and the payload of its bytes.
// The search has no read context, so it cannot read a candidate.
func direct(ctx context.Context, t *testing.T, count int, request string, hidden bool, cut int) (*search, check.Payload) {
	units := make([]jsontext.Value, count)
	var data []byte
	for n := range units {
		var key [sha256.Size]byte
		binary.BigEndian.PutUint32(key[:], uint32(n))
		units[n] = jsontext.S("sha256:" + hex.EncodeToString(key[:]))
		data = append(append(data, key[:]...), byte(n*37))
	}
	data = data[:len(data)-cut]
	payload := check.Payload{Digest: jsontext.Digest(data), Size: int64(len(data))}
	value, err := jsontext.Parse([]byte(request), jsontext.Strict)
	if err != nil {
		t.Fatal(err)
	}
	storage := fixed{digest: payload.Digest, data: data, hidden: hidden}
	return &search{c: &ops.Call{Ctx: ctx, Store: ops.New(ops.Writer, nil, ops.NewRegistry()), S: storage, Request: value},
		units: units, dimensions: 1}, payload
}

// fixed is a session with the bytes of one digest.
type fixed struct {
	ops.Session
	digest string
	data   []byte
	hidden bool
}

func (f fixed) Blob(digest string) ([]byte, bool) { return f.data, digest == f.digest && !f.hidden }

// A search reserves the memory of the scores only if it needs the scores: the store has the bytes, their size agrees
// with the number of the items, and an item can be in the window (IDX-SRC-9 steps 6 and 7). The scores of 262144
// items need 2 MiB. Without them, the search needs less than 1 MiB.
func TestSearchReservesNoUnusedScores(t *testing.T) {
	const count = 1 << 18
	for _, c := range []struct {
		name, request string
		hidden        bool
		cut           int
		want          string
	}{
		{"absent bytes", `{"vector":[1]}`, true, 0, "payload_missing"},
		{"bytes of a different number of items", `{"vector":[1]}`, false, 33, "payload_form"},
		{"an offset after the last item", `{"vector":[1],"offset":262144,"limit":1}`, false, 0, ""},
	} {
		s, payload := direct(context.Background(), t, count, c.request, c.hidden, c.cut)
		got := ""
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		func() {
			defer func() {
				if p := recover(); p != nil {
					got = p.(*envelope.Failure).Reasons[0].Code
				}
			}()
			s.vectors(payload)
		}()
		runtime.ReadMemStats(&after)
		if size := after.TotalAlloc - before.TotalAlloc; got != c.want || size >= 1<<20 {
			t.Errorf("%s: the result %q, not %q, with %d bytes of memory", c.name, got, c.want, size)
		}
	}
}

// The sort of the scores checks the context. The scan of 65536 items of 33 bytes has 3 checks. The sort makes 65535
// comparisons or more, so it has 10 checks or more before the search reads a candidate.
func TestScoreSortChecksTheContext(t *testing.T) {
	ctx := &ending{Context: context.Background(), last: 1 << 30}
	s, payload := direct(ctx, t, 1<<16, `{"vector":[1],"limit":1}`, false, 0)
	s.c.Vectors(payload, func([]byte) {}) // the bytes are in the cache
	ctx.checks, ctx.last = 0, 13
	var got any
	func() {
		defer func() { got = recover() }()
		s.vectors(payload)
	}()
	if fault, ok := got.(*ops.Fault); !ok || !errors.Is(fault.Err, context.DeadlineExceeded) || ctx.checks != 13 {
		t.Errorf("the sort did not stop at check 13: %d checks, then %v", ctx.checks, got)
	}
}

// A query that does not agree with the index gives its reason with no read of the snapshot, which has the list of the
// items (IDX-SRC-9 step 5). The stale check needs the snapshot only for a different snapshot root (IDX-STL-1).
func TestMismatchReadsNoSnapshot(t *testing.T) {
	b := newBench(t)
	snapshot, index := b.vectorIndex(3, func(n int) []int8 { return []int8{1, 2} })
	set := b.put(nil, object{"kind": "binding-set"})[0]
	newer := b.put(nil, object{"kind": "snapshot", "collection": "c", "units": b.put(nil, object{"kind": "knowledge-unit", "logical_id": "new", "binding_set": set})})[0]
	for _, c := range []struct {
		name  string
		roots []string
		query object
		want  string
		read  bool
	}{
		{"a different model", []string{index}, object{"vector": []int{1, 1}, "model": "m2"}, "index_query_mismatch", false},
		{"different dimensions", []string{index}, object{"vector": []int{1}, "model": "m1"}, "index_query_mismatch", false},
		{"a different method", []string{index}, object{"query": "maps"}, "index_query_mismatch", false},
		{"a stale index and a different model", []string{index, newer}, object{"vector": []int{1, 1}, "model": "m2"}, "index_stale", true},
	} {
		c.query["context"], c.query["index"] = b.context(c.roots...), index
		b.open()
		b.call("coverage", object{"context": c.query["context"], "subject": index}) // the check of the context reads each descriptor (CTX-CHK-3)
		b.store.Forget([]string{snapshot})
		clear(b.objects)
		e := b.call("semantic_search", c.query)
		if e.Status != "incompatible" || e.Reasons[0].Code != c.want || (b.objects[snapshot] > 0) != c.read {
			t.Errorf("%s: %d reads of the snapshot, %s", c.name, b.objects[snapshot], e.JSON())
		}
	}
}

// A search past its deadline gives `deadline_exceeded` also if the index has no items (NET-LIM-2).
func TestEmptyIndexStopsAtTheDeadline(t *testing.T) {
	b := newBench(t)
	snapshot := b.put(nil, object{"kind": "snapshot", "collection": "c", "units": []string{}})[0]
	index := b.put([][]byte{{}}, object{"kind": "retrieval-index", "snapshot": snapshot, "method": kinds.SuppliedVectors,
		"parameters": object{"model": object{"name": "sample", "digest": "m1"}, "dimensions": 1, "element": "int8", "similarity": "dot"},
		"vectors":    object{"digest": jsontext.Digest(nil), "media_type": "application/octet-stream", "size": 0}})[0]
	request := []byte(`{"context":"` + b.context(index) + `","index":"` + index + `","vector":[1],"model":"m1"}`)
	if e := b.store.Call(context.Background(), jsontext.S("semantic_search"), request); e.Status != "ok" || len(e.Items) != 0 {
		t.Errorf("a search before the deadline: %s", e.JSON())
	}
	e := b.store.Call(&ending{Context: context.Background(), last: 1}, jsontext.S("semantic_search"), request)
	if e.Status != "failed" || e.Reasons[0].Code != "deadline_exceeded" {
		t.Errorf("a search past the deadline: %s", e.JSON())
	}
}

// A search with a filter gives `deadline_exceeded` and no items at each of its checks. The filter step has one check or
// more for each of the 20 candidates, and so has the step before it.
func TestFilteredSearchStopsAtTheDeadline(t *testing.T) {
	b := newBench(t)
	_, index := b.vectorIndex(20, func(n int) []int8 { return []int8{int8(n)} })
	request := []byte(`{"context":"` + b.context(index) + `","index":"` + index + `","vector":[1],"model":"m1","limit":1,"filter":{"equals":{"tag":"red"}}}`)
	stops := 0
	for {
		ctx := &ending{Context: context.Background(), last: stops + 1}
		e := b.store.Call(ctx, jsontext.S("semantic_search"), request)
		if ctx.checks < ctx.last {
			if got := rows(e); got != "partial, unit-0019 19" {
				t.Errorf("the search before the deadline: %s", got)
			}
			break
		}
		stops++
		if e.Status != "failed" || e.Reasons[0].Code != "deadline_exceeded" || len(e.Items) != 0 || ctx.checks != ctx.last {
			t.Fatalf("a stop at check %d of %d: %s", ctx.last, ctx.checks, e.JSON())
		}
	}
	if stops < 40 {
		t.Errorf("a search has %d checks, not 40 or more", stops)
	}
}
