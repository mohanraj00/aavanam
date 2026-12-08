package storagetest

import (
	"fmt"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"maps"
	"math/rand/v2"
	"testing"
)

type withoutContextSources struct{ ops.Session }

// layeredSourcePaths compares Excluded with the single-source path and with
// the expected result from the reference paths in each fixture (LYR-PRE-2).
func layeredSourcePaths(t *testing.T, open Open) {
	random := rand.New(rand.NewPCG(308, 23))
	coverage := map[string]int{}
	const samples = 12
	layeredSourceSample(t, open(t), random, coverage)
	for n := 1; n < samples; n++ {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			layeredSourceSample(t, open(t), random, coverage)
		})
	}
	for _, name := range []string{"shared by scopes", "used by a kept member", "used by a different scope",
		"removed source in context", "removed source in other scope", "second put"} {
		if coverage[name] != samples {
			t.Errorf("%s occurred in %d stores, want %d", name, coverage[name], samples)
		}
	}
}

func layeredSourceSample(t *testing.T, storage Backing, random *rand.Rand, coverage map[string]int) {
	profiles := kinds.Profiles{kinds.LayerProfile: true}
	newStore := func() *ops.Store {
		store := ops.New(ops.Writer, storage, Registry())
		store.Profiles = profiles
		return store
	}
	store := newStore()
	put := func(desc object, payloads ...[]byte) string { return writeObject(t, store, desc, payloads...) }
	artifact := func(name string) string {
		data := []byte(name)
		return put(object{"kind": "artifact", "artifact_type": "sample/document/v1", "payload": object{
			"media_type": "text/plain", "digest": jsontext.Digest(data), "size": len(data)}}, data)
	}
	set := func(refs []string) string {
		bindings := object{}
		for i, ref := range refs {
			bindings[fmt.Sprintf("item-%d", i)] = ref
		}
		return put(object{"kind": "binding-set", "bindings": bindings})
	}
	unit := func(id, set string) string {
		return put(object{"kind": "knowledge-unit", "logical_id": id, "binding_set": set})
	}
	shared, kept, outside := artifact("shared"), artifact("kept"), artifact("outside")
	viaRemoved, viaOtherRemoved := artifact("via removed"), artifact("via other removed")
	baseRefs := []string{shared, kept, outside, viaRemoved, viaOtherRemoved}
	keptRefs, layerRefs, otherRefs := []string{kept}, []string{shared}, []string{shared, outside}
	want := map[string]struct{}{outside: {}, viaOtherRemoved: {}}
	for i := range random.IntN(5) {
		ref := artifact(fmt.Sprintf("sample-%d", i))
		baseRefs = append(baseRefs, ref)
		switch random.IntN(4) {
		case 0:
			keptRefs = append(keptRefs, ref)
		case 1:
			layerRefs = append(layerRefs, ref)
		case 2:
			otherRefs = append(otherRefs, ref)
			want[ref] = struct{}{}
		case 3:
			want[ref] = struct{}{}
		}
	}
	random.Shuffle(len(baseRefs), func(i, j int) { baseRefs[i], baseRefs[j] = baseRefs[j], baseRefs[i] })
	baseSet := set(baseRefs)
	replaced := unit("sample", baseSet)
	want[baseSet], want[replaced] = struct{}{}, struct{}{}
	base := put(object{"kind": "snapshot", "collection": "base",
		"units": []string{replaced, unit("kept", set(keptRefs))}})

	data := []byte("sample")
	source := put(object{"kind": "source", "payload": object{
		"media_type": "text/plain", "digest": jsontext.Digest(data), "size": len(data)}}, data)
	reading := put(object{"kind": "reading", "source": source, "producer": "sample",
		"coverage_profile": "sample/coverage/v1", "payload": object{
			"media_type": "text/plain", "digest": jsontext.Digest(data), "size": len(data)}}, data)
	evidence := func(subject string) object {
		return object{"kind": "evidence", "subject": subject, "supports": reading, "origin": "sample"}
	}
	again := evidence(viaRemoved)
	removed, otherRemoved := put(again), put(evidence(viaOtherRemoved))
	layer := func(scope, member, evidence string) string {
		relations := put(object{"kind": "relation-set", "members": []string{evidence}})
		return put(object{"kind": "layer", "base": "base", "scope": scope,
			"units": []string{member}, "relation_sets": []string{relations}})
	}
	replacement, otherUnit := unit("sample", set(layerRefs)), unit("sample", set(otherRefs))
	selected := layer("selected", replacement, removed)
	other := layer("other", otherUnit, otherRemoved)
	for _, ref := range []string{removed, otherRemoved} {
		if e := callObject(t, store, "remove", object{"ref": ref, "reason": "sample"}); e.Status != "ok" {
			t.Fatalf("remove: %s", e.JSON())
		}
	}
	open := func(ref, scope string) string {
		e := callObject(t, store, "open_context", object{"roots": []string{base}, "layer": object{"ref": ref, "scope": scope}})
		if e.Status != "ok" {
			t.Fatalf("open_context: %s", e.JSON())
		}
		return e.Context.Str
	}
	id, otherID := open(selected, "selected"), open(other, "other")
	compare := func() {
		t.Helper()
		sets := make([]map[string]struct{}, 2)
		for n := range sets {
			registry := ops.NewRegistry()
			registry.Handle("read", func(c *ops.Call) envelope.Envelope {
				if n == 1 {
					c.S = withoutContextSources{c.S}
				}
				sets[n] = c.Context().Excluded()
				return c.Envelope("ok", nil, nil)
			})
			reader := ops.New(ops.Writer, storage, registry)
			reader.Profiles = profiles
			if e := callObject(t, reader, "read", object{"context": id}); e.Status != "ok" {
				t.Fatalf("excluded: %s", e.JSON())
			}
		}
		if !maps.Equal(sets[0], sets[1]) || !maps.Equal(sets[0], want) {
			t.Fatalf("excluded: batch %v, single %v, want %v", sets[0], sets[1], want)
		}
	}
	compare()

	const missing = "not_found:unknown_ref | not_found:unknown_ref"
	check := func(context, ref, want string) {
		t.Helper()
		e := callObject(t, store, "read", object{"context": context, "ref": ref})
		if got := Summary(e); got != want {
			t.Fatalf("read %s: %s, want %s", ref, got, want)
		}
	}
	check(id, shared, "ok | ok")
	check(otherID, shared, "ok | ok")
	check(id, otherUnit, missing)
	check(otherID, replacement, missing)
	coverage["shared by scopes"]++
	check(id, kept, "ok | ok")
	coverage["used by a kept member"]++
	check(id, outside, missing)
	check(otherID, outside, "ok | ok")
	coverage["used by a different scope"]++
	check(id, viaRemoved, "ok | ok")
	check(id, removed, missing)
	coverage["removed source in context"]++
	check(id, viaOtherRemoved, missing)
	check(otherID, viaOtherRemoved, "ok | ok")
	coverage["removed source in other scope"]++
	if put(again) != removed {
		t.Fatal("the second put changed the reference")
	}
	compare()
	store = newStore()
	check(id, removed, missing) // REL-RMV-13: the open context keeps the removal.
	check(open(selected, "selected"), removed, "ok | ok")
	coverage["second put"]++
}

