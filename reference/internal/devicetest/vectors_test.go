package devicetest

import (
	"encoding/json"
	"math/rand/v2"
	"testing"

	"github.com/mohanraj00/aavanam/backend/conformance"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/storagetest"
	"github.com/mohanraj00/aavanam/reference/device"
)

// layeredWith returns a request for a layered context of the search content with its index (IDX-LAY-1).
func layeredWith(content storagetest.SearchContent) fields {
	return fields{"roots": []string{content.Snapshot}, "layer": fields{"ref": content.Layer, "scope": "north"}, "indexes": []string{content.Index}}
}

// importSearchContent puts the search content in a writer store and imports it into the device store.
func importSearchContent(t *testing.T, writer, reader *ops.Store, random *rand.Rand) storagetest.SearchContent {
	t.Helper()
	content := storagetest.PutSearchContent(t, writer, random)
	importLayeredContent(t, writer, reader, content)
	return content
}

func importLayeredContent(t *testing.T, writer, reader *ops.Store, content storagetest.SearchContent) {
	t.Helper()
	id := call(t, writer, "open_context", layeredWith(content), "ok").Context.Str
	roots := []string{content.Snapshot, content.Layer, content.Index}
	exported := call(t, writer, "export", fields{"context": id, "roots": roots}, "ok")
	call(t, reader, "import", fields{"bundle": json.RawMessage(bundleOf(t, exported))}, "ok")
}

// The short path of a vector search on the device store gives the result of a full scan (IDX-SRC-10, IDX-SRC-11).
func TestVectorSearchPathsOnTheDeviceStore(t *testing.T) {
	_, writer, reader := newStores(t)
	declare(writer, reader, reader.Output)
	random := rand.New(rand.NewPCG(287, 3))
	storagetest.SearchPaths(t, reader, importSearchContent(t, writer, reader, random), random)
}

// The filter paths on the device store give the result of a full evaluation.
func TestFilterPathsOnTheDeviceStore(t *testing.T) {
	_, writer, reader := newStores(t)
	declare(writer, reader, reader.Output)
	content := storagetest.PutFilterContent(t, writer, 18)
	importLayeredContent(t, writer, reader, content.SearchContent)
	storagetest.FilterPaths(t, reader, content)
}

// The row of a layered context keeps the indexes after the base and the layer (IDX-LAY-5). The tables do not change.
// A read-only open with no derived rows gives the same searches as a usual open (BUN-RO-2, MIG-STG-4).
func TestLayeredIndexesOnTheDeviceStore(t *testing.T) {
	dir := t.TempDir()
	if err := device.Create(dir); err != nil {
		t.Fatal(err)
	}
	writer := ops.New(ops.Writer, memstore.New(), conformance.Registry())
	reader, closePair := openPair(t, dir, false)
	declare(writer, reader, reader.Output)
	content := importSearchContent(t, writer, reader, rand.New(rand.NewPCG(287, 4)))
	layered := call(t, reader, "open_context", layeredWith(content), "ok").Context.Str
	plain := openContext(t, reader, content.Index)
	closePair()

	db := openSQLiteFile(t, dir, device.DeviceFile)
	var roots []byte
	if err := db.QueryRow(`SELECT roots FROM contexts WHERE id = ?`, layered).Scan(&roots); err != nil {
		t.Fatal(err)
	}
	if want := jsonBytes(t, []string{content.Snapshot, content.Layer, content.Index}); string(roots) != string(want) {
		t.Errorf("the roots of the layered context: %s, not %s", roots, want)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	usualDir := copyDevice(t, dir)
	clearDerived(t, dir)
	usual, closeUsual := openPair(t, usualDir, false)
	defer closeUsual()
	before := fileDigests(t, dir)
	readOnly, closeReadOnly := openPair(t, dir, true)
	defer closeReadOnly()
	declare(usual, usual.Output, readOnly, readOnly.Output)
	for _, id := range []string{layered, plain} {
		search := fields{"context": id, "index": content.Index, "vector": []int{1, -1, 1}, "model": "m1"}
		compareReads(t, dir, usual, readOnly, before, []readCase{
			{"list_items", "ok", fields{"context": id}},
			{"semantic_search", "ok", search},
		})
	}
}
