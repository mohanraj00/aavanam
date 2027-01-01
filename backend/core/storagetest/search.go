package storagetest

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/check"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/internal/filter"
	"github.com/mohanraj00/aavanam/backend/internal/read"
)

// searchProfiles has the profiles of a store with layers and retrieval indexes (IDX-LAY-1).
var searchProfiles = kinds.Profiles{kinds.LayerProfile: true, kinds.IndexProfile: true}

// object is a descriptor or a request of a test.
type object = map[string]any

// writeObject puts one descriptor with its bytes and returns its revision.
func writeObject(t *testing.T, store *ops.Store, desc object, payloads ...[]byte) string {
	t.Helper()
	desc["descriptor_profile"] = "aavanam/base/v1"
	text, err := json.Marshal(desc)
	if err != nil {
		t.Fatal(err)
	}
	var data []string
	for _, p := range payloads {
		data = append(data, string(p))
	}
	e := store.Call(context.Background(), jsontext.S("put"), []byte(Put([]string{string(text)}, data...)))
	if e.Status != "ok" {
		t.Fatalf("put %s: %s", text, e.JSON())
	}
	return e.Items[0].Fields[0].Val.Str
}

func callObject(t *testing.T, store *ops.Store, operation string, request object) envelope.Envelope {
	t.Helper()
	text, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	return store.Call(context.Background(), jsontext.S(operation), text)
}

// records returns the bytes of `vectors` for the vector of each unit (IDX-VEC-3).
func records(vectors map[string][]int8) []byte {
	units := make([]string, 0, len(vectors))
	for unit := range vectors {
		units = append(units, unit)
	}
	sort.Strings(units)
	var out []byte
	for _, unit := range units {
		key, _ := hex.DecodeString(strings.TrimPrefix(unit, "sha256:"))
		out = append(out, key...)
		for _, x := range vectors[unit] {
			out = append(out, byte(x))
		}
	}
	return out
}

// vectorIndex returns the descriptor of an index of the method `aavanam/supplied-vectors/v1`.
func vectorIndex(snapshot, model string, dimensions int, data []byte) object {
	return object{"kind": "retrieval-index", "snapshot": snapshot, "method": kinds.SuppliedVectors,
		"parameters": object{"model": object{"name": "sample", "digest": model}, "dimensions": dimensions, "element": "int8", "similarity": "dot"},
		"vectors":    object{"digest": jsontext.Digest(data), "media_type": "application/octet-stream", "size": len(data)}}
}

// SearchContent is the content of SearchPaths in a writer store.
type SearchContent struct {
	Snapshot, Layer, Index string
	dimensions             int
}

