package device

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/storagetest"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func open(t *testing.T) (string, *Store, *Store) {
	t.Helper()
	dir := t.TempDir()
	if err := Create(dir); err != nil {
		t.Fatal(err)
	}
	dev, out, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dev.Close(); out.Close() })
	return dir, dev, out
}

func ref(n byte) string { return "sha256:" + strings.Repeat(string("0123456789abcdef"[n]), 64) }

// DEV-RO-1: SQLite refuses a write on each main connection, even in a writable directory.
func TestReadOnlyConnections(t *testing.T) {
	dir := t.TempDir()
	if dev, out, err := OpenReadOnly(dir); err == nil {
		dev.Close()
		out.Close()
		t.Fatal("a directory with no database files opened")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("a refused open changed the empty directory: %v, %v", entries, err)
	}
	if err := Create(dir); err != nil {
		t.Fatal(err)
	}
	dev, out, err := OpenReadOnly(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	defer out.Close()
	for _, s := range []*Store{dev, out} {
		_, err := s.db.Exec("INSERT INTO meta (key, value) VALUES ('test', 'write')")
		var failure *sqlite.Error
		if !errors.As(err, &failure) || failure.Code() != sqlite3.SQLITE_READONLY {
			t.Errorf("%s file: write gave %v, want SQLITE_READONLY", s.role, err)
		}
	}
}

// DEV-RO-1: the open fails if SQLite needs to create WAL sidecar files and cannot create them.
func TestReadOnlyWALInDirectoryWithoutWritePermission(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write to the directory")
	}
	dir := t.TempDir()
	if err := Create(dir); err != nil {
		t.Fatal(err)
	}
	checkFiles := func() {
		t.Helper()
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 2 || entries[0].Name() != DeviceFile || entries[1].Name() != OutputFile {
			t.Fatalf("want only the two database files, got %v, %v", entries, err)
		}
	}
	checkFiles()
	before := fileDigests(t, dir)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Error(err)
		}
	})
	if dev, out, err := OpenReadOnly(dir); err == nil {
		dev.Close()
		out.Close()
		t.Fatal("the WAL files opened without sidecars or permission to create them")
	}
	checkFiles()
	if fileDigests(t, dir) != before {
		t.Error("the refused open changed a database file")
	}
}

// A file with a different `meta` row is not a store of the layout (DEV-PRF-2).
func TestOpenChecksMeta(t *testing.T) {
	dir := t.TempDir()
	if err := Create(dir); err != nil {
		t.Fatal(err)
	}
	if err := Create(dir); err == nil {
		t.Fatal("a second Create of one directory did not fail")
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, OutputFile))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`UPDATE meta SET value = 'device' WHERE key = 'role'`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Open(dir); err == nil {
		t.Fatal("Open used an output file with the role device")
	}
}

// The local output store reads the objects and the bytes of the device file, and writes only to the
// output file (DEV-OUT-2, BUN-IMP-8).
func TestOutputReadsTheDevice(t *testing.T) {
	_, dev, out := open(t)
	ctx := context.Background()
	desc := []byte(`{"descriptor_profile":"aavanam/base/v1","kind":"binding-set"}`)
	dev.Session(ctx).Update(func(tx ops.Tx) {
		tx.PutObject(ops.Object{Ref: ref(1), Kind: "binding-set", Text: desc})
		tx.PutBlob(ref(2), []byte("abc"))
	})
	reader := out.Session(ctx)
	if kind, text, ok := reader.Object(ref(1)); !ok || kind != "binding-set" || string(text) != string(desc) {
		t.Fatalf("output Object: %q %q %v", kind, text, ok)
	}
	if data, ok := reader.Blob(ref(2)); !ok || string(data) != "abc" {
		t.Fatalf("output Blob: %q %v", data, ok)
	}
	before := dev.Fingerprint()
	out.Session(ctx).Update(func(tx ops.Tx) {
		tx.PutObject(ops.Object{Ref: ref(1), Kind: "binding-set", Text: desc}) // the device has it
		tx.PutBlob(ref(3), []byte("xyz"))
	})
	if dev.Fingerprint() != before {
		t.Fatal("a write of the local output store changed the device file")
	}
	if _, ok := dev.Session(ctx).Blob(ref(3)); ok {
		t.Fatal("the device store reads the bytes of the output file")
	}
	var n int
	if err := out.db.QueryRow(`SELECT count(*) FROM main.objects`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("the output file has %d objects, error %v", n, err)
	}
}

