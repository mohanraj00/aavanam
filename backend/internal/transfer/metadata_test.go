package transfer_test

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// metadataStore is a writer store with two units and three overlays in an OverlaySet of one snapshot. The
// overlay `north` gives the key `branch` for the first unit, with one more key. The overlay `south` gives
// `branch` for the second unit. The overlay `shelf` gives only a different key for the first unit.
type metadataStore struct {
	store                              *ops.Store
	mem                                *memstore.Store
	context                            string
	snapshot, unit, other              string
	north, south, shelf, set, metadata string
}

func newMetadataStore(t *testing.T, declared kinds.Profiles) metadataStore {
	t.Helper()
	s := metadataStore{mem: memstore.New()}
	s.store = ops.New(ops.Writer, s.mem, registry())
	s.store.Profiles = declared
	bindings := `{` + profile + `,"kind":"binding-set"}`
	unit := `{` + profile + `,"kind":"knowledge-unit","logical_id":"rule-1","binding_set":"` + ref(t, bindings) + `"}`
	other := `{` + profile + `,"kind":"knowledge-unit","logical_id":"rule-2","binding_set":"` + ref(t, bindings) + `"}`
	s.unit, s.other = ref(t, unit), ref(t, other)
	overlay := func(subject, values string) string {
		return `{` + profile + `,"kind":"overlay","subject":"` + subject + `","origin":"example","values":` + values + `}`
	}
	north := overlay(s.unit, `{"branch":"north","shelf":4}`)
	south := overlay(s.other, `{"branch":"south"}`)
	shelf := overlay(s.unit, `{"shelf":7}`)
	s.north, s.south, s.shelf = ref(t, north), ref(t, south), ref(t, shelf)
	set := `{` + profile + `,"kind":"overlay-set","members":["` + s.north + `","` + s.south + `","` + s.shelf + `"]}`
	s.set = ref(t, set)
	snapshot := `{` + profile + `,"kind":"snapshot","collection":"c","units":["` + s.unit + `","` + s.other +
		`"],"overlay_sets":["` + s.set + `"]}`
	s.snapshot = ref(t, snapshot)
	// M of FMD-EXP-2 for the filter on `branch` `north`: only the overlay `north` is a member.
	s.metadata = ref(t, `{`+profile+`,"kind":"overlay-set","members":["`+s.north+`"]}`)
	var texts []string
	for _, d := range []string{bindings, unit, other, north, south, shelf, set, snapshot} {
		texts = append(texts, string(canon.AppendString(nil, d)))
	}
	if e := call(t, s.store, "put", `{"descriptors":[`+strings.Join(texts, ",")+`]}`); e.Status != "ok" {
		t.Fatalf("put: %s", e.JSON())
	}
	opened := call(t, s.store, "open_context", `{"roots":["`+s.snapshot+`"]}`)
	if opened.Status != "ok" {
		t.Fatalf("open_context: %s", opened.JSON())
	}
	s.context = opened.Context.Str
	return s
}

const northFilter = `"filter":{"equals":{"branch":"north"}}`

func (s metadataStore) export(t *testing.T, fields string) envelope.Envelope {
	t.Helper()
	return call(t, s.store, "export", `{"context":"`+s.context+`","roots":["`+s.snapshot+`"]`+fields+`}`)
}

func (s metadataStore) objects() []ops.Listed {
	return s.mem.Session(context.Background()).OwnObjects()
}

func codes(e envelope.Envelope) []string {
	var out []string
	for _, r := range e.Reasons {
		out = append(out, r.Code)
	}
	return out
}

func get(v jsontext.Value, name string) jsontext.Value {
	out, _ := v.Get(name)
	return out
}

func itemField(t *testing.T, i envelope.Item, name string) jsontext.Value {
	t.Helper()
	for _, f := range i.Fields {
		if f.Key == name {
			return f.Val
		}
	}
	t.Fatalf("an item has no field %s", name)
	return jsontext.Value{}
}