// PutSearchContent writes units, overlays, a layer and an index for SearchPaths. The vectors have small values, so
// many units have the same score. Some units have no logical ID. The overlays of a unit can match a filter, not
// match it, or give a failed check. The layer replaces some units, and it adds overlays to other units.
func PutSearchContent(t *testing.T, writer *ops.Store, random *rand.Rand) SearchContent {
	const count, dimensions = 90, 3
	writer.Profiles = searchProfiles
	set := func(n int) string {
		return writeObject(t, writer, object{"kind": "binding-set", "parameters": object{"n": n}})
	}
	overlay := func(subject, origin string, tag any) string {
		return writeObject(t, writer, object{"kind": "overlay", "subject": subject, "origin": origin, "values": object{"tag": tag}})
	}
	vectors := map[string][]int8{}
	var units, overlays, replacing, added, marks []string
	for n, id := range random.Perm(count) {
		desc := object{"kind": "knowledge-unit", "binding_set": set(n)}
		if n%3 != 0 {
			desc["logical_id"] = fmt.Sprintf("unit-%02d", id)
		}
		unit := writeObject(t, writer, desc)
		units = append(units, unit)
		vector := make([]int8, dimensions)
		for i := range vector {
			vector[i] = int8(random.IntN(3) - 1)
		}
		vectors[unit] = vector
		tag := []string{"red", "blue"}[random.IntN(2)]
		switch random.IntN(8) {
		case 0: // no_metadata
		case 1: // overlay_conflict
			overlays = append(overlays, overlay(unit, "first", "red"), overlay(unit, "second", "blue"))
		case 2: // missing_value
			overlays = append(overlays, overlay(unit, "first", nil))
		default:
			overlays = append(overlays, overlay(unit, "first", tag))
		}
		switch {
		case n%9 == 1:
			desc["binding_set"] = set(count + n)
			replacing = append(replacing, writeObject(t, writer, desc))
		case n%9 == 2:
			added = append(added, overlay(unit, "layer", tag))
		case n%9 == 3:
			marks = append(marks, overlay(unit, "mark", "red"))
		}
	}
	// The layer replaces the set of the marks. The marks are then not members, and their subjects stay members (LYR-PRE-2).
	overlaySet := func(members, marks []string) []string {
		return []string{writeObject(t, writer, object{"kind": "overlay-set", "members": members}),
			writeObject(t, writer, object{"kind": "overlay-set", "logical_id": "marks", "members": marks})}
	}
	e := callObject(t, writer, "create_snapshot", object{"collection": "c", "units": units, "overlay_sets": overlaySet(overlays, marks)})
	if e.Status != "ok" {
		t.Fatalf("create_snapshot: %s", e.JSON())
	}
	c := SearchContent{Snapshot: e.Items[0].Fields[0].Val.Str, dimensions: dimensions}
	c.Layer = writeObject(t, writer, object{"kind": "layer", "base": "c", "scope": "north", "units": replacing, "overlay_sets": overlaySet(added, added[:1])})
	data := records(vectors)
	c.Index = writeObject(t, writer, vectorIndex(c.Snapshot, "m1", dimensions, data), data)
	return c
}

// fullScan is `semantic_search` for the method `aavanam/supplied-vectors/v1` with no short path: it reads each item,
// makes the complete list of IDX-SRC-6, and then takes the window of the request. It has no check of IDX-SRC-9.
func fullScan(c *ops.Call) envelope.Envelope {
	get := func(v jsontext.Value, name string) jsontext.Value {
		out, _ := v.Get(name)
		return out
	}
	rc := c.Context()
	index := get(c.Request, "index").Str
	desc, _ := c.Descriptor(index)
	snapshot := get(desc, "snapshot")
	base, _ := c.Descriptor(snapshot.Str)
	payload, _ := check.PayloadOf(desc, "vectors")
	data, _ := c.Blob(payload.Digest, index)
	query := get(c.Request, "vector").Arr
	step := 32 + len(query)
	type candidate struct {
		score int
		id    *string
		ref   string
	}
	var found []candidate
	for n, unit := range get(base, "units").Arr {
		if !rc.Has(unit.Str) {
			continue
		}
		x := candidate{ref: unit.Str}
		for i, q := range query {
			x.score += int(q.Num) * int(int8(data[n*step+32+i]))
		}
		unitDesc, _ := c.Descriptor(unit.Str)
		if id, has := unitDesc.Get("logical_id"); has {
			x.id = &id.Str
		}
		found = append(found, x)
	}
	sort.Slice(found, func(i, j int) bool {
		a, b := found[i], found[j]
		if a.score != b.score {
			return a.score > b.score
		}
		if a.id != nil && b.id != nil && *a.id != *b.id {
			return *a.id < *b.id
		}
		if (a.id == nil) != (b.id == nil) {
			return a.id != nil
		}
		return a.ref < b.ref
	})
	items, refs := []envelope.Item{}, []string{}
	for _, x := range found {
		id := jsontext.Value{}
		if x.id != nil {
			id = jsontext.S(*x.id)
		}
		refs = append(refs, x.ref)
		items = append(items, envelope.OK(jsontext.M("ref", jsontext.S(x.ref)), jsontext.M("kind", jsontext.S("knowledge-unit")),
			jsontext.M("logical_id", id), jsontext.M("snapshot", snapshot), jsontext.M("index", jsontext.S(index)),
			jsontext.M("score", jsontext.N(float64(x.score)))))
	}
	if flt, has := c.Request.Get("filter"); has {
		kept := []envelope.Item{}
		for n, o := range filter.Filtered(c, flt, refs, rc.Members()) {
			if o.Failed.Code != "" {
				kept = append(kept, o.Failed.Item(o.Ref))
			} else if o.Match {
				kept = append(kept, items[n])
			}
		}
		items = kept
	}
	window, bounded := read.Page(c, items)
	if bounded {
		return c.Bounded(window).WithContext(rc.ID)
	}
	return c.Result(window).WithContext(rc.ID)
}

