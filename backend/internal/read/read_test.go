package read_test

import (
	"context"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/check"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/internal/read"
	"github.com/mohanraj00/aavanam/backend/internal/write"
)

const profile = `"descriptor_profile":"aavanam/base/v1"`

func ref(t *testing.T, desc string) string {
	t.Helper()
	value, err := jsontext.Parse([]byte(desc), jsontext.Strict)
	if err != nil {
		t.Fatal(err)
	}
	normal, refusal := check.Normal(value)
	if refusal != nil {
		t.Fatal(refusal)
	}
	return canon.Revision(normal)
}

// A selector bound beyond int64 is beyond each payload: it gives `selector_range` and not a slice of the
// bytes (CRD-SEL-3, CHG-SEL-3). A row index beyond int64 is a correct form (CRD-SEL-1).
func TestSelectorBeyondInt64(t *testing.T) {
	r := ops.NewRegistry()
	read.Register(r)
	write.Register(r)
	store := ops.New(ops.Writer, memstore.New(), r)
	call := func(operation, request string) string {
		return string(store.Call(context.Background(), jsontext.S(operation), []byte(request)).JSON())
	}
	data := "abc"
	digest := jsontext.Digest([]byte(data))
	artifact := `{` + profile + `,"kind":"artifact","artifact_type":"note","payload":{"digest":"` + digest +
		`","media_type":"text/plain","size":3}}`
	bindings := `{` + profile + `,"kind":"binding-set"}`
	unit := `{` + profile + `,"kind":"knowledge-unit","binding_set":"` + ref(t, bindings) + `","narratives":["` + ref(t, artifact) + `"]}`
	snapshot := `{` + profile + `,"kind":"snapshot","collection":"c","units":["` + ref(t, unit) + `"]}`
	var texts []string
	for _, d := range []string{artifact, bindings, unit, snapshot} {
		texts = append(texts, string(canon.AppendString(nil, d)))
	}
	put := `{"descriptors":[` + strings.Join(texts, ",") + `],"payloads":{"` + digest + `":"` + ops.B64([]byte(data)) + `"}}`
	if out := store.Call(context.Background(), jsontext.S("put"), []byte(put)); out.Status != "ok" {
		t.Fatalf("put: %s", out.JSON())
	}
	opened := store.Call(context.Background(), jsontext.S("open_context"), []byte(`{"roots":["`+ref(t, snapshot)+`"]}`))
	if opened.Status != "ok" {
		t.Fatalf("open_context: %s", opened.JSON())
	}
	target := `"context":"` + opened.Context.Str + `"`
	for _, start := range []string{"0", "1", "100000000000000000000"} {
		selector := `{"selector_profile":"aavanam/bytes/v1","start":` + start + `,"end":100000000000000000000}`
		out := call("read", `{`+target+`,"ref":"`+ref(t, artifact)+`","selector":`+selector+`}`)
		if !strings.Contains(out, `"selector_range"`) {
			t.Errorf("read from %s: %s", start, out)
		}
		out = call("compare", `{`+target+`,"before":"`+ref(t, artifact)+`","after":"`+ref(t, artifact)+`","selector":`+selector+`}`)
		if !strings.Contains(out, `"selector_range"`) {
			t.Errorf("compare from %s: %s", start, out)
		}
	}
	row := `{"selector_profile":"aavanam/row/v1","index":100000000000000000000}`
	if out := call("read", `{`+target+`,"ref":"`+ref(t, artifact)+`","selector":`+row+`}`); !strings.Contains(out, `"unsupported_selector"`) {
		t.Errorf("read with a row index: %s", out)
	}
}

// IDX-MTH-4: the bucket of a term is the first four bytes of the SHA-256 digest of its folded form, as an
// unsigned integer with the most significant byte first, modulo `dimensions`. The expected values come from
// the clause, with a different SHA-256 tool: `maps` gives 844337896, `atlases` gives 2096875115, the bytes
// C3 A9 74 C3 A9 give 3170962532, `a1` gives 4116705647 and `and` gives 1644237083.
func TestBuckets(t *testing.T) {
	cases := []struct {
		data       string
		dimensions uint32
		want       []uint32
	}{
		{"Maps, MAPS and maps.", 4096, []uint32{283, 744}}, // one term for the three words, and the term `and`
		{"maps atlases", 4096, []uint32{744, 1643}},
		{"atlases maps", 65536, []uint32{37608, 50795}},
		{"maps/atlases\x00a1 \xc3\xa9t\xc3\xa9", 7, []uint32{3, 5, 6}}, // a byte from 0x80 is a word byte (CRD-TXT-3)
		{"maps atlases a1", 1, []uint32{0}},
		{"... --- ...", 4096, []uint32{}},
	}
	for _, c := range cases {
		got := read.Buckets([]byte(c.data), c.dimensions)
		if len(got) != len(c.want) {
			t.Errorf("%q with %d dimensions: %v, not %v", c.data, c.dimensions, got, c.want)
			continue
		}
		for n := range got {
			if got[n] != c.want[n] {
				t.Errorf("%q with %d dimensions: %v, not %v", c.data, c.dimensions, got, c.want)
				break
			}
		}
	}
}

