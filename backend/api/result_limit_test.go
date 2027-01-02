package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mohanraj00/aavanam/backend/api"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/storagetest"
	"github.com/mohanraj00/aavanam/backend/internal/budget"
)

type fields = map[string]any

const escaped = "sample\"\\\n"

func requestJSON(t *testing.T, value any) []byte {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

type resultFixture struct {
	store                    *ops.Store
	context, index, snapshot string
	resource, other          string
}

func (f resultFixture) call(t *testing.T, name string, body []byte) envelope.Envelope {
	t.Helper()
	result := f.store.Call(context.Background(), jsontext.S(name), body)
	if result.Status != "ok" {
		t.Fatalf("%s: %.800s", name, result.JSON())
	}
	return result
}

func (f resultFixture) put(t *testing.T, desc fields, data ...string) string {
	t.Helper()
	desc["descriptor_profile"] = kinds.BaseProfile
	e := f.call(t, "put", []byte(storagetest.Put([]string{string(requestJSON(t, desc))}, data...)))
	return e.Items[0].Fields[0].Val.Str
}

func resultPayload(data, media string) fields {
	return fields{"digest": jsontext.Digest([]byte(data)), "media_type": media, "size": len(data)}
}

func newResultFixture(t *testing.T, unitCount, rowCount int) resultFixture {
	t.Helper()
	f := resultFixture{store: ops.New(ops.Writer, memstore.New(), registry())}
	f.store.Profiles = kinds.Profiles{kinds.IndexProfile: true}
	put := func(desc fields, data ...string) string {
		t.Helper()
		return f.put(t, desc, data...)
	}
	schemaText := "{}"
	schema := put(fields{"kind": "schema", "schema_profile": "sample/schema/v1",
		"payload": resultPayload(schemaText, "application/json")}, schemaText)
	resource := func(id string, lower, upper any) string {
		t.Helper()
		columns := []string{"key", "lower", "upper", escaped}
		rows := make([][]any, rowCount)
		for n := range rows {
			rows[n] = []any{n, lower, upper, fields{escaped: []any{true, false, nil, 1.25, escaped}}}
		}
		data := string(requestJSON(t, fields{"columns": columns, "key": []string{"key"}, "rows": rows}))
		return put(fields{"kind": "data-resource", "logical_id": id, "data_profile": "aavanam/table/v1",
			"schema": schema, "payload": resultPayload(data, "application/json")}, data)
	}
	f.resource = resource("one", "0", "2")
	f.other = resource("two", nil, nil)

	var units []string
	bindings := put(fields{"kind": "binding-set",
		"bindings": fields{"one": f.resource, "two": f.other}})
	for n := range unitCount {
		data := fmt.Sprintf("term %d", n)
		note := put(fields{"kind": "artifact", "artifact_type": "note", "payload": resultPayload(data, "text/plain")}, data)
		id := fmt.Sprintf("unit-%03d", n)
		if n == 0 {
			id += escaped
		}
		units = append(units, put(fields{"kind": "knowledge-unit", "binding_set": bindings,
			"logical_id": id, "narratives": []string{note}}))
	}
	overlay := put(fields{"kind": "overlay", "subject": units[0], "origin": "sample", "values": fields{"tag": escaped}})
	overlays := put(fields{"kind": "overlay-set", "members": []string{overlay}})
	slices.Sort(units)
	f.snapshot = put(fields{"kind": "snapshot", "collection": "sample", "units": units, "overlay_sets": []string{overlays}})
	f.index = put(fields{"kind": "retrieval-index", "snapshot": f.snapshot, "method": kinds.HashedTerms,
		"parameters": fields{"dimensions": 65536}})

	e := f.call(t, "open_context", requestJSON(t, fields{"roots": []string{f.snapshot, f.index}}))
	f.context = e.Context.Str
	return f
}

func (f resultFixture) repeatedTextRequest(t *testing.T, matches, snapshots int) fields {
	t.Helper()
	data := strings.Repeat("term ", matches)
	note := f.put(t, fields{"kind": "artifact", "artifact_type": "note", "payload": resultPayload(data, "text/plain")}, data)
	bindings := f.put(t, fields{"kind": "binding-set", "bindings": fields{"one": f.resource}})
	unit := f.put(t, fields{"kind": "knowledge-unit", "logical_id": "text", "binding_set": bindings, "narratives": []string{note}})
	roots := make([]string, snapshots)
	for n := range roots {
		roots[n] = f.put(t, fields{"kind": "snapshot", "collection": fmt.Sprintf("text-%03d", n), "units": []string{unit}})
	}
	e := f.call(t, "open_context", requestJSON(t, fields{"roots": roots}))
	return fields{"context": e.Context.Str, "query": "term"}
}

// addHistory writes publication records to the catalog. A missing first head models LIF-HST-6.
func (f resultFixture) addHistory(count int, firstHead string) {
	f.store.Storage.Session(context.Background()).Update(func(tx ops.Tx) {
		previous := tx.Heads([]string{"sample"})["sample"]
		first := len(tx.Publications("sample"))
		for n := range count {
			head := f.snapshot
			if n == 0 {
				head = firstHead
			}
			tx.Publish(ops.Publication{Collection: "sample", Candidate: fmt.Sprintf("candidate-%03d", first+n),
				PreviousHead: previous, Head: head})
			previous = head
		}
	})
}

func (f resultFixture) renderChecksRequest(t *testing.T, count int) fields {
	t.Helper()
	checks := make([]string, count)
	for n := range checks {
		checks[n] = f.put(t, fields{"kind": "check", "subject": f.resource, "check_profile": "sample/check/v1",
			"outcome": "pass", "origin": "sample", "scope": fields{"number": n, "detail": strings.Repeat("sample ", 128)}})
	}
	set := f.put(t, fields{"kind": "relation-set", "members": checks})
	snapshot := f.put(t, fields{"kind": "snapshot", "collection": "checks", "relation_sets": []string{set}})
	e := f.call(t, "open_context", requestJSON(t, fields{"roots": []string{snapshot}}))
	return fields{"context": e.Context.Str, "roots": []string{f.resource}}
}

func (f resultFixture) config(limit int64) api.Config {
	return api.Config{Store: func() *ops.Store { return f.store }, MaxResultBytes: limit}
}

func recordResult(h http.Handler, method, path string, body []byte) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	h.ServeHTTP(response, httptest.NewRequest(method, path, bytes.NewReader(body)))
	return response
}