// single is a storage with no optional part, so each read is a read of one object. It records the descriptors that a
// call reads.
type single struct {
	ops.Storage
	read map[string]bool
}

type singleSession struct {
	ops.Session
	read map[string]bool
}

func (s single) Session(ctx context.Context) ops.Session {
	return singleSession{s.Storage.Session(ctx), s.read}
}

func (s singleSession) Object(ref string) (string, []byte, bool) {
	s.read[ref] = true
	return s.Session.Object(ref)
}

// SearchPaths compares `semantic_search` with a full scan for random requests, in a read context with the index as a
// root and in a layered context (IDX-SRC-4 to IDX-SRC-6, IDX-SRC-10, IDX-LAY-4). The store has the content of
// PutSearchContent.
func SearchPaths(t *testing.T, store *ops.Store, content SearchContent, random *rand.Rand) {
	store.Profiles = searchProfiles
	registry := ops.NewRegistry()
	registry.Handle("semantic_search", fullScan)
	full := ops.New(store.Role, store.Storage, registry)
	plain := ops.New(store.Role, single{store.Storage, map[string]bool{}}, Registry())
	full.Profiles, plain.Profiles = searchProfiles, searchProfiles
	var contexts []string
	for _, request := range []object{{"roots": []string{content.Index}},
		{"roots": []string{content.Snapshot}, "layer": object{"ref": content.Layer, "scope": "north"}, "indexes": []string{content.Index}}} {
		e := callObject(t, store, "open_context", request)
		if e.Status != "ok" {
			t.Fatalf("open_context: %s", e.JSON())
		}
		contexts = append(contexts, e.Context.Str)
	}
	overlaySources(t, store, content, contexts)
	seen := map[string]int{}
	for n := 0; n < 400; n++ {
		vector := make([]int, content.dimensions)
		for i := range vector {
			vector[i] = random.IntN(5) - 2
		}
		request := object{"context": contexts[n%2], "index": content.Index, "vector": vector, "model": "m1"}
		if random.IntN(4) > 0 {
			request["limit"] = 1 + random.IntN([]int{4, 100}[random.IntN(2)])
		}
		if random.IntN(2) > 0 {
			request["offset"] = random.IntN([]int{4, 100}[random.IntN(2)])
		}
		switch random.IntN(5) {
		case 0, 1:
			request["filter"] = object{"equals": object{"tag": []string{"red", "blue"}[random.IntN(2)]}}
		case 2:
			request["filter"] = object{"equals": object{"tag": "no unit has this tag"}}
		case 3:
			request["filter"] = object{"contains_any": object{"tag": []string{"red", "blue"}}}
		}
		want := callObject(t, full, "semantic_search", request)
		for name, s := range map[string]*ops.Store{"the storage": store, "a storage with no optional part": plain} {
			if got := callObject(t, s, "semantic_search", request); string(got.JSON()) != string(want.JSON()) {
				t.Fatalf("%s, request %v:\n got  %s\n want %s", name, request, got.JSON(), want.JSON())
			}
		}
		seen[want.Status]++
		for _, i := range want.Items {
			for _, r := range i.Reasons {
				seen[r.Code]++
			}
		}
	}
	for _, outcome := range []string{"ok", "partial", "failed", "no_metadata", "overlay_conflict", "missing_value"} {
		if seen[outcome] == 0 {
			t.Errorf("no request gave %s: %v", outcome, seen)
		}
	}
}