// A cancelled call stops the comparison of `stale_inputs` and of `stale_inputs_many`. The comparison reads only cached descriptors, so
// the operation checks the context itself and gives the failure of a storage fault (STS-MAL-1).
func TestStaleInputsStopsAtTheDeadline(t *testing.T) {
	r := ops.NewRegistry()
	read.Register(r)
	write.Register(r)
	store := ops.New(ops.Writer, memstore.New(), r)
	bindings := `{` + profile + `,"kind":"binding-set","logical_id":"bindings:rule-1"}`
	unit := `{` + profile + `,"kind":"knowledge-unit","logical_id":"rule-1","binding_set":"` + ref(t, bindings) + `"}`
	snapshot := `{` + profile + `,"kind":"snapshot","collection":"c","units":["` + ref(t, unit) + `"]}`
	lock := `{` + profile + `,"kind":"execution-lock","binding_set":"` + ref(t, bindings) +
		`","consumer":"sample-index","completeness":"aavanam/closure-only/v1"}`
	var texts []string
	for _, d := range []string{bindings, unit, snapshot, lock} {
		texts = append(texts, string(canon.AppendString(nil, d)))
	}
	if out := store.Call(context.Background(), jsontext.S("put"), []byte(`{"descriptors":[`+strings.Join(texts, ",")+`]}`)); out.Status != "ok" {
		t.Fatalf("put: %s", out.JSON())
	}
	opened := store.Call(context.Background(), jsontext.S("open_context"), []byte(`{"roots":["`+ref(t, snapshot)+`"]}`))
	if opened.Status != "ok" {
		t.Fatalf("open_context: %s", opened.JSON())
	}
	for operation, field := range map[string]string{"stale_inputs": `"lock":"` + ref(t, lock) + `"`, "stale_inputs_many": `"locks":["` + ref(t, lock) + `"]`} {
		request := []byte(`{"context":"` + opened.Context.Str + `",` + field + `}`)
		if out := store.Call(context.Background(), jsontext.S(operation), request); out.Status != "ok" {
			t.Fatalf("%s: %s", operation, out.JSON())
		}
		past, cancel := context.WithDeadline(context.Background(), time.Unix(0, 0))
		defer cancel()
		out := store.Call(past, jsontext.S(operation), request)
		if out.Status != "failed" || len(out.Reasons) != 1 || out.Reasons[0].Code != "deadline_exceeded" {
			t.Errorf("%s past the deadline: %s", operation, out.JSON())
		}
	}
}

// `max_refs` bounds the result of `stale_inputs`: the count is the items plus the revisions (CHG-STL-8).
// A value that is not an integer from 1 to 10000 gives `field_type` (CHG-STL-1).
func TestStaleInputsMaxRefs(t *testing.T) {
	r := ops.NewRegistry()
	read.Register(r)
	write.Register(r)
	store := ops.New(ops.Writer, memstore.New(), r)
	bs1 := `{` + profile + `,"kind":"binding-set","logical_id":"bindings:rule-1"}`
	bs2 := `{` + profile + `,"bindings":{},"kind":"binding-set","logical_id":"bindings:rule-1"}`
	unit2 := `{` + profile + `,"kind":"knowledge-unit","logical_id":"rule-1","binding_set":"` + ref(t, bs2) + `"}`
	snapshot := `{` + profile + `,"kind":"snapshot","collection":"c","units":["` + ref(t, unit2) + `"]}`
	lock := `{` + profile + `,"kind":"execution-lock","binding_set":"` + ref(t, bs1) +
		`","consumer":"sample-index","completeness":"aavanam/closure-only/v1"}`
	var texts []string
	for _, d := range []string{bs1, bs2, unit2, snapshot, lock} {
		texts = append(texts, string(canon.AppendString(nil, d)))
	}
	if out := store.Call(context.Background(), jsontext.S("put"), []byte(`{"descriptors":[`+strings.Join(texts, ",")+`]}`)); out.Status != "ok" {
		t.Fatalf("put: %s", out.JSON())
	}
	opened := store.Call(context.Background(), jsontext.S("open_context"), []byte(`{"roots":["`+ref(t, snapshot)+`"]}`))
	if opened.Status != "ok" {
		t.Fatalf("open_context: %s", opened.JSON())
	}
	call := func(extra string) envelope.Envelope {
		return store.Call(context.Background(), jsontext.S("stale_inputs"),
			[]byte(`{"context":"`+opened.Context.Str+`","lock":"`+ref(t, lock)+`"`+extra+`}`))
	}
	full := call("")
	if full.Status != "ok" || len(full.Items) != 1 { // bs1 is revised by bs2: the count is 2
		t.Fatalf("stale_inputs: %s", full.JSON())
	}
	if out := call(`,"max_refs":2`); string(out.JSON()) != string(full.JSON()) {
		t.Errorf("max_refs 2: %s", out.JSON())
	}
	out := call(`,"max_refs":1`)
	if out.Status != "failed" || len(out.Reasons) != 1 || out.Reasons[0].Code != "incomplete_result" || len(out.Items) != 0 {
		t.Errorf("max_refs 1: %s", out.JSON())
	}
	for _, bad := range []string{"0", "10001", "true", `"2"`, "null", "-1"} {
		if out := call(`,"max_refs":` + bad); out.Status != "failed" || len(out.Reasons) != 1 || out.Reasons[0].Code != "field_type" {
			t.Errorf("max_refs %s: %s", bad, out.JSON())
		}
	}
}

