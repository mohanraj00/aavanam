package devicetest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/mohanraj00/aavanam/backend/conformance"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/reference/device"
)

// DEV-OUT-4, PUB-HED-5 and BUN-RO-2: a saved output catalog survives a reopen.
func TestReadOnlyOutputCatalog(t *testing.T) {
	dir := copyReleaseDevice(t)
	var bundle struct {
		Roots       []string
		Descriptors []string
	}
	releaseFile(t, &bundle, "bundles", "x1.json")
	snapshot := bundle.Roots[0]
	var artifact string
	for _, descriptor := range bundle.Descriptors {
		var shape struct{ Kind string }
		if err := json.Unmarshal([]byte(descriptor), &shape); err != nil {
			t.Fatal(err)
		}
		if shape.Kind == "artifact" {
			artifact = digest([]byte(descriptor))
		}
	}
	deviceBefore := fileDigests(t, dir)[0]

	reader, closePair := openPair(t, dir, false)
	output := reader.Output
	const policy = "sample/receipt/v1"
	output.Accept(policy, func(context.Context, string, string, string) ops.Decision { return ops.Accepted })
	request := fields{"snapshot": snapshot, "policy": policy, "expected_head": nil}
	created := call(t, output, "create_candidate", request, "ok")
	candidate, _ := created.Items[0].Value().Get("candidate")
	receipt := put(t, output, fields{"kind": "receipt", "producer": "sample/validator", "subjects": []string{artifact}},
		[]byte("Sample acceptance receipt."))
	publish := fields{"candidate": candidate.Str, "receipt": receipt}
	call(t, output, "publish", publish, "ok")
	closePair()

	if fileDigests(t, dir)[0] != deviceBefore {
		t.Fatal("publication changed the device file (DEV-OUT-2)")
	}
	reader, closePair = openPair(t, dir, false)
	result := call(t, reader.Output, "publish", publish, "ok")
	disposition, _ := result.Items[0].Value().Get("disposition")
	if disposition.Str != "already_published" {
		t.Fatalf("repeat publication = %s", result.JSON())
	}
	view := call(t, reader.Output, "open_context", fields{"heads": []string{"sample-manual"}}, "ok")
	if got := itemRef(t, view); got != snapshot {
		t.Fatalf("head = %q, want %q", got, snapshot)
	}
	closePair()

	before := fileDigests(t, dir)
	reader, closePair = openPair(t, dir, true)
	collection := fields{"collection": "sample-manual"}
	log := call(t, reader.Output, "publications", collection, "ok")
	if len(log.Items) != 1 {
		t.Fatalf("output publication log = %s, want one record", log.JSON())
	}
	head, _ := log.Items[0].Value().Get("head")
	if head.Str != snapshot {
		t.Fatalf("publication head = %q, want %q", head.Str, snapshot)
	}
	if log := call(t, reader, "publications", collection, "ok"); len(log.Items) != 0 {
		t.Fatalf("device publication log = %s, want no records", log.JSON())
	}
	refused := call(t, reader.Output, "publish", publish, "unsupported")
	if len(refused.Reasons) != 1 || refused.Reasons[0].Code != "read_only_mode" {
		t.Fatalf("read-only publication = %s", refused.JSON())
	}
	closePair()
	if fileDigests(t, dir) != before {
		t.Fatal("read-only access changed a database file (DEV-RO-1)")
	}
}

func openPair(t *testing.T, dir string, readOnly bool) (*ops.Store, func()) {
	t.Helper()
	open := device.Open
	if readOnly {
		open = device.OpenReadOnly
	}
	dev, out, err := open(dir)
	if err != nil {
		t.Fatal(err)
	}
	registry := conformance.Registry()
	reader := ops.New(ops.Device, dev, registry)
	reader.Output = ops.New(ops.Output, out, registry)
	return reader, func() {
		if err := out.Close(); err != nil {
			t.Error(err)
		}
		if err := dev.Close(); err != nil {
			t.Error(err)
		}
	}
}

// clearDerived plants the absence of optional derived rows (MIG-STG-4). It keeps the
// edges from typed references so a read can still walk the closure of each root.
func clearDerived(t *testing.T, dir string) {
	t.Helper()
	for _, name := range []string{device.DeviceFile, device.OutputFile} {
		dsn := url.URL{Scheme: "file", Path: filepath.Join(dir, name), RawQuery: "mode=rw"}
		db, err := sql.Open("sqlite", dsn.String())
		if err != nil {
			t.Fatal(err)
		}
		query := "DELETE FROM closures; DELETE FROM table_rows;"
		if name == device.DeviceFile {
			query += "INSERT INTO text_index(text_index) VALUES('delete-all'); DELETE FROM text_docs;"
		}
		_, err = db.Exec(query)
		closeErr := db.Close()
		if err != nil {
			t.Fatal(err)
		}
		if closeErr != nil {
			t.Fatal(closeErr)
		}
	}
}