// overlaySources compares the overlays that a context gives for each base unit with a check of each overlay of the full
// store. The layer of the second context replaces an overlay set of the base, and the overlays of that set are then not
// members.
func overlaySources(t *testing.T, store *ops.Store, content SearchContent, contexts []string) {
	t.Helper()
	outside := 0
	registry := ops.NewRegistry()
	registry.Handle("semantic_search", func(c *ops.Call) envelope.Envelope {
		rc := c.Context()
		base, _ := c.Descriptor(content.Snapshot)
		list, _ := base.Get("units")
		units := ops.Strings(list)
		want := map[string][]string{}
		for ref, sources := range c.SourcesOf("overlay", units) {
			for _, source := range sources {
				if rc.Has(source) {
					want[ref] = append(want[ref], source)
				} else {
					outside++
				}
			}
		}
		if got := rc.SourcesOf("overlay", units); !reflect.DeepEqual(got, want) {
			t.Errorf("the overlays in the context %s: got %v, want %v", rc.ID, got, want)
		}
		return c.Result(nil).WithContext(rc.ID)
	})
	s := ops.New(store.Role, store.Storage, registry)
	s.Profiles = store.Profiles
	for _, id := range contexts {
		before := outside
		callObject(t, s, "semantic_search", object{"context": id, "index": content.Index, "vector": make([]int, content.dimensions), "model": "m1"})
		if outside == before {
			t.Errorf("the context %s has each overlay of the store", id)
		}
	}
}

func searchPaths(t *testing.T, f *fixture) {
	random := rand.New(rand.NewPCG(287, 1))
	SearchPaths(t, f.store, PutSearchContent(t, f.store, random), random)
}

// The search reads the descriptors and the overlays of the items near the top, not of each item.
func searchReadsTheTop(t *testing.T, f *fixture) {
	f.store.Profiles = searchProfiles
	vectors := map[string][]int8{}
	var units, overlays []string
	for n := 0; n < 250; n++ {
		set := writeObject(t, f.store, object{"kind": "binding-set", "parameters": object{"n": n}})
		unit := writeObject(t, f.store, object{"kind": "knowledge-unit", "binding_set": set})
		units = append(units, unit)
		overlays = append(overlays, writeObject(t, f.store, object{"kind": "overlay", "subject": unit, "origin": "o", "values": object{"tag": "red"}}))
		vectors[unit] = []int8{int8(n / 2), int8(n % 2)} // the score of the query [2, 1] is n
	}
	overlaySet := writeObject(t, f.store, object{"kind": "overlay-set", "members": overlays})
	snapshot := callObject(t, f.store, "create_snapshot", object{"collection": "c", "units": units, "overlay_sets": []string{overlaySet}}).Items[0].Fields[0].Val.Str
	data := records(vectors)
	index := writeObject(t, f.store, vectorIndex(snapshot, "m1", 2, data), data)
	id := callObject(t, f.store, "open_context", object{"roots": []string{index}}).Context.Str
	counted := single{f.storage, map[string]bool{}}
	store := ops.New(ops.Writer, counted, Registry())
	store.Profiles = searchProfiles
	callObject(t, store, "coverage", object{"context": id, "subject": index}) // the check of the context reads each descriptor (CTX-CHK-3)
	store.Forget(append(append([]string(nil), units...), overlays...))
	clear(counted.read)
	e := callObject(t, store, "semantic_search", object{"context": id, "index": index, "vector": []int{2, 1}, "model": "m1", "limit": 2,
		"filter": object{"equals": object{"tag": "red"}}})
	if got := Summary(e); got != "partial:bounds_reached | ok | ok" || e.Items[0].Fields[0].Val.Str != units[249] || e.Items[1].Fields[0].Val.Str != units[248] {
		t.Errorf("the search: %s", e.JSON())
	}
	// The first step reads 64 units and the overlays of these units. It gives the two items and the bound.
	unitsRead, overlaysRead := 0, 0
	for _, unit := range units {
		if counted.read[unit] {
			unitsRead++
		}
	}
	for _, overlay := range overlays {
		if counted.read[overlay] {
			overlaysRead++
		}
	}
	if unitsRead != 64 || overlaysRead != 64 {
		t.Errorf("the search read %d units and %d overlays, not 64 and 64", unitsRead, overlaysRead)
	}
}