func readResult(t *testing.T, config api.Config, name string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	response := recordResult(api.Read(config), http.MethodPost, "/v1/op/"+name, body)
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("%s: HTTP %d %s", name, response.Code, response.Body)
	}
	return response
}

// NET-LIM-3: the full envelope fits at its exact size. One byte less gives the stopped envelope.
func TestResultLimitExactBytes(t *testing.T) {
	f := newResultFixture(t, 2, 3)
	for _, tc := range []struct {
		name string
		body fields
	}{
		{"list_items", fields{"context": f.context, "kinds": []string{"knowledge-unit"}}},
		{"query_data", fields{"context": f.context, "resources": []string{f.resource}}},
		{"read_many", fields{"context": f.context, "refs": []string{f.resource, f.snapshot, f.resource}}},
		{"read_many", fields{"context": f.context, "refs": []string{f.resource, f.snapshot, f.resource}, "descriptors_only": true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := requestJSON(t, tc.body)
			full := readResult(t, f.config(0), tc.name, request)
			if text(parse(t, full.Body.String()), "status") != "ok" {
				t.Fatalf("want a complete result, got %s", full.Body)
			}
			size := int64(full.Body.Len())
			exact := readResult(t, f.config(size), tc.name, request)
			if !bytes.Equal(exact.Body.Bytes(), full.Body.Bytes()) {
				t.Fatalf("a result of %d bytes changed at its exact limit: %s", size, exact.Body)
			}
			stopped := readResult(t, f.config(size-1), tc.name, request)
			wantCall(t, stopped, tc.name, "failed", "incomplete_result")
			if got := text(parse(t, stopped.Body.String()), "context"); got != f.context {
				t.Fatalf("want context %q, got %q", f.context, got)
			}
		})
	}
}