// An export with `with_filter_metadata` makes the OverlaySet M in memory. The bundle has M as a root, with
// the overlays about a matched unit that have a filter key. The writer store gets no object (FMD-EXP-2,
// FMD-EXP-3). A device store with the profile opens a context with the roots of the bundle and filters the
// units again (FMD-ROT-1, FMD-CLS-1). A device store without the profile refuses the root M (FMD-DEV-1).
func TestExportWithFilterMetadataWritesNoObject(t *testing.T) {
	declared := kinds.Profiles{kinds.FilterMetadataProfile: true}
	s := newMetadataStore(t, declared)
	before := s.objects()
	if slices.ContainsFunc(before, func(o ops.Listed) bool { return o.Ref == s.metadata }) {
		t.Fatal("the store has M before the export")
	}
	answer := s.export(t, `,`+northFilter+`,"with_filter_metadata":true`)
	if answer.Status != "ok" {
		t.Fatalf("export: %s", answer.JSON())
	}
	if after := s.objects(); !reflect.DeepEqual(after, before) {
		t.Errorf("the export changed the objects of the writer store: %d before, %d after", len(before), len(after))
	}
	if _, _, has := s.mem.Session(context.Background()).Object(s.metadata); has {
		t.Error("the export wrote M to the writer store")
	}
	bundle := bundleOf(t, answer)
	roots := []string{s.unit, s.metadata}
	slices.Sort(roots)
	if got := ops.Strings(get(bundle, "roots")); !slices.Equal(got, roots) {
		t.Errorf("the roots are %v, not the matched unit and M: %v", got, roots)
	}
	// The items are the closure of the roots: no overlay about the other unit, no overlay with no filter
	// key, no OverlaySet of the snapshot and no snapshot.
	want := map[string]bool{s.unit: true, s.metadata: false, s.north: false}
	seen := map[string]bool{}
	for _, i := range answer.Items {
		r := itemField(t, i, "ref").Str
		seen[r] = true
		if r == s.metadata || r == s.north || r == s.unit {
			if matched := itemField(t, i, "matched"); matched.Bool != want[r] {
				t.Errorf("the item of %s has matched %v", r, matched.Bool)
			}
		}
		if r == s.metadata {
			if v := itemField(t, i, "redistribution").Str; v != "no_payload" {
				t.Errorf("the item of M has redistribution %s", v)
			}
			if itemField(t, i, "withheld").Bool {
				t.Error("the item of M has withheld true")
			}
		}
	}
	for r := range want {
		if !seen[r] {
			t.Errorf("the result has no item for %s", r)
		}
	}
	for name, r := range map[string]string{"other unit": s.other, "south": s.south, "shelf": s.shelf, "set": s.set, "snapshot": s.snapshot} {
		if seen[r] {
			t.Errorf("the result has an item for the %s", name)
		}
	}
	if got, items := len(get(bundle, "descriptors").Arr), len(answer.Items); got != items {
		t.Errorf("the bundle has %d descriptors for %d items", got, items)
	}

	text := string(canon.Canonical(bundle))
	rootList := `["` + strings.Join(roots, `","`) + `"]`
	device := ops.New(ops.Device, memstore.New(), registry())
	device.Profiles = declared
	if e := call(t, device, "import", `{"bundle":`+text+`}`); e.Status != "ok" {
		t.Fatalf("import: %s", e.JSON())
	}
	opened := call(t, device, "open_context", `{"roots":`+rootList+`}`)
	if opened.Status != "ok" {
		t.Fatalf("open_context on the device store: %s", opened.JSON())
	}
	listed := call(t, device, "list_items", `{"context":"`+opened.Context.Str+`","kinds":["knowledge-unit"],`+northFilter+`}`)
	if listed.Status != "ok" || len(listed.Items) != 1 || itemField(t, listed.Items[0], "ref").Str != s.unit {
		t.Errorf("list_items on the device store: %s", listed.JSON())
	}
	if e := call(t, device, "activate_set", `{"set_id":"a","roots":`+rootList+`}`); e.Status != "ok" {
		t.Errorf("activate_set on the device store: %s", e.JSON())
	}

	base := ops.New(ops.Device, memstore.New(), registry())
	if e := call(t, base, "import", `{"bundle":`+text+`}`); e.Status != "ok" {
		t.Fatalf("import with no profile: %s", e.JSON())
	}
	refused := call(t, base, "open_context", `{"roots":["`+s.metadata+`"]}`)
	if refused.Status != "unsupported" || !slices.Equal(codes(refused), []string{"unsupported_target_kind"}) {
		t.Errorf("open_context with the root M and no profile: %s", refused.JSON())
	}
	if e := call(t, base, "activate_set", `{"set_id":"a","roots":["`+s.metadata+`"]}`); e.Status != "unsupported" ||
		!slices.Equal(codes(e), []string{"unsupported_target_kind"}) {
		t.Errorf("activate_set with the root M and no profile: %s", e.JSON())
	}
}

