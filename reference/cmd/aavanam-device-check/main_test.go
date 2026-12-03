package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/mohanraj00/aavanam/backend/cmd/aavanam-check/storecheck"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/reference/device"
)

func digestOf(data string) string {
	sum := sha256.Sum256([]byte(data))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func ref(c string) string { return "sha256:" + strings.Repeat(c, 64) }

// source puts a source whose payload has the digest of `named`. The store keeps the bytes `kept` for it.
func source(tx ops.Tx, ref, named, kept string) {
	tx.PutObject(ops.Object{Ref: ref, Kind: "source", Text: []byte(fmt.Sprintf(
		`{"descriptor_profile":"aavanam/base/v1","kind":"source","payload":{"digest":%q,"media_type":"text/plain","size":%d}}`,
		digestOf(named), len(named)))})
	tx.PutBlob(digestOf(named), []byte(kept))
}

func snapshot(tx ops.Tx, ref, collection, unit string) {
	tx.PutObject(ops.Object{Ref: ref, Kind: "snapshot", Collection: collection, Text: []byte(fmt.Sprintf(
		`{"collection":%q,"descriptor_profile":"aavanam/base/v1","kind":"snapshot","units":[%q]}`, collection, unit))})
}

// names returns the file names of the directory, so that a test can find a file that the command made.
func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

// fileDigests returns the digests of the two database files (DEV-RO-1). A read-only open of a file in WAL
// mode can make the `-wal` and `-shm` files of SQLite, which are not database files.
func fileDigests(t *testing.T, dir string) (out [2][sha256.Size]byte) {
	t.Helper()
	for i, name := range []string{device.DeviceFile, device.OutputFile} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		out[i] = sha256.Sum256(data)
	}
	return out
}

func check(t *testing.T, args ...string) (int, storecheck.Report, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	status := run(args, &stdout, &stderr)
	var report storecheck.Report
	if stdout.Len() > 0 {
		if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
			t.Fatalf("the output is not a report: %v: %q", err, stdout.String())
		}
	}
	return status, report, stderr.String()
}

// Each expected report comes from the rules of docs/how-to/check-a-store.md, not from a run of the check.
func TestCommand(t *testing.T) {
	dir := t.TempDir()
	if err := device.Create(dir); err != nil {
		t.Fatal(err)
	}
	dev, out, err := device.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	dev.Session(context.Background()).Update(func(tx ops.Tx) {
		source(tx, ref("a"), "alpha", "alpha")
		snapshot(tx, ref("1"), "sample-catalog", ref("a"))
		source(tx, ref("b"), "beta", "different bytes") // a payload with different bytes
		snapshot(tx, ref("2"), "sample-notes", ref("b"))
	})
	out.Session(context.Background()).Update(func(tx ops.Tx) {
		source(tx, ref("c"), "gamma", "gamma")
		snapshot(tx, ref("3"), "sample-output", ref("c"))
	})
	dev.Close()
	out.Close()
	before := fileDigests(t, dir)

	mismatch := storecheck.Problem{Problem: storecheck.PayloadMismatch, Digest: digestOf("beta"), Found: digestOf("different bytes")}
	for _, c := range []struct {
		name     string
		args     []string
		status   int
		counts   storecheck.Counts
		problems int
	}{
		{"the device store", nil, 1, storecheck.Counts{Snapshots: 2, Objects: 4, Payloads: 2}, 1},
		{"a collection with no problem", []string{"--collection", "sample-catalog"}, 0, storecheck.Counts{Snapshots: 1, Objects: 2, Payloads: 1}, 0},
		{"the collection with the problem", []string{"--collection", "sample-notes"}, 1, storecheck.Counts{Snapshots: 1, Objects: 2, Payloads: 1}, 1},
		{"the local output store", []string{"--store", "output"}, 0, storecheck.Counts{Snapshots: 1, Objects: 2, Payloads: 1}, 0},
	} {
		status, report, message := check(t, append([]string{"--dir", dir}, c.args...)...)
		if status != c.status || message != "" {
			t.Errorf("%s: the exit status is %d, not %d. The message is %q", c.name, status, c.status, message)
		}
		if report.Format != storecheck.Format || report.Counts != c.counts || len(report.Problems) != c.problems {
			t.Errorf("%s: the report is %+v", c.name, report)
		}
		if c.problems == 1 && report.Problems[0] != mismatch {
			t.Errorf("%s: the problem is %+v, not %+v", c.name, report.Problems[0], mismatch)
		}
	}
	if fileDigests(t, dir) != before {
		t.Error("the command changed a database file")
	}
}

// A request that the command cannot run gives exit status 2 and no report.
func TestUsage(t *testing.T) {
	empty := t.TempDir()
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"no directory", nil, "needs the directory"},
		{"an argument", []string{"--dir", empty, "store"}, "takes no argument"},
		{"an unknown flag", []string{"--dir", empty, "--repair"}, "flag provided but not defined"},
		{"an unknown store", []string{"--dir", empty, "--store", "server"}, "not device or output"},
		{"a section", []string{"--dir", empty, "--section", "evidence"}, "flag provided but not defined"},
		{"a deadline less than 0", []string{"--dir", empty, "--deadline", "-1s"}, "less than 0"},
		{"a directory with no store", []string{"--dir", empty}, "the check did not run"},
		{"a directory that does not exist", []string{"--dir", filepath.Join(empty, "absent")}, "the check did not run"},
	} {
		var stdout, stderr bytes.Buffer
		if status := run(c.args, &stdout, &stderr); status != 2 {
			t.Errorf("%s: the exit status is %d, not 2", c.name, status)
		}
		if stdout.Len() != 0 || !strings.Contains(stderr.String(), c.want) {
			t.Errorf("%s: the output is %q and the message is %q", c.name, stdout.String(), stderr.String())
		}
	}
	if got := names(t, empty); len(got) != 0 {
		t.Errorf("the command made files in a directory with no store: %v", got)
	}
}