// NET-LIM-4: a successful export and context changes keep their usual results at any limit.
func TestResultLimitExceptions(t *testing.T) {
	f := newResultFixture(t, 2, 3)
	request := requestJSON(t, fields{"context": f.context, "roots": []string{f.snapshot}})
	full := readResult(t, f.config(0), "export", request)
	limited := readResult(t, f.config(1), "export", request)
	if text(parse(t, full.Body.String()), "status") != "ok" || !bytes.Equal(full.Body.Bytes(), limited.Body.Bytes()) {
		t.Fatalf("want the complete export, got %s", limited.Body)
	}
	open := readResult(t, f.config(1), "open_context", requestJSON(t, fields{"roots": []string{f.snapshot}}))
	opened := parse(t, open.Body.String())
	if text(opened, "status") != "ok" || text(opened, "context") == "" {
		t.Fatalf("want a new read context, got %s", open.Body)
	}
	close := readResult(t, f.config(1), "close_context", requestJSON(t, fields{"context": text(opened, "context")}))
	wantCall(t, close, "close_context", "ok", "")
}

func TestResultLimitDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		get, started, release := holdCall()
		defer release()
		config := callConfig(1, map[string]ops.Handler{"get": get})
		config.MaxResultBytes = 1
		config.Deadline = time.Millisecond
		request := requestJSON(t, fields{"context": "ctx-sample", "refs": []string{}})
		response := readResult(t, config, "get", request)
		ready(t, started)
		wantCall(t, response, "get", "failed", "deadline_exceeded")
		if got := text(parse(t, response.Body.String()), "context"); got != "ctx-sample" {
			t.Fatalf("want the request context, got %q", got)
		}
	})
}

func TestResultLimitDescriptionAndWrite(t *testing.T) {
	f := newResultFixture(t, 2, 3)
	const prefix = `{"api":"aavanam-read/v1","api_minor":5,"deadline_ms":2000,"max_body_bytes":1000,`
	suffix := `"operations":["close_context","compare","context_bundle","coverage","evidence","export","get","impact","item_history","list_items",` +
		`"observations","open_context","publications","query_data","read","read_many","render","search","search_text","semantic_search","snapshot_changes","stale_inputs","stale_inputs_many"],` +
		fmt.Sprintf(`"profile":"aavanam/base/v1","profile_minor":%d,"read_many_max_descriptor_bytes":16777216,"read_many_max_payload_bytes":16777216,"read_many_max_refs":1000}`, kinds.ProfileMinor)
	for _, tc := range []struct {
		limit int64
		field string
	}{{0, ""}, {33554432, `"max_result_bytes":33554432,`}} {
		config := f.config(tc.limit)
		config.MaxBodyBytes, config.Deadline = 1000, 2*time.Second
		about := recordResult(api.Read(config), http.MethodGet, "/v1/about", nil)
		want := prefix + tc.field + suffix
		if about.Code != http.StatusOK || about.Header().Get("Content-Type") != "application/json" || about.Body.String() != want {
			t.Fatalf("the description: HTTP %d %s\n got  %s\n want %s", about.Code, about.Header().Get("Content-Type"), about.Body, want)
		}
	}
	request := requestJSON(t, fields{"context": f.context, "kinds": []string{"knowledge-unit"},
		"filter": fields{"equals": fields{"unknown": escaped}}})
	withLimit := recordResult(api.Write(f.config(1)), http.MethodPost, "/v1/op/list_items", request)
	withoutLimit := recordResult(api.Write(f.config(0)), http.MethodPost, "/v1/op/list_items", request)
	if withLimit.Code != http.StatusOK || !bytes.Equal(withLimit.Body.Bytes(), withoutLimit.Body.Bytes()) ||
		text(parse(t, withLimit.Body.String()), "status") != "unresolved" {
		t.Fatalf("the result limit changed a call on the write listener: %s", withLimit.Body)
	}
}

func equalsFilter(values fields) fields { return fields{"equals": values} }

func rangeClause() fields {
	return fields{"lower": "lower", "upper": "upper", "type": "decimal", "match": "contains", "value": "1"}
}

