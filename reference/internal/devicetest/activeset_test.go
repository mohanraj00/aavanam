package devicetest

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/mohanraj00/aavanam/backend/conformance"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/reference/device"
)

// The vector format has no restart and no stop of a process. These tests open the device directory again.

// deviceOf opens the device directory as a device store with its output store. The test closes the files.
func deviceOf(t *testing.T, dir string) (reader *ops.Store, closeAll func()) {
	t.Helper()
	dev, out, err := device.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	registry := conformance.Registry()
	reader = ops.New(ops.Device, dev, registry)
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

// activeSetOf returns the set ID and the roots that `active_set` gives. The set ID is "" if no set is active.
func activeSetOf(t *testing.T, store *ops.Store) (string, []string) {
	t.Helper()
	result := call(t, store, "active_set", fields{}, "ok")
	id, _ := result.Value().Get("set_id")
	var roots []string
	for _, item := range result.Items {
		ref, _ := item.Value().Get("ref")
		roots = append(roots, ref.Str)
	}
	return id.Str, roots
}

// activeSetFixture is a device directory with two imported snapshots and an active set of the two, and a
// third snapshot that only the writer store has.
type activeSetFixture struct {
	dir                   string
	catalog, hours, later string
	laterBundle           json.RawMessage
}

func newActiveSetFixture(t *testing.T) activeSetFixture {
	t.Helper()
	f := activeSetFixture{dir: t.TempDir()}
	if err := device.Create(f.dir); err != nil {
		t.Fatal(err)
	}
	writer := ops.New(ops.Writer, memstore.New(), conformance.Registry())
	snapshot := func(collection, text string) string {
		_, unit := putEntry(t, writer, text)
		return itemRef(t, call(t, writer, "create_snapshot", fields{"collection": collection, "units": []string{unit}}, "ok"))
	}
	f.catalog = snapshot("sample-catalog", "Catalog: the river atlas is on shelf 4.\n")
	f.hours = snapshot("sample-hours", "Hours: the reading room opens at 9.\n")
	f.later = snapshot("sample-catalog", "Catalog: the river atlas is on shelf 7.\n")
	f.laterBundle = exportBundle(t, writer, f.later)
	reader, closeAll := deviceOf(t, f.dir)
	defer closeAll()
	for _, root := range []string{f.catalog, f.hours} {
		call(t, reader, "import", fields{"bundle": exportBundle(t, writer, root)}, "ok")
	}
	call(t, reader, "activate_set", fields{"set_id": "night-1", "roots": []string{f.catalog, f.hours}}, "ok")
	return f
}

func (f activeSetFixture) wantFirstSet(t *testing.T, reader *ops.Store) {
	t.Helper()
	if id, roots := activeSetOf(t, reader); id != "night-1" || !slices.Equal(roots, []string{f.catalog, f.hours}) {
		t.Errorf("the active set is %q %v, want night-1 [%s %s]", id, roots, f.catalog, f.hours)
	}
}

// BUN-SET-6, DEV-SET-3: the active set stays after a restart, and a later import does not change it.
func TestActiveSetAfterARestart(t *testing.T) {
	f := newActiveSetFixture(t)
	reader, closeAll := deviceOf(t, f.dir)
	defer closeAll()
	f.wantFirstSet(t, reader)
	call(t, reader, "import", fields{"bundle": f.laterBundle}, "ok")
	f.wantFirstSet(t, reader)
}

// BUN-SET-4, BUN-SET-7, DEV-SET-2: an `activate_set` of a second open of the directory, as a second program
// has. The first open reads the new set at its next call. A context of the old set does not change.
func TestActiveSetOfTwoOpens(t *testing.T) {
	f := newActiveSetFixture(t)
	first, closeFirst := deviceOf(t, f.dir)
	defer closeFirst()
	second, closeSecond := deviceOf(t, f.dir)
	defer closeSecond()
	_, roots := activeSetOf(t, first)
	old := call(t, first, "open_context", fields{"roots": roots}, "ok").Context.Str
	call(t, second, "import", fields{"bundle": f.laterBundle}, "ok")
	call(t, second, "activate_set", fields{"set_id": "night-2", "roots": []string{f.later, f.hours}}, "ok")
	if id, got := activeSetOf(t, first); id != "night-2" || !slices.Equal(got, []string{f.later, f.hours}) {
		t.Errorf("the first open reads the active set %q %v", id, got)
	}
	call(t, first, "read", fields{"context": old, "ref": f.later}, "not_found")
}

// stopEnv names the device directory of the child process of TestActiveSetAfterAStop.
const stopEnv = "AAVANAM_TEST_STOP_DIR"

// stopping is a storage whose update writes and then stops the process before the commit.
type stopping struct{ ops.Storage }

type stoppingSession struct{ ops.Session }

func (s stopping) Session(ctx context.Context) ops.Session {
	return stoppingSession{s.Storage.Session(ctx)}
}

func (s stoppingSession) Update(fn func(tx ops.Tx)) {
	s.Session.Update(func(tx ops.Tx) {
		fn(tx)
		os.Exit(3) // the device stops: no commit and no close
	})
}

// TestActiveSetStopHelper is the child process of TestActiveSetAfterAStop. It imports one bundle and stops
// in the import transaction. Without the environment variable it does nothing.
func TestActiveSetStopHelper(t *testing.T) {
	dir := os.Getenv(stopEnv)
	if dir == "" {
		t.Skip("the child process of TestActiveSetAfterAStop")
	}
	bundle, err := os.ReadFile(filepath.Join(dir, "later.json"))
	if err != nil {
		t.Fatal(err)
	}
	dev, out, err := device.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	registry := conformance.Registry()
	reader := ops.New(ops.Device, stopping{dev}, registry)
	reader.Output = ops.New(ops.Output, out, registry)
	result := reader.Call(t.Context(), jsontext.S("import"), jsonBytes(t, fields{"bundle": json.RawMessage(bundle)}))
	t.Fatalf("the import did not stop: %s", result.JSON())
}

// BUN-SET-6, DEV-SET-3: a stop in an import transaction keeps the last committed active set.
func TestActiveSetAfterAStop(t *testing.T) {
	f := newActiveSetFixture(t)
	if err := os.WriteFile(filepath.Join(f.dir, "later.json"), f.laterBundle, 0o600); err != nil {
		t.Fatal(err)
	}
	child := exec.Command(os.Args[0], "-test.run=^TestActiveSetStopHelper$")
	child.Env = append(os.Environ(), stopEnv+"="+f.dir)
	output, err := child.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Fatalf("the child process did not stop in the import: %v\n%s", err, output)
	}
	reader, closeAll := deviceOf(t, f.dir)
	defer closeAll()
	f.wantFirstSet(t, reader)
	call(t, reader, "open_context", fields{"roots": []string{f.later}}, "not_found")
}

// DEV-MIG-4, DEV-SET-2: an `activate_set` with the set ID and the roots of the active set writes no byte.
func TestSameActiveSetWritesNoByte(t *testing.T) {
	f := newActiveSetFixture(t)
	before := fileDigests(t, f.dir)
	reader, closeAll := deviceOf(t, f.dir)
	call(t, reader, "activate_set", fields{"set_id": "night-1", "roots": []string{f.catalog, f.hours}}, "ok")
	closeAll()
	if fileDigests(t, f.dir) != before {
		t.Error("an activate_set of the active set changed a file (DEV-SET-2)")
	}
}