// The locks of one `stale_inputs_many` call have different closures. The call keeps a limited number of references for
// the later locks, and the limit does not change an item (CHG-BAT-2).
func TestStaleInputsManyLimitsItsSharedReads(t *testing.T) {
	// A closure of this test has 2 objects and each unit has 10 locks or less, so one lock adds fewer than 20 references to
	// the maps with no list.
	const locks, limit, oneLock = 200, 40, 20
	r := ops.NewRegistry()
	read.Register(r)
	write.Register(r)
	lists, all := 0, 0
	var items []envelope.Item
	shared := limit
	probe := ops.NewRegistry() // a second view of the same storage, with a handler that gives its memory
	probe.Handle("stale_inputs_many", func(c *ops.Call) envelope.Envelope {
		items, lists, all = read.CompareShared(c, shared)
		return envelope.Envelope{Status: "ok"}
	})
	storage := memstore.New()
	store, probed := ops.New(ops.Writer, storage, r), ops.New(ops.Writer, storage, probe)
	probed.Profiles = map[string]bool{kinds.BaseProfile: true, kinds.LayerProfile: true} // also the walk of LYR-ISO-5
	var texts, units, names []string
	for n := range locks {
		id := strconv.Itoa(n)
		bindings := `{` + profile + `,"kind":"binding-set","logical_id":"bindings:` + id + `"}`
		unit := `{` + profile + `,"kind":"knowledge-unit","logical_id":"unit-` + id + `","binding_set":"` + ref(t, bindings) + `"}`
		lock := `{` + profile + `,"kind":"build-lock","inputs":["` + ref(t, unit) +
			`"],"consumer":"sample-index","completeness":"aavanam/closure-only/v1"}`
		for _, d := range []string{bindings, unit, lock} {
			texts = append(texts, string(canon.AppendString(nil, d)))
		}
		if n%2 == 0 { // the other units are in no snapshot
			units = append(units, `"`+ref(t, unit)+`"`)
		} else {
			for k := range 9 {
				texts = append(texts, string(canon.AppendString(nil, strings.Replace(lock, "sample-index", "sample-index-"+strconv.Itoa(k), 1))))
			}
		}
		names = append(names, `"`+ref(t, lock)+`"`)
	}
	snapshot := `{` + profile + `,"kind":"snapshot","collection":"c","units":[` + strings.Join(units, ",") + `]}`
	texts = append(texts, string(canon.AppendString(nil, snapshot)))
	if out := store.Call(context.Background(), jsontext.S("put"), []byte(`{"descriptors":[`+strings.Join(texts, ",")+`]}`)); out.Status != "ok" {
		t.Fatalf("put: %s", out.JSON())
	}
	opened := store.Call(context.Background(), jsontext.S("open_context"), []byte(`{"roots":["`+ref(t, snapshot)+`"]}`))
	if opened.Status != "ok" {
		t.Fatalf("open_context: %s", opened.JSON())
	}
	run := func(limit int) []envelope.Item {
		shared = limit
		request := `{"context":"` + opened.Context.Str + `","locks":[` + strings.Join(append(names, names...), ",") + `]}`
		if out := probed.Call(context.Background(), jsontext.S("stale_inputs_many"), []byte(request)); out.Status != "ok" {
			t.Fatalf("stale_inputs_many: %s", out.JSON())
		}
		return items
	}
	want := run(1 << 30)
	if lists < 4*limit || all-lists < 4*limit {
		t.Fatalf("the test keeps only %d and %d references with no limit", lists, all)
	}
	for _, small := range []int{0, 1, limit} {
		got := run(small)
		if lists > small || all > small+oneLock {
			t.Errorf("the call keeps %d references in lists and %d in all, and the limit is %d", lists, all, small)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("the limit %d changes the items", small)
		}
	}
	if want[0].Status != "ok" || want[1].Status != "not_found" {
		t.Errorf("the first items are %v and %v", want[0].Status, want[1].Status)
	}
}