// NET-LIM-3 and NET-LIM-4: every limit gives the same bytes as the exact check on the original result.
// STS-ENV-3: the generated calls include success, mixed items and failures. Export cannot be partial.
func TestResultLimitLowerBound(t *testing.T) {
	f := newResultFixture(t, 2, 2)
	random := rand.New(rand.NewPCG(304, 22))
	for _, name := range []string{"list_items", "semantic_search", "search_text", "export", "query_data"} {
		t.Run(name, func(t *testing.T) {
			statuses := map[string]int{}
			escapes, stopped := 0, 0
			for _, mode := range random.Perm(9) {
				req := fields{"context": f.context}
				switch name {
				case "list_items":
					req["kinds"] = []string{"knowledge-unit"}
				case "semantic_search":
					req["index"], req["query"] = f.index, "term"
				case "search_text":
					req["query"] = "term"
				case "export":
					req["roots"] = []string{f.snapshot}
				case "query_data":
					req["resources"] = []string{f.resource, f.other}
				}
				count := 1 + random.IntN(3)
				missing := fields{}
				for n := range count {
					missing[fmt.Sprintf("%s%d", escaped, n)] = n
				}
				switch {
				case mode == 8:
					req["context"] = escaped // the failed envelope must escape the context
				case name == "query_data":
					switch mode % 4 {
					case 1:
						req["ranges"] = []fields{rangeClause()} // one ok item and one missing_value item
					case 2:
						req["where"] = missing // repeated unknown_column reasons
					case 3:
						req["metadata"] = missingKeys(count)
					default:
						req["offset"], req["limit"] = random.IntN(2), 1+random.IntN(2)
					}
				case mode%4 == 1:
					req["filter"] = equalsFilter(fields{"tag": escaped}) // one match, one failure
				case mode%4 == 2:
					req["filter"] = equalsFilter(missing) // all items fail
					if name != "export" && mode == 6 {
						req["limit"] = 1 // rule 3 discards the failed items
					}
				case mode%4 == 3 && name != "export":
					req["offset"], req["limit"] = random.IntN(2), 1
				}
				body := requestJSON(t, req)
				op := jsontext.S(name)
				full := f.store.Call(context.Background(), op, body)
				fullBytes := full.JSON()
				statuses[full.Status]++
				if bytes.Contains(fullBytes, []byte("\\n")) {
					escapes++
				}
				stopped += checkResultLimits(t, f, name, body, full)
			}
			t.Logf("statuses %v, escaped results %d, early stops %d", statuses, escapes, stopped)
			if statuses["ok"] == 0 || (name != "export" && statuses["partial"] == 0) ||
				statuses["unresolved"]+statuses["failed"] == 0 || escapes == 0 || stopped == 0 {
				t.Fatal("a required case did not occur")
			}
		})
	}
	t.Run("search_text_multiple_matches", func(t *testing.T) {
		body := requestJSON(t, f.repeatedTextRequest(t, 2, 2))
		full := f.call(t, "search_text", body)
		if len(full.Items) != 2 {
			t.Fatalf("want two matches, got %s", full.JSON())
		}
		first, second := full.Items[0].Value(), full.Items[1].Value()
		for _, match := range []jsontext.Value{first, second} {
			snapshots, _ := match.Get("snapshots")
			if len(snapshots.Arr) != 2 || text(match, "ref") != text(first, "ref") {
				t.Fatalf("want both snapshots for each match of one artifact, got %s", full.JSON())
			}
		}
		if checkResultLimits(t, f, "search_text", body, full) == 0 {
			t.Fatal("want an early stop")
		}
	})
	absent := jsontext.Digest([]byte("absent"))
	t.Run("item_history", func(t *testing.T) {
		body := requestJSON(t, fields{"collection": "sample", "logical_id": "unit-000" + escaped})
		f.addHistory(3, f.snapshot)
		full := f.call(t, "item_history", body)
		if len(full.Items) != 3 {
			t.Fatalf("want three publication records, got %s", full.JSON())
		}
		for _, i := range full.Items {
			revisions, _ := i.Value().Get("revisions")
			if len(revisions.Arr) != 1 {
				t.Fatalf("want one revision in each record, got %s", full.JSON())
			}
		}
		if checkResultLimits(t, f, "item_history", body, full) == 0 {
			t.Fatal("want an early stop")
		}
		f.addHistory(1, absent)
		partial := f.store.Call(context.Background(), jsontext.S("item_history"), body)
		if partial.Status != "partial" || len(partial.Items) != 4 || partial.Items[3].Status != "not_found" ||
			len(partial.Items[3].Reasons) != 1 || partial.Items[3].Reasons[0].Code != "unknown_ref" {
			t.Fatalf("want a not_found item for the absent snapshot, got %s", partial.JSON())
		}
		if checkResultLimits(t, f, "item_history", body, partial) == 0 {
			t.Fatal("want an early stop with the absent snapshot")
		}
	})
	t.Run("render", func(t *testing.T) {
		for _, tc := range []struct {
			status string
			roots  []string
			items  int
		}{
			{"ok", []string{f.resource}, 3},
			{"partial", []string{f.resource, absent}, 4},
			{"not_found", []string{absent}, 1},
		} {
			t.Run(tc.status, func(t *testing.T) {
				body := requestJSON(t, fields{"context": f.context, "roots": tc.roots})
				full := f.store.Call(context.Background(), jsontext.S("render"), body)
				if full.Status != tc.status || len(full.Items) != tc.items {
					t.Fatalf("want %s with %d items, got %s", tc.status, tc.items, full.JSON())
				}
				if checkResultLimits(t, f, "render", body, full) == 0 {
					t.Fatal("want an early stop")
				}
			})
		}
	})
}