// The text index gives each digest whose document has the tokens as one phrase (DEV-FTS-2, DEV-FTS-4).
// The output store has no index of its own (DEV-OUT-5).
func TestTextIndex(t *testing.T) {
	_, dev, out := open(t)
	ctx := context.Background()
	dev.Session(ctx).Update(func(tx ops.Tx) {
		index := tx.(ops.TextIndex)
		index.PutTextTokens(ref(1), []string{"ta", "tb", "tc"})
		index.PutTextTokens(ref(2), []string{"tb", "ta"})
		index.PutTextTokens(ref(1), []string{"tz"}) // a second call has no effect
		index.PutTextTokens(ref(3), nil)
	})
	for _, s := range []*Store{dev, out} {
		index := s.Session(ctx).(ops.TextIndex)
		all := []string{ref(1), ref(2), ref(3), ref(4)}
		check := func(tokens, digests, candidates, unindexed []string) {
			t.Helper()
			can, not := index.TextCandidates(tokens, digests)
			sort.Strings(can)
			if !reflect.DeepEqual(can, candidates) || !reflect.DeepEqual(not, unindexed) {
				t.Errorf("%s: %v in %d digests: candidates %v, not in the index %v", s.role, tokens, len(digests), can, not)
			}
		}
		check([]string{"ta", "tb"}, all, []string{ref(1)}, []string{ref(4)})
		check([]string{"tb"}, all, []string{ref(1), ref(2)}, []string{ref(4)})
		check([]string{"tb"}, []string{ref(2), ref(3)}, []string{ref(2)}, nil) // only the digests of the list
		check([]string{"tz"}, all, nil, []string{ref(4)})
		check([]string{"ta"}, nil, nil, nil)
		if !index.TextIndexed(ref(3)) || index.TextIndexed(ref(4)) {
			t.Errorf("%s: TextIndexed", s.role)
		}
	}
	out.Session(ctx).Update(func(tx ops.Tx) { tx.(ops.TextIndex).PutTextTokens(ref(4), []string{"ta"}) })
	if out.Session(ctx).(ops.TextIndex).TextIndexed(ref(4)) {
		t.Fatal("the local output store added a document to the text index")
	}
}

// The index for aavanam/text/v2 uses the document of `text_index` for a digest with the same words, and its own
// document for each other digest (DEV-FTS-7, DEV-FTS-9). A removal leaves no row that a later digest can get
// (DEV-RMV-3).
func TestWordIndex(t *testing.T) {
	_, dev, out := open(t)
	ctx := context.Background()
	all := []string{ref(1), ref(2), ref(3), ref(4)}
	check := func(s *Store, token string, candidates, unindexed []string) {
		t.Helper()
		can, not := s.Session(ctx).(ops.WordIndex).WordCandidates([]string{token}, all)
		sort.Strings(can)
		if !reflect.DeepEqual(can, candidates) || !reflect.DeepEqual(not, unindexed) {
			t.Errorf("%s: %s: candidates %v, not in the index %v", s.role, token, can, not)
		}
	}
	dev.Session(ctx).Update(func(tx ops.Tx) {
		index := tx.(ops.WordIndex)
		tx.PutBlob(ref(1), []byte("bytes"))
		index.PutTextTokens(ref(2), []string{"ta"})
		index.PutWordTokens(ref(2), nil, true)
		index.PutWordTokens(ref(3), nil, true) // no row in text_docs, so a search scans it
		index.PutWordTokens(ref(1), []string{"tb"}, false)
	})
	for _, s := range []*Store{dev, out} {
		check(s, "ta", []string{ref(2)}, []string{ref(3), ref(4)})
		check(s, "tb", []string{ref(1)}, []string{ref(3), ref(4)})
	}
	dev.Session(ctx).Update(func(tx ops.Tx) { tx.DeleteBlobs([]string{ref(1)}) })
	dev.Session(ctx).Update(func(tx ops.Tx) {
		tx.(ops.WordIndex).PutWordTokens(ref(4), []string{"tc"}, false) // this row gets the row ID of the removed row
	})
	check(dev, "tb", nil, []string{ref(1), ref(3)})
	check(dev, "tc", []string{ref(4)}, []string{ref(1), ref(3)})
	out.Session(ctx).Update(func(tx ops.Tx) { tx.(ops.WordIndex).PutWordTokens(ref(1), []string{"tb"}, false) })
	check(out, "tb", nil, []string{ref(1), ref(3)})
}