// LayeredReadQueries checks that the first read makes the same number of storage
// reads with 5 and 60 other scopes. The other scopes all use one schema.
func LayeredReadQueries(t *testing.T, open Open, count func(Backing, func(ops.Storage)) int) {
	t.Helper()
	var counts []int
	for _, scopes := range []int{5, 60} {
		s := open(t)
		newStore := func(storage ops.Storage) *ops.Store {
			store := ops.New(ops.Writer, storage, Registry())
			store.Profiles = kinds.Profiles{kinds.LayerProfile: true}
			return store
		}
		store := newStore(s)
		put := func(desc object, payloads ...[]byte) string {
			return writeObject(t, store, desc, payloads...)
		}
		schema := put(object{"kind": "schema", "schema_profile": "sample/schema/v1",
			"payload": object{"media_type": "application/json", "digest": jsontext.Digest([]byte("{}")), "size": 2}}, []byte("{}"))
		unit := func(i int, withTable bool) string {
			descriptor := object{"kind": "binding-set"}
			if withTable {
				data := []byte(fmt.Sprintf(`{"columns":["n"],"key":["n"],"rows":[[%d]]}`, i))
				resource := put(object{"kind": "data-resource", "data_profile": "aavanam/table/v1", "schema": schema,
					"payload": object{"media_type": "application/json", "digest": jsontext.Digest(data), "size": len(data)}}, data)
				descriptor["bindings"] = object{"table": resource}
			}
			set := put(descriptor)
			return put(object{"kind": "knowledge-unit", "logical_id": "sample", "binding_set": set})
		}
		base := put(object{"kind": "snapshot", "collection": "base", "units": []string{unit(0, true)}})
		replacement := unit(0, false)
		layer := func(scope, member string) string {
			return put(object{"kind": "layer", "base": "base", "scope": scope, "units": []string{member}})
		}
		selected := layer("selected", replacement)
		for i := 1; i <= scopes; i++ {
			layer(fmt.Sprintf("scope-%d", i), unit(i, true))
		}
		opened := callObject(t, store, "open_context", object{"roots": []string{base},
			"layer": object{"ref": selected, "scope": "selected"}})
		if opened.Status != "ok" {
			t.Fatalf("open_context: %s", opened.JSON())
		}
		counts = append(counts, count(s, func(storage ops.Storage) {
			// LYR-PRE-2 and LYR-ISO-2. Other scopes cannot keep the schema in
			// this context. Reading it first must give unknown_ref.
			store := newStore(storage)
			e := callObject(t, store, "read", object{"context": opened.Context.Str, "ref": schema})
			if got := Summary(e); got != "not_found:unknown_ref | not_found:unknown_ref" {
				t.Fatalf("first read: %s", e.JSON())
			}
		}))
	}
	t.Logf("storage reads with 5 and 60 other scopes: %v", counts)
	if counts[0] == 0 || counts[0] != counts[1] {
		t.Errorf("expected equal, nonzero query counts, got %v", counts)
	}
}