// DEV-LAY-4: a usual-mode read follows the references of a context root with no closure rows.
func TestUsualReadsWithoutClosureRows(t *testing.T) {
	dir := t.TempDir()
	if err := device.Create(dir); err != nil {
		t.Fatal(err)
	}
	writer := ops.New(ops.Writer, memstore.New(), conformance.Registry())
	artifact := put(t, writer, fields{"kind": "artifact", "artifact_type": "sample/catalog-entry/v1"}, []byte("entry"))
	binding := put(t, writer, fields{"kind": "binding-set", "bindings": fields{"entry": artifact}}, nil)
	unit := put(t, writer, fields{"kind": "knowledge-unit", "binding_set": binding}, nil)
	reader, closePair := openPair(t, dir, false)
	call(t, reader, "import", fields{"bundle": exportBundle(t, writer, unit)}, "ok")
	contextID := openContext(t, reader, unit)
	closePair()
	clearDerived(t, dir)

	reader, closePair = openPair(t, dir, false)
	defer closePair()
	want := []string{artifact, binding, unit}
	slices.Sort(want)
	for _, test := range []readCase{
		{"get", "ok", fields{"context": contextID, "refs": want}},
		{"list_items", "ok", fields{"context": contextID}},
	} {
		result := call(t, reader, test.op, test.request, test.status)
		var got []string
		for _, item := range result.Items {
			ref, _ := item.Value().Get("ref")
			got = append(got, ref.Str)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s got members %v, want %v", test.op, got, want)
		}
	}
}

type readCase struct {
	op, status string
	request    fields
}

func compareReads(t *testing.T, dir string, usual, readOnly *ops.Store, before [2][32]byte, cases []readCase) {
	t.Helper()
	for _, test := range cases {
		t.Run(test.op, func(t *testing.T) {
			want := call(t, usual, test.op, test.request, test.status)
			got := call(t, readOnly, test.op, test.request, test.status)
			if !bytes.Equal(got.JSON(), want.JSON()) {
				t.Errorf("read-only result = %s\nusual result = %s", got.JSON(), want.JSON())
			}
			if after := fileDigests(t, dir); after != before {
				t.Errorf("%s changed a database file (BUN-RO-2)", test.op)
			}
		})
	}
}

// DEV-RO-1, BUN-RO-2 and BUN-RO-4: the reads use the context that release 0.6.0 saved.
func TestReadOnlyReleaseReads(t *testing.T) {
	var contexts map[string]map[string]string
	var bundle struct {
		Roots       []string `json:"roots"`
		Descriptors []string `json:"descriptors"`
	}
	releaseFile(t, &contexts, "device", "contexts.json")
	releaseFile(t, &bundle, "bundles", "x1.json")
	ref := map[string]string{}
	for _, descriptor := range bundle.Descriptors {
		var shape struct{ Kind string }
		if err := json.Unmarshal([]byte(descriptor), &shape); err != nil {
			t.Fatal(err)
		}
		ref[shape.Kind] = digest([]byte(descriptor))
	}
	snapshot, artifact := bundle.Roots[0], ref["artifact"]
	contextID := contexts["device"]["dc1"]
	collection := "sample-manual"
	cases := []readCase{
		{"get", "ok", fields{"context": contextID, "refs": []string{snapshot, artifact}}},
		{"read", "ok", fields{"context": contextID, "ref": artifact}},
		{"query_data", "unsupported", fields{"context": contextID, "resources": []string{artifact}}},
		{"search", "ok", fields{"context": contextID, "query": "artifact"}},
		{"search_text", "ok", fields{"context": contextID, "query": "seal"}},
		{"context_bundle", "ok", fields{"context": contextID, "roots": []string{snapshot}}},
		{"evidence", "ok", fields{"context": contextID, "subject": artifact}},
		{"coverage", "ok", fields{"context": contextID, "subject": artifact}},
		{"observations", "ok", fields{"context": contextID, "subject": artifact}},
		{"render", "ok", fields{"context": contextID, "roots": []string{artifact}}},
		{"compare", "ok", fields{"context": contextID, "before": artifact, "after": artifact,
			"selector": fields{"selector_profile": "aavanam/bytes/v1", "start": 15, "end": 19}}},
		{"impact", "ok", fields{"context": contextID, "changed": []string{artifact}}},
		{"publications", "ok", fields{"collection": collection}},
		{"export", "ok", fields{"context": contextID, "roots": []string{snapshot}}},
		{"snapshot_changes", "ok", fields{"before": snapshot, "after": snapshot}},
		{"item_history", "ok", fields{"collection": collection, "logical_id": "entry"}},
		{"list_items", "ok", fields{"context": contextID}},
		{"active_set", "ok", fields{}},
		{"removals", "unsupported", fields{}},
		{"producer_get", "unsupported", fields{}},
		{"producer_read", "unsupported", fields{}},
		{"producer_removals", "unsupported", fields{}},
	}
	for _, name := range []string{"release", "no-derived-rows"} {
		t.Run(name, func(t *testing.T) {
			usualDir, dir := copyReleaseDevice(t), copyReleaseDevice(t)
			if name == "no-derived-rows" {
				clearDerived(t, dir)
			}
			for _, file := range []string{device.DeviceFile, device.OutputFile} {
				if err := os.Chmod(filepath.Join(dir, file), 0o444); err != nil {
					t.Fatal(err)
				}
			}
			usual, closeUsual := openPair(t, usualDir, false)
			defer closeUsual()
			before := fileDigests(t, dir)
			readOnly, closeReadOnly := openPair(t, dir, true)
			compareReads(t, dir, usual, readOnly, before, cases)
			closeReadOnly()
			if after := fileDigests(t, dir); after != before {
				t.Error("the read-only open or close changed a database file (DEV-RO-1)")
			}
		})
	}
}

