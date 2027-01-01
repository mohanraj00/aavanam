package device

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/mohanraj00/aavanam/backend/conformance"
	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/storagetest"
)

// walkStore counts the closure walks of its calls: a walk reads the references of each root one time.
type walkStore struct {
	*Store
	root  []byte
	walks int
	reads int    // the lists of objects whose references the calls read
	each  func() // runs before each read of the references of a list
}

func (w *walkStore) Session(ctx context.Context) ops.Session {
	s := w.Store.Session(ctx).(session)
	s.q = walkQuerier{s.q, w}
	return s
}

type walkQuerier struct {
	querier
	w *walkStore
}

func (q walkQuerier) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.Contains(query, "edges WHERE src = ?1") && bytes.Equal(args[0].([]byte), q.w.root) {
		q.w.walks++ // a walk that reads one object at a time
	}
	if strings.Contains(query, "edges WHERE src IN (SELECT unhex(value) FROM json_each(?1))") {
		q.w.reads++
		if strings.Contains(args[0].(string), hex.EncodeToString(q.w.root)) {
			q.w.walks++
		}
		if q.w.each != nil {
			q.w.each()
		}
	}
	return q.querier.QueryContext(ctx, query, args...)
}

// A context root can have no closure rows (DEV-LAY-4, MIG-STG-4). Then a call walks the closure one time, also if a
// search reads its items in many blocks. The next call walks it again. At the end of its context, a walk stops.
func TestCallWalksTheClosureOneTime(t *testing.T) {
	dir, dev, out := open(t)
	writer := ops.New(ops.Writer, memstore.New(), conformance.Registry())
	content := storagetest.PutSearchContent(t, writer, rand.New(rand.NewPCG(287, 5)))
	roots := []string{content.Snapshot, content.Layer, content.Index}
	request := func(fields map[string]any) []byte {
		text, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	call := func(store *ops.Store, operation string, fields map[string]any) envelope.Envelope {
		t.Helper()
		e := store.Call(t.Context(), jsontext.S(operation), request(fields))
		if e.Status != "ok" && e.Status != "partial" {
			t.Fatalf("%s: %s", operation, e.JSON())
		}
		return e
	}
	layer := map[string]any{"roots": roots[:1], "layer": map[string]any{"ref": content.Layer, "scope": "north"}, "indexes": roots[2:]}
	exported := call(writer, "export", map[string]any{"context": call(writer, "open_context", layer).Context.Str, "roots": roots})
	bundle, _ := exported.Value().Get("bundle")
	reader := ops.New(ops.Device, dev, conformance.Registry())
	reader.Profiles = writer.Profiles
	call(reader, "import", map[string]any{"bundle": json.RawMessage(canon.Canonical(bundle))})
	plain := call(reader, "open_context", map[string]any{"roots": roots[2:]}).Context.Str
	layered := call(reader, "open_context", layer).Context.Str
	checkSources := func(s *Store, walks int) {
		t.Helper()
		counted := &walkStore{Store: s, root: key(content.Index)}
		session := counted.Session(t.Context()).(ops.ContextSourceReader)
		// The index is the only source of the snapshot (IDX-LAY-2). The two
		// batch reads in one session share the walk if the roots have no rows.
		want := map[string][]string{content.Snapshot: {content.Index}}
		for range 2 {
			got := session.MemberSources(layered, []string{content.Snapshot, content.Layer})
			if !maps.EqualFunc(got, want, slices.Equal) || counted.walks != walks {
				t.Fatalf("member sources %v, want %v, with %d walks, want %d", got, want, counted.walks, walks)
			}
			kinds := session.(ops.KindSourceReader)
			list := []string{content.Snapshot, content.Layer, ref(9)}
			if got := kinds.MemberSourcesOf(layered, "retrieval-index", list); !maps.EqualFunc(got, want, slices.Equal) || counted.walks != walks {
				t.Fatalf("member sources of a kind %v, want %v, with %d walks, want %d", got, want, counted.walks, walks)
			}
			for name, got := range map[string]map[string][]string{
				"a different kind":   kinds.MemberSourcesOf(layered, "overlay", list),
				"an unknown context": kinds.MemberSourcesOf("unknown", "retrieval-index", list),
				"an empty list":      kinds.MemberSourcesOf(layered, "retrieval-index", nil),
			} {
				if len(got) != 0 {
					t.Errorf("the sources of %s: %v", name, got)
				}
			}
		}
		// The index refers only to its snapshot and to the payload of its vectors, which is not an object (KND-DEP-2).
		targets := s.Session(t.Context()).(ops.TargetReader).TargetsOf([]string{content.Index, ref(9)})
		if want := map[string][]string{content.Index: {content.Snapshot}}; !maps.EqualFunc(targets, want, slices.Equal) {
			t.Errorf("the references of a list: %v, want %v", targets, want)
		}
	}

	// The query [0, 0, 0] gives each of the 90 items the same score. With a `limit` of 20, the blocks have 64 and 26 items.
	search := func(id string, more map[string]any) map[string]any {
		fields := map[string]any{"context": id, "index": content.Index, "vector": []int{0, 0, 0}, "model": "m1"}
		for key, value := range more {
			fields[key] = value
		}
		return fields
	}
	red := map[string]any{"equals": map[string]any{"tag": "red"}}
	cases := []struct {
		name   string
		fields map[string]any
	}{
		{"one block", search(plain, nil)},
		{"two blocks", search(plain, map[string]any{"limit": 20})},
		{"two blocks and a filter", search(plain, map[string]any{"limit": 20, "filter": red})},
		{"two blocks and a filter in a layered context", search(layered, map[string]any{"limit": 20, "filter": red})},
	}
	run := func(s *Store, walks int) []string {
		t.Helper()
		var results []string
		for _, c := range cases {
			counted := &walkStore{Store: s, root: key(content.Index)}
			store := ops.New(ops.Device, counted, conformance.Registry())
			store.Profiles = writer.Profiles
			for n := 1; n <= 2; n++ {
				results = append(results, string(call(store, "semantic_search", c.fields).JSON()))
				if counted.walks != n*walks {
					t.Errorf("%s: %d walks after %d calls, not %d", c.name, counted.walks, n, n*walks)
				}
			}
		}
		return results
	}
	checkSources(dev, 0)
	want := run(dev, 0)
	if _, err := dev.db.Exec(`DELETE FROM main.closures`); err != nil {
		t.Fatal(err)
	}
	same := func(mode string, got []string) {
		t.Helper()
		for n := range got {
			if got[n] != want[n] {
				t.Errorf("%s, %s: %s, not %s", mode, cases[n/2].name, got[n], want[n])
			}
		}
	}
	checkSources(dev, 1)
	same("the usual mode", run(dev, 1))
	dev.Close()
	out.Close()

	before := fileDigests(t, dir)
	readOnly, readOnlyOut, err := OpenReadOnly(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer readOnly.Close()
	defer readOnlyOut.Close()
	checkSources(readOnly, 1)
	same("the read-only mode", run(readOnly, 1))
	ctx, cancel := context.WithCancel(t.Context())
	counted := &walkStore{Store: readOnly, root: key(content.Index)}
	counted.each = func() {
		if counted.reads == 3 {
			cancel()
		}
	}
	store := ops.New(ops.Device, counted, conformance.Registry())
	store.Profiles = writer.Profiles
	if e := store.Call(ctx, jsontext.S("semantic_search"), request(cases[1].fields)); e.Status != "failed" || e.Reasons[0].Code != "storage_error" || counted.reads != 3 {
		t.Errorf("a stop at read 3 of the walk: %d reads, %s", counted.reads, e.JSON())
	}
	if got := string(call(store, "semantic_search", cases[1].fields).JSON()); got != want[2] || counted.walks != 2 {
		t.Errorf("the call after the stop: %d walks, %s", counted.walks, got)
	}
	if fileDigests(t, dir) != before {
		t.Error("a search changed a file in the read-only mode (BUN-RO-2)")
	}
}