// IDX-SRC-9 steps 1, 6 and 7, IDX-VEC-5 and BUN-IMP-12 with bytes in the vectors cache: a result does not depend on
// the cache (IDX-DEF-5).
func vectorBytes(t *testing.T, f *fixture) {
	f.store.Profiles = searchProfiles
	set := writeObject(t, f.store, object{"kind": "binding-set"})
	unit := writeObject(t, f.store, object{"kind": "knowledge-unit", "binding_set": set})
	snapshot := callObject(t, f.store, "create_snapshot", object{"collection": "c", "units": []string{unit}}).Items[0].Fields[0].Val.Str
	open := func(root string) string {
		t.Helper()
		e := callObject(t, f.store, "open_context", object{"roots": []string{root}})
		if e.Status != "ok" {
			t.Fatalf("open_context: %s", e.JSON())
		}
		return e.Context.Str
	}
	search := func(id, index, model string) string {
		return Summary(callObject(t, f.store, "semantic_search", object{"context": id, "index": index, "vector": []int{1, 1}, "model": model}))
	}
	data := records(map[string][]int8{unit: {3, 4}})
	index := writeObject(t, f.store, vectorIndex(snapshot, "m1", 2, data), data)
	// held writes an index whose bytes a bundle withholds.
	held := func(desc object) string {
		t.Helper()
		desc["descriptor_profile"] = "aavanam/base/v1"
		text, err := json.Marshal(desc)
		if err != nil {
			t.Fatal(err)
		}
		value, formError := jsontext.Parse(text, jsontext.Strict)
		if formError != nil {
			t.Fatal(formError)
		}
		normal, refusal := check.NormalIn(value, searchProfiles)
		if refusal != nil {
			t.Fatal(refusal)
		}
		payload, _ := check.PayloadOf(normal, "vectors")
		if got := outcome(commit(f, []string{string(text)}, nil, payload.Digest)); got != "ok | ok" {
			t.Fatalf("an index with withheld bytes: %s", got)
		}
		return canon.Revision(normal)
	}
	withIndex, withoutIndex := open(index), open(snapshot)
	if got := search(withIndex, index, "m1"); got != "ok | ok" {
		t.Fatalf("the search: %s", got)
	}
	if got := search(withoutIndex, index, "m1"); got != "not_found:not_in_context" {
		t.Errorf("a context that does not have the index: %s", got)
	}

	// The bytes arrive after the import, with a source that names them. They do not have the form of IDX-VEC-3. The
	// deferred checks are the digest and the size only, so the write of the source is ok, and the search finds the form.
	other := slices.Clone(data)
	other[0] ^= 1
	badForm := held(vectorIndex(snapshot, "m2", 2, other))
	badFormContext := open(badForm)
	if got := search(badFormContext, badForm, "m2"); got != "not_found:payload_missing" {
		t.Errorf("withheld bytes: %s", got)
	}
	carrier := object{"kind": "source", "payload": object{"digest": jsontext.Digest(other), "media_type": "text/plain", "size": len(other)}}
	writeObject(t, f.store, carrier, other)
	if f.mem.Session(context.Background()).HasDeferred(badForm) {
		t.Error("a deferred record stays for the form of the bytes")
	}
	if got := search(badFormContext, badForm, "m2"); got != "failed:payload_form" {
		t.Errorf("bytes that do not have the form: %s", got)
	}

	// `gc_collect` removes the first index and its bytes. A second index then names the same digest, and its bytes are
	// withheld. The cache had the bytes, and the store does not have them.
	for _, id := range []string{withIndex, withoutIndex, badFormContext} {
		callObject(t, f.store, "close_context", object{"context": id})
	}
	if e := callObject(t, f.store, "gc_collect", object{"roots": []string{snapshot}}); e.Status != "ok" {
		t.Fatalf("gc_collect: %s", e.JSON())
	}
	again := held(vectorIndex(snapshot, "m3", 2, data))
	if got := search(open(again), again, "m3"); got != "not_found:payload_missing" {
		t.Errorf("bytes that the store removed: %s", got)
	}
}