// checkResultLimits compares an early stop with the exact byte check at each limit.
func checkResultLimits(t *testing.T, f resultFixture, name string, body []byte, full envelope.Envelope) int {
	t.Helper()
	op := jsontext.S(name)
	fullBytes := full.JSON()
	stopped := 0
	exempt := (name == "export" && full.Status == "ok") ||
		(full.Status == "failed" && len(full.Reasons) == 1 && full.Reasons[0].Code == "incomplete_result")
	stop := f.store.Stopped(name, body, "incomplete_result").JSON()
	for limit := int64(1); limit <= int64(len(fullBytes))+1; limit++ {
		want := fullBytes
		if int64(len(fullBytes)) > limit && !exempt {
			want = stop
		}
		ctx, cancel := context.WithCancel(budget.With(context.Background(), limit))
		early := f.store.Call(ctx, op, body).JSON()
		cancel()
		if bytes.Equal(early, stop) && !exempt {
			stopped++
		}
		if int64(len(early)) > limit && !exempt {
			early = stop
		}
		if !bytes.Equal(early, want) {
			t.Fatalf("at %d bytes for %s: got %s, want %s", limit, body, early, want)
		}
	}
	return stopped
}

func missingKeys(count int) []string {
	keys := make([]string, count)
	for n := range keys {
		keys[n] = fmt.Sprintf("key-%03d", n)
	}
	return keys
}

// The count of read_many is a lower bound of the result at each limit, also for a repeated entry and for an entry
// that is not `ok` (NET-LIM-3).
func TestResultLimitReadMany(t *testing.T) {
	f := newResultFixture(t, 1, 1)
	absent := jsontext.Digest([]byte("no object"))
	for _, refs := range [][]string{{f.snapshot}, {f.resource, f.snapshot, f.resource}, {f.resource, absent}, {absent, absent}} {
		for _, only := range []bool{false, true} {
			body := requestJSON(t, fields{"context": f.context, "refs": refs, "descriptors_only": only})
			full := f.store.Call(context.Background(), jsontext.S("read_many"), body)
			if stopped := checkResultLimits(t, f, "read_many", body, full); stopped == 0 {
				t.Errorf("the store did not stop early for %s", body)
			}
		}
	}
}

// The count of stale_inputs_many is a lower bound of the result at each limit, also for a repeated lock and for an
// item that is not `ok` (NET-LIM-3).
func TestResultLimitStaleInputsMany(t *testing.T) {
	f := newResultFixture(t, 1, 1)
	locked := f.store.Call(context.Background(), jsontext.S("build_inputs"), requestJSON(t, fields{"context": f.context,
		"inputs": []string{f.resource}, "consumer": "example/emitter", "completeness": "aavanam/closure-only/v1"}))
	lock := text(parse(t, string(locked.JSON())), "lock")
	absent := jsontext.Digest([]byte("no object"))
	for _, locks := range [][]string{{lock}, {lock, absent, lock}, {absent, absent}, {lock, f.resource}} {
		body := requestJSON(t, fields{"context": f.context, "locks": locks})
		full := f.store.Call(context.Background(), jsontext.S("stale_inputs_many"), body)
		if stopped := checkResultLimits(t, f, "stale_inputs_many", body, full); stopped == 0 {
			t.Errorf("the store did not stop early for %s", body)
		}
	}
}

