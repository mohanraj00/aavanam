package storagetest

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"math/big"
	"math/rand/v2"
	"regexp"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/text"
	"github.com/mohanraj00/aavanam/backend/internal/transfer"
)

// FilterRegistry returns the registry of Registry with the other operations of FilterPaths.
func FilterRegistry() *ops.Registry {
	r := Registry()
	r.Handle("search_text", text.SearchText)
	r.Handle("export", transfer.Export)
	return r
}

type filterOverlay struct {
	tier   string
	values object
}

// FilterContent has the roots and the expected overlay and artifact links of the filter test.
type FilterContent struct {
	SearchContent
	base, layer map[string][]filterOverlay
	artifacts   map[string]string
	replacement string
}

// PutFilterContent writes a snapshot, a layer and an index for FilterPaths and FilterAllocations.
func PutFilterContent(t *testing.T, writer *ops.Store, count int) FilterContent {
	t.Helper()
	writer.Profiles = searchProfiles
	content := FilterContent{
		SearchContent: SearchContent{dimensions: 2},
		base:          map[string][]filterOverlay{},
		layer:         map[string][]filterOverlay{},
		artifacts:     map[string]string{},
	}
	addOverlay := func(table map[string][]filterOverlay, subject, tier string, values object) string {
		table[subject] = append(table[subject], filterOverlay{tier, values})
		return writeObject(t, writer, object{"kind": "overlay", "subject": subject, "origin": "sample",
			"precedence": tier, "values": values})
	}
	overlaySets := func(refs []string) []string {
		return []string{writeObject(t, writer, object{"kind": "overlay-set", "members": refs})}
	}
	unit := func(n int, artifact string) string {
		set := writeObject(t, writer, object{"kind": "binding-set", "parameters": object{"n": n}})
		desc := object{"kind": "knowledge-unit", "binding_set": set, "narratives": []string{artifact}}
		if n%7 != 0 {
			desc["logical_id"] = fmt.Sprintf("unit-%03d", n%count)
		}
		ref := writeObject(t, writer, desc)
		content.artifacts[ref] = artifact
		return ref
	}
	var units, base, layer, replacements []string
	var firstArtifact string
	vectors := map[string][]int8{}
	for n := range count {
		data := []byte(fmt.Sprintf("alpha alpha unit%d", n))
		artifact := writeObject(t, writer, object{"kind": "artifact", "artifact_type": "sample/note/v1",
			"payload": object{"digest": jsontext.Digest(data), "media_type": "text/plain", "size": len(data)}}, data)
		if n == 0 {
			firstArtifact = artifact
		}
		if n == count-1 {
			artifact = firstArtifact // Two units can give one artifact different outcomes.
		}
		ref := unit(n, artifact)
		units = append(units, ref)
		vectors[ref] = []int8{int8(n%5 - 2), int8(n%3 - 1)}
		tag := []string{"red", "blue"}[n%2]
		values := object{"tag": tag, "tags": []any{tag, []string{"nested"}}, "low": "1", "high": "5"}
		switch n % 9 {
		case 0:
			continue // All keys are absent.
		case 1:
			delete(values, "high")
			delete(values, "tags")
		case 2:
			values["tag"], values["tags"] = nil, nil
		case 3:
			values["low"], values["high"], values["tags"] = 1, "bad", true
		case 4:
			values["low"], values["high"] = object{"no_bound": true}, object{"no_bound": true}
		case 5:
			base = append(base, addOverlay(content.base, ref, "second", object{"tag": "green", "tags": "green"}))
		case 6:
			values["tags"] = tag
		case 7:
			values["low"], values["high"] = "2026-01-01", "2026-02-01"
		}
		base = append(base, addOverlay(content.base, ref, "first", values))
		switch n {
		case 2:
			replacement := unit(count+n, artifact)
			content.replacement = replacement
			replacements = append(replacements, replacement)
			layer = append(layer, addOverlay(content.layer, replacement, "layer",
				object{"tag": "red", "tags": []string{"red"}, "low": "1", "high": "5"}))
		case 4:
			layer = append(layer, addOverlay(content.layer, ref, "layer", object{"tag": "blue", "tags": []string{"blue"}}))
		}
	}
	e := callObject(t, writer, "create_snapshot", object{"collection": "c", "units": units, "overlay_sets": overlaySets(base)})
	if e.Status != "ok" {
		t.Fatalf("create_snapshot: %s", e.JSON())
	}
	content.Snapshot = e.Items[0].Fields[0].Val.Str
	content.Layer = writeObject(t, writer, object{"kind": "layer", "base": "c", "scope": "north",
		"units": replacements, "overlay_sets": overlaySets(layer)})
	data := records(vectors)
	content.Index = writeObject(t, writer, vectorIndex(content.Snapshot, "m1", content.dimensions, data), data)
	return content
}