// BUN-RO-2: reads parse an uncached table on either store. A semantic search can read in an
// existing context of the retrieval index profile.
func TestReadOnlyTableAndIndex(t *testing.T) {
	dir := copyReleaseDevice(t)
	deviceStore, closePair := openPair(t, dir, false)
	writer := ops.New(ops.Writer, memstore.New(), conformance.Registry())
	declare(writer, deviceStore, deviceStore.Output)
	schema := put(t, writer, fields{"kind": "schema", "schema_profile": "sample/schema/v1"}, []byte("{}"))
	resource := put(t, writer, fields{"kind": "data-resource", "data_profile": "aavanam/table/v1", "schema": schema},
		[]byte(`{"columns":["part","interval_h"],"key":["part"],"rows":[["seal",500]]}`))
	binding := put(t, writer, fields{"kind": "binding-set", "bindings": fields{"table": resource}}, nil)
	unit := put(t, writer, fields{"kind": "knowledge-unit", "binding_set": binding}, nil)
	textUnit := putUnit(t, writer, "entry", "Check the seal.\n")
	snapshot := itemRef(t, call(t, writer, "create_snapshot", fields{"collection": catalog, "units": []string{unit, textUnit}}, "ok"))
	index := put(t, writer, fields{"kind": "retrieval-index", "snapshot": snapshot, "method": kinds.HashedTerms,
		"parameters": fields{"dimensions": 4096}}, nil)
	call(t, deviceStore, "import", fields{"bundle": exportBundle(t, writer, index)}, "ok")
	contexts := []string{openContext(t, deviceStore, index), openContext(t, deviceStore.Output, index)}
	closePair()
	usualDir := copyDevice(t, dir)
	clearDerived(t, dir)
	usual, closeUsual := openPair(t, usualDir, false)
	defer closeUsual()
	before := fileDigests(t, dir)
	readOnly, closeReadOnly := openPair(t, dir, true)
	declare(usual, usual.Output, readOnly, readOnly.Output)
	for n, stores := range [][2]*ops.Store{{usual, readOnly}, {usual.Output, readOnly.Output}} {
		id := contexts[n]
		compareReads(t, dir, stores[0], stores[1], before, []readCase{
			{"query_data", "ok", fields{"context": id, "resources": []string{resource}}},
			{"read", "ok", fields{"context": id, "ref": resource,
				"selector": fields{"selector_profile": "aavanam/row/v1", "index": 0}}},
			{"semantic_search", "ok", fields{"context": id, "index": index, "query": "seal"}},
			{"search_text", "ok", fields{"context": id, "query": "seal"}},
		})
	}
	closeReadOnly()
	if fileDigests(t, dir) != before {
		t.Error("a read or close changed a database file (DEV-RO-1, BUN-RO-2)")
	}
}

// BUN-RO-3 and BUN-RO-4: role refusals take priority. Each potential write is refused
// before request validation. A read with no stored context gives context_expired.
func TestReadOnlyRefusals(t *testing.T) {
	dir := copyReleaseDevice(t)
	before := fileDigests(t, dir)
	reader, closePair := openPair(t, dir, true)
	for _, store := range []*ops.Store{reader, reader.Output} {
		operations := map[string]string{
			"open_context": "read_only_mode", "close_context": "read_only_mode", "import": "read_only_mode",
			"execution_inputs": "read_only_mode", "build_inputs": "read_only_mode",
			"remove": "unsupported_role", "producer_put": "producer_section_absent",
		}
		roleReason, modeReason := "read_only_store", "read_only_mode"
		if store.Role == ops.Output {
			roleReason, modeReason = "read_only_mode", "unsupported_role"
		}
		for _, name := range []string{"put", "create_snapshot", "create_candidate", "publish"} {
			operations[name] = roleReason
		}
		for _, name := range []string{"activate_set", "gc_collect"} {
			operations[name] = modeReason
		}
		for name, code := range operations {
			result := store.Call(t.Context(), jsontext.S(name), []byte("bad JSON"))
			if result.Status != "unsupported" || len(result.Items) != 0 || len(result.Reasons) != 1 || result.Reasons[0].Code != code {
				t.Errorf("%s %s = %s, want unsupported with %s", store.Role, name, result.JSON(), code)
			}
		}
		result := call(t, store, "get", fields{"context": "absent", "refs": []string{digest([]byte("absent"))}}, "failed")
		if len(result.Reasons) != 1 || result.Reasons[0].Code != "context_expired" {
			t.Errorf("%s get = %s, want context_expired", store.Role, result.JSON())
		}
	}
	closePair()
	if fileDigests(t, dir) != before {
		t.Error("a refusal changed a database file (BUN-RO-3)")
	}
}