// NET-LIM-4: the store stops before it allocates the full result.
func TestResultLimitAllocations(t *testing.T) {
	f := newResultFixture(t, 64, 160)
	textRequest := f.repeatedTextRequest(t, 512, 48)
	renderRequest := f.renderChecksRequest(t, 48)
	f.addHistory(48, f.snapshot)
	page := strings.Repeat("page ", 1<<18)
	large := f.put(t, fields{"kind": "artifact", "artifact_type": "note", "payload": resultPayload(page, "text/plain")}, page)
	unit := f.put(t, fields{"kind": "knowledge-unit", "logical_id": "large", "narratives": []string{large},
		"binding_set": f.put(t, fields{"kind": "binding-set", "bindings": fields{"one": f.resource}})})
	root := f.put(t, fields{"kind": "snapshot", "collection": "large", "units": []string{unit}})
	many := fields{"context": f.call(t, "open_context", requestJSON(t, fields{"roots": []string{root}})).Context.Str, "refs": []string{large}}
	missing := fields{}
	for _, key := range missingKeys(512) {
		missing[key] = 1
	}
	ranges := slices.Repeat([]fields{rangeClause()}, 64)
	resources := slices.Repeat([]string{f.resource}, 32)
	for _, tc := range []struct {
		label, name string
		request     fields
		status      string
	}{
		{"list failures", "list_items", fields{"kinds": []string{"knowledge-unit"}, "filter": equalsFilter(missing)}, "unresolved"},
		{"semantic failures", "semantic_search", fields{"index": f.index, "query": "term", "filter": equalsFilter(missing)}, "unresolved"},
		{"text failures", "search_text", fields{"query": "term", "filter": equalsFilter(missing)}, "unresolved"},
		{"export failures", "export", fields{"roots": []string{f.snapshot}, "filter": equalsFilter(missing)}, "unresolved"},
		{"query repeated reasons", "query_data", fields{"resources": []string{f.other}, "ranges": ranges}, "unresolved"},
		{"query rows", "query_data", fields{"resources": resources}, "ok"},
		{"text matches", "search_text", textRequest, "ok"},
		{"history records", "item_history", fields{"collection": "sample", "logical_id": "unit-000" + escaped}, "ok"},
		{"render entries", "render", renderRequest, "ok"},
		{"many payloads", "read_many", many, "ok"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			if _, ok := tc.request["context"]; !ok && tc.name != "item_history" {
				tc.request["context"] = f.context
			}
			body := requestJSON(t, tc.request)
			unlimited := context.Background()
			op := jsontext.S(tc.name)
			limit := int64(128)
			if tc.label == "query rows" {
				// One resource fits. The running count must also include the rows of later resources.
				single := requestJSON(t, fields{"context": f.context, "resources": []string{f.resource}})
				one := f.store.Call(unlimited, op, single)
				if one.Status != "ok" {
					t.Fatalf("want a complete result for one resource, got %s", one.Status)
				}
				limit = int64(len(one.JSON()))
			} else if tc.label == "render entries" {
				limit = 512 // The subject fits. A check of this subject exceeds the limit.
			}
			limited := budget.With(unlimited, limit)
			measure := func(ctx context.Context) (envelope.Envelope, uint64) {
				var before, after runtime.MemStats
				runtime.ReadMemStats(&before)
				e := f.store.Call(ctx, op, body)
				runtime.ReadMemStats(&after)
				return e, after.TotalAlloc - before.TotalAlloc
			}
			// Warm store caches before measuring. Serialize outside the measurement so the result tests
			// the allocations in the operation itself.
			f.store.Call(unlimited, op, body)
			full, fullBytes := measure(unlimited)
			early, earlyBytes := measure(limited)
			t.Logf("allocated %d bytes with no limit, %d bytes with the limit", fullBytes, earlyBytes)
			if full.Status != tc.status || fullBytes >= 100_000_000 || earlyBytes*3 > fullBytes {
				t.Fatalf("want status %s, under 100 MB with no limit, and at least a factor of 3, got %s",
					tc.status, full.Status)
			}
			if want := f.store.Stopped(tc.name, body, "incomplete_result").JSON(); !bytes.Equal(early.JSON(), want) {
				t.Fatalf("want the stopped envelope, got %s", early.JSON())
			}
		})
	}
}