func filterField(v jsontext.Value, name string) jsontext.Value {
	value, _ := v.Get(name)
	return value
}

func filterValue(t *testing.T, value any) jsontext.Value {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	parsed, formError := jsontext.Parse(data, jsontext.Strict)
	if formError != nil {
		t.Fatal(formError)
	}
	return parsed
}

var decimal = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?$`)

// filterBound reads the types of DAT-DEC-1, DAT-DAY-1 and DAT-LIM-1. Nil is an open end.
func filterBound(kind string, value jsontext.Value) (*big.Rat, bool) {
	if value.Kind == jsontext.Object && len(value.Obj) == 1 && filterField(value, "no_bound").Bool {
		return nil, true
	}
	if value.Kind != jsontext.String {
		return nil, false
	}
	if kind == "decimal" {
		if len(value.Str) > 64 || !decimal.MatchString(value.Str) {
			return nil, false
		}
		return new(big.Rat).SetString(value.Str)
	}
	date, err := time.Parse("2006-01-02", value.Str)
	return new(big.Rat).SetInt64(date.Unix()), err == nil && date.Year() > 0 && date.Format("2006-01-02") == value.Str
}

// evaluateFilter applies DSC-FLT-9 and DSC-FLT-10 to the fixture overlays. It makes all failure
// items before the caller takes a window.
func evaluateFilter(t *testing.T, ref string, overlays []filterOverlay, flt jsontext.Value, seen map[string]int) (bool, envelope.Item) {
	equal := func(a, b jsontext.Value) bool { return bytes.Equal(canon.Canonical(a), canon.Canonical(b)) }
	fail := func(code string, count int) (bool, envelope.Item) {
		seen[code]++
		return false, envelope.Refused(slices.Repeat([]string{code}, count), ref)
	}
	equals, contains, ranges := filterField(flt, "equals").Obj, filterField(flt, "contains_any").Obj, filterField(flt, "ranges").Arr
	keys := map[string]bool{}
	for _, terms := range [][]jsontext.Member{equals, contains} {
		for _, term := range terms {
			keys[term.Key] = true
		}
	}
	for _, r := range ranges {
		keys[filterField(r, "lower").Str], keys[filterField(r, "upper").Str] = true, true
	}
	values := map[string]jsontext.Value{}
	precedence := ops.Strings(filterField(flt, "precedence"))
	absent, conflicts, missing := 0, 0, 0
	for key := range keys {
		rank := len(precedence) + 1
		var candidates []jsontext.Value
		var lowerTiers []jsontext.Value
		for _, overlay := range overlays {
			value, exists := overlay.values[key]
			if !exists {
				continue
			}
			tier := slices.Index(precedence, overlay.tier)
			if tier < 0 {
				tier = len(precedence)
			}
			parsed := filterValue(t, value)
			switch {
			case tier < rank:
				lowerTiers = append(lowerTiers, candidates...)
				rank, candidates = tier, []jsontext.Value{parsed}
			case tier == rank:
				candidates = append(candidates, parsed)
			default:
				lowerTiers = append(lowerTiers, parsed)
			}
		}
		if len(candidates) == 0 {
			absent++
			continue
		}
		value := candidates[0]
		if slices.ContainsFunc(lowerTiers, func(other jsontext.Value) bool { return !equal(value, other) }) {
			seen["precedence selects a value"]++
		}
		for _, other := range candidates[1:] {
			if !equal(value, other) {
				conflicts++
				break
			}
		}
		if value.Kind == jsontext.Null {
			missing++
		}
		values[key] = value
	}
	switch absent {
	case 0:
		seen["no absent keys"]++
	case len(keys):
		seen["all keys absent"]++
	default:
		seen["some keys absent"]++
	}
	switch {
	case absent > 0:
		return fail("no_metadata", absent)
	case conflicts > 0:
		return fail("overlay_conflict", conflicts)
	case missing > 0:
		return fail("missing_value", missing)
	}

	wrong, matches := 0, true
	for _, term := range equals {
		matches = matches && equal(values[term.Key], term.Val)
	}
	for _, term := range contains {
		seen["contains_any checked"]++
		applied := values[term.Key]
		rightType, found := applied.Kind == jsontext.Array, false
		for _, option := range term.Val.Arr {
			rightType = rightType || option.Kind == applied.Kind
			found = found || equal(applied, option)
			for _, entry := range applied.Arr {
				found = found || equal(entry, option)
			}
		}
		if !rightType {
			wrong++
			seen["contains_any wrong type"]++
		}
		matches = matches && found
	}
	for _, r := range ranges {
		kind := filterField(r, "type").Str
		lower, lowerOK := filterBound(kind, values[filterField(r, "lower").Str])
		upper, upperOK := filterBound(kind, values[filterField(r, "upper").Str])
		if !lowerOK {
			wrong++
		}
		if !upperOK {
			wrong++
		}
		if !lowerOK || !upperOK {
			seen["range wrong type"]++
			continue
		}
		if lower == nil || upper == nil {
			seen["no-bound value"]++
		}
		point, _ := filterBound(kind, filterField(r, "value"))
		if filterField(r, "match").Str == "contains" {
			matches = matches && (lower == nil || lower.Cmp(point) <= 0) && (upper == nil || point.Cmp(upper) < 0)
		} else {
			start, _ := filterBound(kind, filterField(r, "start"))
			end, _ := filterBound(kind, filterField(r, "end"))
			if lower != nil && start.Cmp(lower) < 0 {
				start = lower
			}
			if upper != nil && end.Cmp(upper) > 0 {
				end = upper
			}
			matches = matches && start.Cmp(end) < 0
		}
	}
	if wrong > 0 {
		return fail("value_type", wrong)
	}
	return matches, envelope.Item{}
}

type filterRequest struct {
	operation string
	request   object // The request without the filter or the window.
	filter    object
	offset    int
	limit     int // Zero means no limit.
	layered   bool
}

func filterContexts(t *testing.T, store *ops.Store, content FilterContent) [2]string {
	t.Helper()
	store.Profiles = searchProfiles
	requests := []object{{"roots": []string{content.Index}},
		{"roots": []string{content.Snapshot}, "layer": object{"ref": content.Layer, "scope": "north"}, "indexes": []string{content.Index}}}
	var ids [2]string
	for i, request := range requests {
		e := callObject(t, store, "open_context", request)
		if e.Status != "ok" {
			t.Fatalf("open_context: %s", e.JSON())
		}
		ids[i] = e.Context.Str
	}
	return ids
}

func filterRequests(ids [2]string, content FilterContent, random *rand.Rand, each func(filterRequest)) {
	rangeOf := func(kind, match string, values object) object {
		values["lower"], values["upper"], values["type"], values["match"] = "low", "high", kind, match
		return values
	}
	for _, operation := range []string{"list_items", "semantic_search", "search_text", "export"} {
		for n := range 128 {
			request := object{"context": ids[n%2]}
			offset, limit := 0, 0
			if operation != "export" {
				offset = []int{0, 0, 1, 3, 15, 100}[random.IntN(6)]
				limit = []int{0, 0, 1, 3, 8, 100}[random.IntN(6)]
			}
			switch operation {
			case "list_items":
				request["kinds"] = []string{"knowledge-unit"}
			case "semantic_search":
				request["index"], request["model"] = content.Index, "m1"
				request["vector"] = []int{random.IntN(5) - 2, random.IntN(5) - 2}
			case "search_text":
				request["query"] = []string{"alpha", "alpha alpha", "unit4"}[random.IntN(3)]
			case "export":
				request["roots"] = []string{content.Snapshot}
			}
			tag := []string{"red", "blue", "other"}[random.IntN(3)]
			flt := object{}
			switch random.IntN(6) {
			case 0:
				flt["equals"] = object{"tag": tag}
			case 1:
				flt["equals"] = object{"tag": tag, "absent": 1}
			case 2:
				flt["contains_any"] = object{"tags": []any{tag, []string{"nested"}}}
			case 3:
				flt["ranges"] = []object{rangeOf("decimal", "contains", object{"value": "3"})}
			case 4:
				flt["ranges"] = []object{rangeOf("date", "overlaps", object{"start": "2026-01-15", "end": "2026-02-03"})}
			case 5:
				flt["equals"] = object{"tag": tag}
				flt["contains_any"] = object{"tags": []string{tag}}
				flt["ranges"] = []object{rangeOf("decimal", "contains", object{"value": "1"}),
					rangeOf("decimal", "overlaps", object{"start": "3", "end": "6"})}
			}
			switch random.IntN(4) {
			case 0:
				flt["precedence"] = []string{"layer", "first", "second"}
			case 1:
				flt["precedence"] = []string{"second", "first", "layer", "second"}
			}
			each(filterRequest{operation, request, flt, offset, limit, n%2 == 1})
		}
	}
}

func (r filterRequest) fields() object {
	request := object{"filter": r.filter}
	for key, value := range r.request {
		request[key] = value
	}
	if r.offset > 0 {
		request["offset"] = r.offset
	}
	if r.limit > 0 {
		request["limit"] = r.limit
	}
	return request
}

type filterCheck struct {
	match bool
	bad   envelope.Item
}

func fullFilterRead(t *testing.T, store *ops.Store, r filterRequest, in envelope.Envelope,
	units []string, content FilterContent, checkUnit func(string) filterCheck, seen map[string]int) envelope.Envelope {
	if r.operation == "export" {
		return fullFilterExport(t, store, r, units, content, checkUnit, seen)
	}
	var items []envelope.Item
	last := ""
	for _, item := range in.Items {
		if item.Status != "ok" {
			items = append(items, item)
			continue
		}
		ref := filterField(item.Value(), "ref").Str
		var check filterCheck
		if r.operation == "search_text" {
			var hasUnit bool
			for _, unit := range units { // The unfiltered listing gives LIF-ITM-3 order.
				if content.artifacts[unit] != ref {
					continue
				}
				hasUnit = true
				other := checkUnit(unit)
				if other.match {
					check = other
					break
				}
				if check.bad.Status == "" && other.bad.Status != "" {
					check = other
				}
			}
			if !hasUnit {
				check.bad = envelope.Refused([]string{"no_metadata"}, ref)
			}
		} else {
			check = checkUnit(ref)
		}
		switch {
		case check.match:
			items = append(items, item)
		case check.bad.Status != "" && last != ref:
			items = append(items, check.bad)
		}
		last = ref
	}
	if r.offset > 0 {
		seen["offset"]++
	}
	items = items[min(r.offset, len(items)):]
	if r.limit == 0 {
		seen["no limit"]++
	}
	bounded := r.limit > 0 && len(items) > r.limit
	if bounded {
		seen["limit stops the list"]++
		items = items[:r.limit]
	}
	status, reasons := envelope.Summary(items, true)
	if bounded { // STS-ENV-3 rules 2 and 3.
		switch status {
		case "ok", "partial":
			status, reasons = "partial", append([]envelope.Reason{{Code: "bounds_reached"}}, reasons...)
			seen["bounds_reached"]++
		default:
			status, reasons, items = "failed", []envelope.Reason{{Code: "incomplete_result"}}, nil
			seen["incomplete_result"]++
		}
	}
	return envelope.New(jsontext.S(r.operation), status, reasons...).WithItems(items).WithContext(r.request["context"].(string))
}

func fullFilterExport(t *testing.T, store *ops.Store, r filterRequest, units []string,
	content FilterContent, checkUnit func(string) filterCheck, seen map[string]int) envelope.Envelope {
	var matched []string
	var failed []envelope.Item
	statuses := map[string]bool{}
	for _, ref := range units {
		roots := r.request["roots"].([]string)
		if !slices.Contains(roots, ref) && (!slices.Contains(roots, content.Snapshot) || ref == content.replacement) {
			continue
		}
		check := checkUnit(ref)
		if check.bad.Status != "" {
			failed = append(failed, check.bad)
			statuses[check.bad.Status] = true
		}
		if check.match {
			matched = append(matched, ref)
		}
	}
	slices.Sort(matched)
	context := r.request["context"].(string)
	if len(failed) > 0 {
		if len(statuses) > 1 {
			seen["mixed export statuses"]++
		}
		slices.SortFunc(failed, func(a, b envelope.Item) int {
			return cmp.Compare(a.Reasons[0].Refs[0], b.Reasons[0].Refs[0])
		})
		status, reasons := envelope.FirstStatus(failed)
		seen["export "+status]++
		return envelope.New(jsontext.S("export"), status, reasons...).WithItems(nil).WithContext(context)
	}
	if len(matched) == 0 {
		seen["export no_match"]++
		return envelope.New(jsontext.S("export"), "unresolved", envelope.R("no_match", r.request["roots"].([]string)...)).
			WithItems(nil).WithContext(context)
	}
	seen["export ok"]++
	plain := callObject(t, store, "export", object{"context": context, "roots": matched})
	if plain.Status != "ok" {
		t.Fatalf("export of the matching roots: %s", plain.JSON())
	}
	for i, item := range plain.Items {
		ref := filterField(item.Value(), "ref").Str
		plain.Items[i].Fields = append(item.Fields, jsontext.M("matched", jsontext.B(slices.Contains(matched, ref))))
	}
	bundle := filterField(plain.Value(), "bundle")
	bundle.Obj = append(bundle.Obj, jsontext.M("filter", filterValue(t, r.filter)))
	plain.Fields = []jsontext.Member{jsontext.M("bundle", bundle)}
	return plain
}

// FilterPaths compares random filtered requests with the full evaluation of DSC-FLT-9 and DSC-FLT-10.
func FilterPaths(t *testing.T, store *ops.Store, content FilterContent) {
	t.Helper()
	ids := filterContexts(t, store, content)
	units := map[string][]string{}
	for _, id := range ids {
		plain := callObject(t, store, "list_items", object{"context": id, "kinds": []string{"knowledge-unit"}})
		if plain.Status != "ok" {
			t.Fatalf("unfiltered list_items: %s", plain.JSON())
		}
		for _, item := range plain.Items {
			units[id] = append(units[id], filterField(item.Value(), "ref").Str)
		}
	}
	coverage := map[string]map[string]int{}
	random := rand.New(rand.NewPCG(302, 1))
	filterRequests(ids, content, random, func(r filterRequest) {
		id := r.request["context"].(string)
		if coverage[r.operation] == nil {
			coverage[r.operation] = map[string]int{}
		}
		seen := coverage[r.operation]
		if r.layered {
			seen["layered context"]++
		}
		var plain envelope.Envelope
		switch r.operation {
		case "export":
			// Include single roots for successful exports, no-match results and single-status failures.
			if random.IntN(2) == 0 {
				r.request["roots"] = []string{units[id][random.IntN(len(units[id]))]}
			}
		default:
			plain = callObject(t, store, r.operation, r.request)
			if plain.Status != "ok" {
				t.Fatalf("unfiltered %s: %s", r.operation, plain.JSON())
			}
		}
		checked := map[string]filterCheck{}
		flt := filterValue(t, r.filter)
		checkUnit := func(ref string) filterCheck {
			if check, ok := checked[ref]; ok {
				return check
			}
			overlays := content.base[ref]
			if r.layered {
				overlays = append(slices.Clone(overlays), content.layer[ref]...)
			}
			match, bad := evaluateFilter(t, ref, overlays, flt, seen)
			check := filterCheck{match, bad}
			checked[ref] = check
			return check
		}
		want := fullFilterRead(t, store, r, plain, units[id], content, checkUnit, seen).JSON()
		if got := callObject(t, store, r.operation, r.fields()).JSON(); !bytes.Equal(got, want) {
			t.Fatalf("%s with filter %v, request %v, offset %d, limit %d:\n got  %s\n want %s",
				r.operation, r.filter, r.request, r.offset, r.limit, got, want)
		}
	})
	for op, seen := range coverage {
		cases := []string{"layered context", "no absent keys", "some keys absent", "all keys absent", "no_metadata", "overlay_conflict",
			"missing_value", "value_type", "contains_any checked", "contains_any wrong type", "range wrong type", "no-bound value", "precedence selects a value"}
		if op == "export" {
			cases = append(cases, "mixed export statuses", "export incompatible", "export ambiguous", "export unresolved", "export no_match", "export ok")
		} else {
			cases = append(cases, "no limit", "limit stops the list", "offset", "bounds_reached", "incomplete_result")
		}
		for _, name := range cases {
			if seen[name] == 0 {
				t.Errorf("%s had no case of %s", op, name)
			}
		}
		t.Logf("%s coverage: %v", op, seen)
	}
}

// FilterAllocations measures the allocated bytes of one call after a first call. Each filter check
// has 4096 absent keys. A bounded page with only failed checks gives no items (STS-ENV-3 rule 3).
func FilterAllocations(t *testing.T, store *ops.Store) {
	t.Helper()
	content := PutFilterContent(t, store, 160)
	id := filterContexts(t, store, content)[0]
	equals := object{}
	for n := range 4096 {
		equals[fmt.Sprintf("absent-%04d", n)] = "red"
	}
	for _, op := range []string{"list_items", "semantic_search", "search_text"} {
		t.Run(op, func(t *testing.T) {
			request := object{"context": id}
			switch op {
			case "list_items":
				request["kinds"] = []string{"knowledge-unit"}
			case "semantic_search":
				request["index"], request["model"], request["vector"] = content.Index, "m1", []int{0, 0}
			case "search_text":
				request["query"] = "alpha"
			}
			r := filterRequest{op, request, object{"equals": equals}, 1, 2, false}
			input, err := json.Marshal(r.fields())
			if err != nil {
				t.Fatal(err)
			}
			ctx, operation := t.Context(), jsontext.S(op)
			want := envelope.New(operation, "failed", envelope.R("incomplete_result")).WithItems(nil).WithContext(id).JSON()
			if got := store.Call(ctx, operation, input).JSON(); !bytes.Equal(got, want) {
				t.Fatalf("first call: got %s, want %s", got, want)
			}
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			got := store.Call(ctx, operation, input)
			runtime.ReadMemStats(&after)
			if !bytes.Equal(got.JSON(), want) {
				t.Fatalf("measured call: got %s, want %s", got.JSON(), want)
			}
			size := after.TotalAlloc - before.TotalAlloc
			// The unchanged code allocates more than three times this bound.
			// The changed code allocates less than one third of this bound.
			const bound = 20 << 20
			t.Logf("allocated %d bytes, bound %d", size, bound)
			if size > bound {
				t.Errorf("allocated %d bytes, more than %d", size, bound)
			}
		})
	}
}