// The form of `with_filter_metadata` (FMD-EXP-1), and a store that does not declare the profile (FMD-PRF-1).
func TestFilterMetadataOptionForm(t *testing.T) {
	s := newMetadataStore(t, kinds.Profiles{kinds.FilterMetadataProfile: true})
	for _, c := range []struct{ fields, reason string }{
		{`,` + northFilter + `,"with_filter_metadata":"true"`, "field_type"},
		{`,` + northFilter + `,"with_filter_metadata":1`, "field_type"},
		{`,"with_filter_metadata":true`, "field_count"},
	} {
		e := s.export(t, c.fields)
		if e.Status != "failed" || !slices.Equal(codes(e), []string{c.reason}) || len(e.Items) != 0 {
			t.Errorf("export with %s: %s", c.fields, e.JSON())
		}
	}
	plain := s.export(t, `,`+northFilter)
	off := s.export(t, `,`+northFilter+`,"with_filter_metadata":false`)
	if plain.Status != "ok" || string(plain.JSON()) != string(off.JSON()) {
		t.Errorf("the value false changes the result:\n%s\n%s", plain.JSON(), off.JSON())
	}
	if got := ops.Strings(get(bundleOf(t, off), "roots")); !slices.Equal(got, []string{s.unit}) {
		t.Errorf("the roots with the value false are %v", got)
	}
	// A request with no filter can have the value false.
	if e := s.export(t, `,"with_filter_metadata":false`); e.Status != "ok" {
		t.Errorf("export with no filter and the value false: %s", e.JSON())
	}

	base := newMetadataStore(t, nil)
	for _, value := range []string{"true", "false"} {
		e := base.export(t, `,`+northFilter+`,"with_filter_metadata":`+value)
		if e.Status != "failed" || !slices.Equal(codes(e), []string{"field_type"}) {
			t.Errorf("export with the field %s and no profile: %s", value, e.JSON())
		}
	}
	if e := call(t, base.store, "open_context", `{"roots":["`+base.set+`"]}`); e.Status != "unsupported" ||
		!slices.Equal(codes(e), []string{"unsupported_target_kind"}) {
		t.Errorf("open_context with an OverlaySet root and no profile: %s", e.JSON())
	}
}

// An export with `with_filter_metadata` and `base_context` gives a delta bundle of the matched units and M
// (FMD-EXP-3, BUN-DLT-2). The bundle has no object of the base closure, and M stays a root. A device store
// with the base bundle imports the delta and filters the units again.
func TestExportWithFilterMetadataAndBase(t *testing.T) {
	declared := kinds.Profiles{kinds.FilterMetadataProfile: true}
	s := newMetadataStore(t, declared)
	opened := call(t, s.store, "open_context", `{"roots":["`+s.unit+`"]}`)
	if opened.Status != "ok" {
		t.Fatalf("open_context for the base: %s", opened.JSON())
	}
	baseContext := opened.Context.Str
	full := call(t, s.store, "export", `{"context":"`+baseContext+`","roots":["`+s.unit+`"]}`)
	if full.Status != "ok" {
		t.Fatalf("export of the base: %s", full.JSON())
	}
	before := s.objects()
	answer := s.export(t, `,`+northFilter+`,"with_filter_metadata":true,"base_context":"`+baseContext+`"`)
	if answer.Status != "ok" {
		t.Fatalf("export: %s", answer.JSON())
	}
	if after := s.objects(); !reflect.DeepEqual(after, before) {
		t.Error("the delta export changed the objects of the writer store")
	}
	bundle := bundleOf(t, answer)
	roots := []string{s.unit, s.metadata}
	slices.Sort(roots)
	if got := ops.Strings(get(bundle, "roots")); !slices.Equal(got, roots) {
		t.Errorf("the roots are %v, not the matched unit and M: %v", got, roots)
	}
	if got := ops.Strings(get(bundle, "base")); !slices.Equal(got, []string{s.unit}) {
		t.Errorf("the base is %v", got)
	}
	// The unit and its binding set are in the base closure. The delta has only M and the overlay.
	want := []string{s.metadata, s.north}
	slices.Sort(want)
	var got []string
	for _, i := range answer.Items {
		got = append(got, itemField(t, i, "ref").Str)
		if itemField(t, i, "matched").Bool {
			t.Errorf("the item of %s has matched true", got[len(got)-1])
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("the items are %v, not M and the overlay: %v", got, want)
	}
	if n := len(get(bundle, "descriptors").Arr); n != len(want) {
		t.Errorf("the delta bundle has %d descriptors", n)
	}

	device := ops.New(ops.Device, memstore.New(), registry())
	device.Profiles = declared
	delta := `{"bundle":` + string(canon.Canonical(bundle)) + `}`
	if e := call(t, device, "import", delta); e.Status == "ok" {
		t.Errorf("import of the delta with no base: %s", e.JSON())
	}
	if e := call(t, device, "import", `{"bundle":`+string(canon.Canonical(bundleOf(t, full)))+`}`); e.Status != "ok" {
		t.Fatalf("import of the base: %s", e.JSON())
	}
	if e := call(t, device, "import", delta); e.Status != "ok" {
		t.Fatalf("import of the delta: %s", e.JSON())
	}
	rootList := `["` + strings.Join(roots, `","`) + `"]`
	read := call(t, device, "open_context", `{"roots":`+rootList+`}`)
	if read.Status != "ok" {
		t.Fatalf("open_context on the device store: %s", read.JSON())
	}
	listed := call(t, device, "list_items", `{"context":"`+read.Context.Str+`","kinds":["knowledge-unit"],`+northFilter+`}`)
	if listed.Status != "ok" || len(listed.Items) != 1 || itemField(t, listed.Items[0], "ref").Str != s.unit {
		t.Errorf("list_items on the device store: %s", listed.JSON())
	}
}