// A device file of an earlier version has no tables of the index for aavanam/text/v2. A read scans each digest and
// does not change the file (DEV-MIG-1, DEV-MIG-4). The first row adds the tables (DEV-MIG-5).
func TestFileWithNoWordIndex(t *testing.T) {
	_, dev, out := open(t)
	ctx := context.Background()
	if _, err := dev.db.Exec(`DROP TABLE word_docs; DROP TABLE word_index`); err != nil {
		t.Fatal(err)
	}
	tables := func() (n int) {
		if err := dev.db.QueryRow(`SELECT count(*) FROM main.sqlite_schema WHERE name IN ('word_docs', 'word_index')`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, s := range []*Store{dev, out} {
		index := s.Session(ctx).(ops.WordIndex)
		if can, not := index.WordCandidates([]string{"ta"}, []string{ref(1)}); can != nil || len(not) != 1 || index.WordIndexed(ref(1)) {
			t.Errorf("%s: candidates %v, not in the index %v", s.role, can, not)
		}
	}
	dev.Session(ctx).Update(func(tx ops.Tx) { tx.PutBlob(ref(1), []byte("b")); tx.DeleteBlobs([]string{ref(1)}) })
	if tables() != 0 {
		t.Error("a read or a removal added the tables")
	}
	stop := errors.New("stop")
	if err := storagetest.Fault(func() {
		dev.Session(ctx).Update(func(tx ops.Tx) { tx.(ops.WordIndex).PutWordTokens(ref(1), []string{"ta"}, false); ops.Raise(stop) })
	}); !errors.Is(err, stop) || tables() != 0 {
		t.Errorf("an update that stopped gave %v and kept %d tables", err, tables())
	}
	dev.Session(ctx).Update(func(tx ops.Tx) { tx.(ops.WordIndex).PutWordTokens(ref(1), []string{"ta"}, false) })
	for _, s := range []*Store{dev, out} {
		if can, _ := s.Session(ctx).(ops.WordIndex).WordCandidates([]string{"ta"}, []string{ref(1)}); len(can) != 1 || tables() != 2 {
			t.Errorf("%s: after the first row: candidates %v, %d tables", s.role, can, tables())
		}
	}
}

// Each `ok` import adds one `imports` row, and a failed update adds none (DEV-UPD-1, DEV-UPD-2).
func TestImportRows(t *testing.T) {
	_, dev, out := open(t)
	ctx := context.Background()
	for range 2 {
		dev.Session(ctx).Update(func(tx ops.Tx) { tx.(ops.ImportLog).PutImport([]string{ref(1)}) })
	}
	func() {
		defer func() { recover() }()
		dev.Session(ctx).Update(func(tx ops.Tx) {
			tx.(ops.ImportLog).PutImport([]string{ref(2)})
			panic("the import is not ok")
		})
	}()
	rows, err := dev.db.Query(`SELECT seq, roots FROM imports ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var seq int
		var roots []byte
		if err := rows.Scan(&seq, &roots); err != nil {
			t.Fatal(err)
		}
		got = append(got, string(rune('0'+seq))+string(roots))
	}
	want := []string{`1["` + ref(1) + `"]`, `2["` + ref(1) + `"]`}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("imports %v, want %v", got, want)
	}
	out.Session(ctx).Update(func(tx ops.Tx) {
		if _, ok := tx.(ops.ImportLog); ok {
			t.Error("the local output store has an import record")
		}
	})
}

// A relative directory gives the same stores as an absolute one: the attachment of the device file has
// no URI authority (DEV-OUT-2).
func TestOpenRelativeDirectory(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("store", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Create("store"); err != nil {
		t.Fatal(err)
	}
	dev, out, err := Open("store")
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	defer out.Close()
	ctx := context.Background()
	dev.Session(ctx).Update(func(tx ops.Tx) { tx.PutBlob(ref(2), []byte("abc")) })
	if data, ok := out.Session(ctx).Blob(ref(2)); !ok || string(data) != "abc" {
		t.Fatalf("output Blob: %q %v", data, ok)
	}
}

// The contract of the removal methods of a storage, on the device file and on the output file.
// Only the output file has a catalog (DEV-OUT-4). Neither file has removal records (REL-RMV-1).
func TestRemovalContract(t *testing.T) {
	t.Run("Device", func(t *testing.T) {
		storagetest.Removal(t, func(t *testing.T) storagetest.Backing { _, dev, _ := open(t); return dev }, false, false)
	})
	t.Run("Output", func(t *testing.T) {
		storagetest.Removal(t, func(t *testing.T) storagetest.Backing { _, _, out := open(t); return out }, false, true)
	})
}

// fileDigests returns the SHA-256 digest of the bytes of the device file and of the output file.
func fileDigests(t *testing.T, dir string) [2][sha256.Size]byte {
	t.Helper()
	var out [2][sha256.Size]byte
	for n, name := range []string{DeviceFile, OutputFile} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		out[n] = sha256.Sum256(data)
	}
	return out
}

// DEV-MIG-1, DEV-MIG-5, DEV-MIG-4 and DEV-LAY-6: a file of an earlier version of the layout has no table
// `context_ends`. The open and the reads do not change a byte of the two files, and each context of the
// file has no declared life. An update with no declared life does not add the table. The update that adds
// the first row of the table adds the table, and the table `contexts` keeps its three columns.
func TestEarlierFileGetsContextEndsWithItsFirstRow(t *testing.T) {
	dir := t.TempDir()
	if err := Create(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{DeviceFile, OutputFile} {
		db, err := sql.Open("sqlite", filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Exec(`DROP TABLE context_ends; INSERT INTO contexts (id, roots, capabilities) VALUES ('old', CAST('[]' AS BLOB), CAST('[]' AS BLOB));
			PRAGMA wal_checkpoint(TRUNCATE)`)
		db.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	before := fileDigests(t, dir)
	dev, out, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	defer out.Close()
	tables := func(s *Store) int {
		var count int
		if err := s.db.QueryRow(`SELECT count(*) FROM main.sqlite_master WHERE name = 'context_ends'`).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	for _, s := range []*Store{dev, out} {
		r := s.Session(context.Background())
		if record, ok := r.Context("old"); !ok || record.Expires != 0 {
			t.Errorf("%s: a context of the earlier layout: %+v, %t", s.role, record, ok)
		}
		if ended := r.EndedContexts(5); len(ended) != 0 {
			t.Errorf("%s: a file with no table context_ends has the ended contexts %v", s.role, ended)
		}
		_ = r.OpenRoots(5)
		if tables(s) != 0 { // a write goes to the write-ahead log first, so the digest does not show it yet
			t.Errorf("%s: the open or a read added the table context_ends (DEV-MIG-4)", s.role)
		}
	}
	// A write goes to the write-ahead log first. The close moves it into the file, so the digest after the
	// close shows each write of the open and of the reads.
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	if err := dev.Close(); err != nil {
		t.Fatal(err)
	}
	if fileDigests(t, dir) != before {
		t.Error("the open, the reads and the close changed a file of the earlier layout (DEV-MIG-4)")
	}
	if dev, out, err = Open(dir); err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	defer out.Close()
	for _, s := range []*Store{dev, out} {
		s.Session(context.Background()).Update(func(tx ops.Tx) {
			tx.PutContext("plain", ops.ContextRecord{})
			tx.DeleteContexts([]string{"plain"})
		})
		if tables(s) != 0 {
			t.Errorf("%s: an update with no declared life added the table context_ends (DEV-MIG-5)", s.role)
		}
		s.Session(context.Background()).Update(func(tx ops.Tx) {
			tx.PutContext("new", ops.ContextRecord{Expires: 5})
		})
		if tables(s) != 1 {
			t.Errorf("%s: the update that adds the first row did not add the table context_ends (DEV-MIG-5)", s.role)
		}
		r := s.Session(context.Background())
		if record, ok := r.Context("old"); !ok || record.Expires != 0 {
			t.Errorf("%s: a context of the earlier layout: %+v, %t", s.role, record, ok)
		}
		if record, ok := r.Context("new"); !ok || record.Expires != 5 || !reflect.DeepEqual(r.EndedContexts(5), []string{"new"}) {
			t.Errorf("%s: a context with a life in a file of the earlier layout: %+v", s.role, record)
		}
		s.Session(context.Background()).Update(func(tx ops.Tx) { tx.DeleteContexts([]string{"new"}) })
		if _, ok := s.Session(context.Background()).Context("new"); ok {
			t.Errorf("%s: the context stays after DeleteContexts", s.role)
		}
		var columns int
		if err := s.db.QueryRow(`SELECT count(*) FROM pragma_table_info('contexts')`).Scan(&columns); err != nil || columns != 3 {
			t.Errorf("%s: the table contexts has %d columns, want 3 (DEV-LAY-3): %v", s.role, columns, err)
		}
	}
}

// The trust state is `meta` rows of the device file. The local output store reads them, and the output
// file has none. A file with no row has no part, and the rows stay after a close (SGN-DEV-1, SGN-DEV-2).
func TestTrustRows(t *testing.T) {
	dir, dev, out := open(t)
	ctx := context.Background()
	parts := []string{ops.TrustRoot, ops.TrustKeys, ops.TrustCompromised}
	if state := dev.Session(ctx).(ops.TrustState).Trust(); len(state) != 0 {
		t.Fatalf("a new file has parts of the trust state: %v", state)
	}
	before := dev.Fingerprint()
	dev.Session(ctx).Update(func(tx ops.Tx) {
		put := tx.(ops.TrustUpdate)
		put.PutTrust(ops.TrustRoot, "key 1")
		put.PutTrust(ops.TrustRoot, "key 2")
		put.PutTrust(ops.TrustCompromised, `["a"]`)
	})
	if dev.Fingerprint() == before {
		t.Fatal("the fingerprint of the device store does not have the trust state")
	}
	rows := func(db *sql.DB) map[string]string {
		t.Helper()
		found, err := db.Query(`SELECT key, value FROM main.meta WHERE key LIKE 'statement%'`)
		if err != nil {
			t.Fatal(err)
		}
		defer found.Close()
		out := map[string]string{}
		for found.Next() {
			var key, value string
			if err := found.Scan(&key, &value); err != nil {
				t.Fatal(err)
			}
			out[key] = value
		}
		return out
	}
	expected := map[string]string{"statement_root": "key 2", "statement_compromised": `["a"]`}
	if got := rows(dev.db); !reflect.DeepEqual(got, expected) {
		t.Fatalf("the rows of the device file: %v", got)
	}
	if got := rows(out.db); len(got) != 0 {
		t.Fatalf("the output file has rows of the trust state: %v", got)
	}
	read := func(s *Store) [3]string {
		var got [3]string
		state := s.Session(ctx).(ops.TrustState).Trust()
		for i, part := range parts {
			got[i] = state[part]
		}
		return got
	}
	state := [3]string{"key 2", "", `["a"]`}
	if read(dev) != state || read(out) != state {
		t.Fatalf("the device store reads %v, and the output store reads %v", read(dev), read(out))
	}
	fingerprint := dev.Fingerprint()
	dev.Close()
	out.Close()
	dev, out, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	defer out.Close()
	if read(dev) != state || read(out) != state || dev.Fingerprint() != fingerprint {
		t.Fatal("the trust state changed after a close")
	}
}

// SGN-DEV-4: the tables `requirement_roots` and `required_roots` of the device file. A new file has no such
// table. The first entry adds them. An entry has one row for each root and one for each required root, not one
// for each pair, and a value that an entry has stays one row. gc_collect deletes the rows of a removed root,
// then the required roots of an entry with no root. The output file has no such table, and the rows stay
// after a close.
func TestRequirementRows(t *testing.T) {
	dir, dev, out := open(t)
	ctx := context.Background()
	has := func(db *sql.DB) bool {
		t.Helper()
		var found int
		err := db.QueryRow(`SELECT count(*) FROM main.sqlite_schema WHERE type = 'table'
			AND name IN ('requirement_roots', 'required_roots')`).Scan(&found)
		if err != nil || found == 1 {
			t.Fatalf("the file has %d of the two tables (%v)", found, err)
		}
		return found == 2
	}
	rows := func(s *Store) (counts [2]int) {
		t.Helper()
		for i, table := range []string{"requirement_roots", "required_roots"} {
			if err := s.db.QueryRow(`SELECT count(*) FROM main.` + table).Scan(&counts[i]); err != nil {
				t.Fatal(err)
			}
		}
		return counts
	}
	required := func(s *Store, root string) (got []string) {
		s.Session(ctx).Update(func(tx ops.Tx) { got = tx.(ops.Requirements).Required(root) })
		return got
	}
	if has(dev.db) || len(required(dev, ref(1))) != 0 {
		t.Fatal("a new device file has the tables of the requirement record or a pair")
	}
	before := dev.Fingerprint()
	first, second := ref(12), ref(13)
	dev.Session(ctx).Update(func(tx ops.Tx) {
		record := tx.(ops.RequirementWriter)
		record.DeleteRequired([]string{ref(1)}) // no table: no change
		record.PutRequired(first, []string{ref(1), ref(2)}, []string{ref(3), ref(9)})
		record.PutRequired(first, []string{ref(1)}, []string{ref(3)}) // a replay adds no row
		record.PutRequired(second, []string{ref(1)}, []string{ref(9)})
	})
	if !has(dev.db) || has(out.db) {
		t.Fatal("the tables of the requirement record are not in the device file only")
	}
	if dev.Fingerprint() == before {
		t.Fatal("the fingerprint of the device store does not have the requirement record")
	}
	want := []string{ref(3), ref(9)}
	if got := required(dev, ref(1)); !reflect.DeepEqual(got, want) {
		t.Fatalf("the required roots of a root: %v", got)
	}
	if got := rows(dev); got != [2]int{3, 3} {
		t.Fatalf("the tables have %v rows, not 3 and 3", got)
	}
	fingerprint := dev.Fingerprint()
	dev.Close()
	out.Close()
	dev, out, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	defer out.Close()
	if dev.Fingerprint() != fingerprint || !reflect.DeepEqual(required(dev, ref(2)), want) {
		t.Fatal("the requirement record changed after a close")
	}
	dev.Session(ctx).Update(func(tx ops.Tx) { tx.(ops.RequirementWriter).DeleteRequired([]string{ref(1)}) })
	if len(required(dev, ref(1))) != 0 || !reflect.DeepEqual(required(dev, ref(2)), want) {
		t.Fatal("DeleteRequired did not delete only the rows of its root")
	}
	if got := rows(dev); got != [2]int{1, 2} { // the second entry has no root now, so it goes
		t.Fatalf("after DeleteRequired, the tables have %v rows, not 1 and 2", got)
	}
}

// SGN-IMP-1: one read of the trust state gives one committed state of the device file. Each update changes
// two rows together, and each read of the device store and of the local output store gives the two rows of
// the same update, also while the updates run.
func TestTrustIsOneState(t *testing.T) {
	_, dev, out := open(t)
	ctx := context.Background()
	put := func(n int) {
		dev.Session(ctx).Update(func(tx ops.Tx) {
			tx.(ops.TrustUpdate).PutTrust(ops.TrustKeys, fmt.Sprint("keys ", n))
			tx.(ops.TrustUpdate).PutTrust(ops.TrustCompromised, fmt.Sprint("marks ", n))
		})
	}
	put(0)
	done, stop := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for n := 1; n <= 300; n++ {
			select {
			case <-stop:
				return
			default:
				put(n)
			}
		}
	}()
	var mixed map[string]string
	for running := true; running && mixed == nil; {
		select {
		case <-done:
			running = false
		default:
		}
		for _, s := range []*Store{dev, out} {
			state := s.Session(ctx).(ops.TrustState).Trust()
			if strings.TrimPrefix(state[ops.TrustKeys], "keys ") != strings.TrimPrefix(state[ops.TrustCompromised], "marks ") {
				mixed = state
			}
		}
	}
	close(stop)
	<-done // the updates stop before the test closes the store
	if mixed != nil {
		t.Fatalf("one read gave rows of two states: %v", mixed)
	}
}
