package devicetest

import (
	"testing"

	"github.com/mohanraj00/aavanam/backend/conformance"
)

// The device store and its local output store find a stored descriptor that does not agree with its reference
// (CTX-CHK-1, CTX-CHK-3). The output store reads the descriptors of its device store (BUN-IMP-8). An exact read of a
// different member stays `ok` (CRD-READ-6).
func TestDamagedDescriptorOnTheDeviceStore(t *testing.T) {
	_, writer, reader := newStores(t)
	artifact, unit := putEntry(t, writer, "The west room has a map collection.\n")
	root := itemRef(t, call(t, writer, "create_snapshot", fields{"collection": catalog, "units": []string{unit}}, "ok"))
	call(t, reader, "import", fields{"bundle": exportBundle(t, writer, root)}, "ok")
	call(t, reader, "list_items", fields{"context": openContext(t, reader, root)}, "ok")
	opened := openContext(t, reader, root)
	if err := conformance.Damage(reader, artifact); err != nil {
		t.Fatal(err)
	}
	reader.Output.Forget([]string{artifact})
	call(t, reader, "list_items", fields{"context": opened}, "failed")
	call(t, reader, "read", fields{"context": opened, "ref": unit}, "ok")
	call(t, reader, "read", fields{"context": opened, "ref": artifact}, "failed")
	call(t, reader, "read_many", fields{"context": opened, "refs": []string{unit, artifact}, "descriptors_only": true}, "partial")
}
