package userstore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/user"
)

var testKey, otherKey = bytes.Repeat([]byte("k"), KeySize), bytes.Repeat([]byte("o"), KeySize)

func createSealed(t *testing.T) (string, *File, *user.Store) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sealed.sqlite")
	f, err := Create(path, Options{Key: testKey})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return path, f, &user.Store{Storage: f}
}

func openSealed(t *testing.T, path string, key []byte) (*File, *user.Store) {
	t.Helper()
	f, err := Open(path, Options{Key: key})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f, &user.Store{Storage: f}
}

// raw runs statements on a second connection, as a person who can write to the file.
func raw(t *testing.T, path string, statements ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, s := range statements {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
}

// absent checks that no file in the folder of the store has one of the byte sequences.
func absent(t *testing.T, path string, what ...[]byte) {
	t.Helper()
	files, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		data := read(t, filepath.Join(filepath.Dir(path), file.Name()))
		for _, w := range what {
			if bytes.Contains(data, w) {
				t.Fatalf("the file %s has the bytes %.40q", file.Name(), w)
			}
		}
	}
}

// columns returns the sealed bytes of each content in the file.
func columns(t *testing.T, path string) [][]byte {
	t.Helper()
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	found, err := db.Query(`SELECT value FROM revisions WHERE value IS NOT NULL UNION ALL SELECT input FROM requests WHERE input IS NOT NULL
		UNION ALL SELECT decision FROM requests WHERE decision IS NOT NULL`)
	if err != nil {
		t.Fatal(err)
	}
	defer found.Close()
	var out [][]byte
	for found.Next() {
		var b []byte
		if err := found.Scan(&b); err != nil {
			t.Fatal(err)
		}
		out = append(out, b)
	}
	return out
}

type sealCases struct {
	ApplicationKey string `json:"application_key"`
	DataKey        string `json:"data_key"`
	StoreID        string `json:"store_id"`
	Generation     struct {
		Number int64
		ID     string
	}
	Wrap  struct{ AAD, Wrapped string }
	Seals []struct {
		Title, Part, Name, Type, Body, AAD, Sealed string
		Number                                     int64
		Links                                      struct {
			Request        string
			Affects        []string
			Sources        []user.Source
			Writes, Erases []user.Change
			Sequence       int64
			Generation     user.Generation
		}
	}
}

func TestTheFixedBytes(t *testing.T) { // USR-SEA-3, USR-SEA-4
	var cases sealCases
	if err := json.Unmarshal(read(t, "../../conformance/user-seal/cases.json"), &cases); err != nil {
		t.Fatal(err)
	}
	from := func(text string) []byte {
		b, err := hex.DecodeString(text)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	head := user.Head{StoreID: cases.StoreID, Generation: user.Generation(cases.Generation)}
	if !bytes.Equal(wrapAAD(head), from(cases.Wrap.AAD)) {
		t.Fatal("the authenticated data of the wrap is different")
	}
	d, err := unwrap(from(cases.ApplicationKey), from(cases.Wrap.Wrapped), head)
	if err != nil || !bytes.Equal(d.key, from(cases.DataKey)) {
		t.Fatalf("the data key is different, error %v", err)
	}
	if len(cases.Seals) != 5 {
		t.Fatalf("%d cases", len(cases.Seals))
	}
	for _, c := range cases.Seals {
		var at place
		switch l := c.Links; c.Part {
		case "revision":
			at = revisionPlace(user.Revision{Key: c.Name, Number: c.Number, Request: l.Request, Sources: l.Sources})
		case "intent":
			at = intentPlace(c.Name, c.Number, user.Intent{Affects: l.Affects, Sources: l.Sources})
		case "receipt":
			at = receiptPlace(c.Name, c.Number, user.Receipt{Sources: l.Sources, Writes: l.Writes, Erases: l.Erases, Sequence: l.Sequence, Generation: l.Generation})
		}
		aad, sealed := at.aad(cases.StoreID), from(c.Sealed)
		if !bytes.Equal(aad, from(c.AAD)) {
			t.Fatalf("%s: the authenticated data is %q", c.Title, aad)
		}
		if got := d.seal(sealed[:nonceSize], aad, c.Type, from(c.Body)); !bytes.Equal(got, sealed) {
			t.Fatalf("%s: the sealed bytes are different", c.Title)
		}
		if kind, body, err := d.open(sealed, aad); err != nil || kind != c.Type || !bytes.Equal(body, from(c.Body)) {
			t.Fatalf("%s: type %q, body %x, error %v", c.Title, kind, body, err)
		}
	}
}

func TestASealedStoreHasNoPlainContent(t *testing.T) { // USR-SEA-1, USR-SEA-7
	path, f, s := createSealed(t)
	kind := []byte("sample/")
	grant := acquire(t, s)
	want(t, call(t, s, "user_intent", intent("r1", value, "k")), "ok")
	want(t, call(t, s, "user_commit", commit(grant, "r1", "stored", []object{write("k", 0, value), write("large", 0, strings.Repeat(value, 1000)), write("empty", 0, "")}, nil)), "ok")
	plain := [][]byte{[]byte(value), []byte(b64(value)), kind, []byte("done"), testKey, bytes.Clone(f.data.Load().key)}
	absent(t, path, plain...)
	if got := items(call(t, s, "user_get", object{"reads": []object{{"key": "k"}, {"key": "empty"}}})); got[0]["value"] != b64(value) || got[1]["value"] != "" || got[0]["type"] != write("k", 0, "")["type"] {
		t.Fatalf("the values are %v", got)
	}
	sealed := columns(t, path)
	if len(sealed) != 5 {
		t.Fatalf("%d sealed contents", len(sealed))
	}
	result := want(t, call(t, s, "user_commit", commit(grant, "r2", "none", nil, []object{erase("k", 1), erase("large", 1)})), "ok")
	if result["cleanup"] != "complete" {
		t.Fatalf("cleanup %v", result["cleanup"])
	}
	var gone [][]byte
	for i, b := range sealed { // the value of `empty` stays, because no link connects it to an erased key (USR-ERS-2)
		if i != 2 {
			gone = append(gone, b[:40])
		}
	}
	absent(t, path, append(plain, gone...)...)
	f.Close()
	absent(t, path, plain...)
	again, s := openSealed(t, path, testKey)
	again.Close()
	if got := call(t, s, "user_info", object{}); code(got) != "storage_error" || got["cleanup"] != nil {
		t.Fatalf("an operation after the close gives %v", got)
	}
}

func TestAStopLeavesNoPlainContent(t *testing.T) { // USR-SEA-1: the journal of a large commit
	path, f, s := createSealed(t)
	grant := acquire(t, s)
	want(t, call(t, s, "user_commit", commit(grant, "r1", "none", []object{write("k", 0, value)}, nil)), "ok")
	before := f.Fingerprint()
	f.Close()
	c := process(path, "stop-large", grant)
	c.Env = append(c.Env, "USERSTORE_KEY="+string(testKey))
	stopped(t, c)
	if len(read(t, path+"-journal")) == 0 {
		t.Fatal("the stop left no journal, so this test shows nothing")
	}
	absent(t, path, []byte(value), []byte("xxxxxxxxxxxxxxxx"), []byte("sample/"))
	if _, err := Open(path, Options{Key: otherKey}); !errors.Is(err, ErrKey) {
		t.Fatalf("a wrong key gives %v", err)
	}
	if again, _ := openSealed(t, path, testKey); again.Fingerprint() != before {
		t.Fatal("the open does not give the state before the commit")
	}
}

// A backup goes from one sealed store to a different one. The files of the two stores have no plain content and no backup
// key (USR-BAK-1, USR-BAK-13), and the second store opens only with its own key (USR-BAK-14).
func TestABackupBetweenSealedStores(t *testing.T) {
	path, f, s := createSealed(t)
	grant := acquire(t, s)
	want(t, call(t, s, "user_intent", intent("r0", "secret-input", "k")), "ok")
	want(t, call(t, s, "user_commit", commit(grant, "r1", "none", []object{write("k", 0, value)}, nil)), "ok")
	backupKey := strings.Repeat("B", 32)
	info := want(t, call(t, s, "user_export", object{"key": b64(backupKey)}), "ok")
	file := items(info)[0]["file"]
	f.Close()

	to := filepath.Join(t.TempDir(), "second.db")
	second, err := Create(to, Options{Key: otherKey})
	if err != nil {
		t.Fatal(err)
	}
	request := object{"key": b64(strings.Repeat("C", 32)), "file": file, "expected_store_id": info["store_id"],
		"erase_list": []object{}, "newest_generation": 1}
	before, store := second.Fingerprint(), &user.Store{Storage: second}
	want(t, call(t, store, "user_restore", request), "backup_refused")
	if second.Fingerprint() != before {
		t.Fatal("a refusal changed the store")
	}
	request["key"] = b64(backupKey)
	got := want(t, call(t, store, "user_restore", request), "ok")
	open := items(got)
	if got["cleanup"] != "complete" || got["store_id"] != info["store_id"] || len(open) != 1 || open[0]["request"] != "r0" {
		t.Fatalf("the restore gives %v", got)
	}
	second.Close()
	for _, p := range []string{path, to} {
		absent(t, p, []byte(value), []byte("secret-input"), []byte("sample/"), []byte(backupKey))
	}
	if _, err := Open(to, Options{Key: testKey}); !errors.Is(err, ErrKey) {
		t.Fatalf("the key of the first store gives %v", err)
	}
	again, s := openSealed(t, to, otherKey)
	defer again.Close()
	read := items(want(t, call(t, s, "user_get", object{"reads": []object{{"key": "k"}}}), "ok"))
	if read[0]["value"] != b64(value) {
		t.Fatalf("the value is %v", read[0]["value"])
	}
}

// The read-only state stays after a new open, in the two forms of the content (USR-WRT-7).
func TestAReadOnlyStoreStaysReadOnly(t *testing.T) {
	for name, key := range map[string][]byte{"plain": nil, "sealed": testKey} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "user.db")
			f, err := Create(path, Options{Key: key})
			if err != nil {
				t.Fatal(err)
			}
			s := &user.Store{Storage: f}
			grant := acquire(t, s)
			first := want(t, call(t, s, "user_commit", commit(grant, "r1", "none", []object{write("k", 0, value)}, nil)), "ok")
			for _, number := range []int{7, 9} {
				newer := object{"number": number, "id": "g"}
				want(t, call(t, s, "user_supersede", object{"store_id": first["store_id"], "generation": newer}), "ok")
				before := f.Fingerprint()
				f.Close()
				if f, err = Open(path, Options{Key: key}); err != nil {
					t.Fatal(err)
				}
				s = &user.Store{Storage: f}
				want(t, call(t, s, "user_commit", commit(grant, "r2", "none", nil, []object{erase("k", 1)})), "store_superseded")
				want(t, call(t, s, "user_acquire", object{"life": 60}), "store_superseded")
				got := want(t, call(t, s, "user_info", object{}), "ok")["superseded_by"].(map[string]any)
				if got["number"] != float64(number) || f.Fingerprint() != before {
					t.Fatalf("after the open: %v", got)
				}
			}
			if one := items(want(t, call(t, s, "user_get", object{"reads": []object{{"key": "k"}}}), "ok"))[0]; one["value"] != b64(value) {
				t.Fatalf("the value is %v", one["value"])
			}
			f.Close()
		})
	}
}

func stopped(t *testing.T, c *exec.Cmd) {
	t.Helper()
	out, err := c.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 9 {
		t.Fatalf("error %v\n%s", err, out)
	}
}

// A stop before the end of an erase gives the state before it, and the same commit then erases the bytes (USR-SEA-7).
func TestAStopInAnErase(t *testing.T) {
	path, f, s := createSealed(t)
	grant := acquire(t, s)
	want(t, call(t, s, "user_commit", commit(grant, "r1", "none", []object{write("k", 0, value)}, nil)), "ok")
	sealed, before := columns(t, path), f.Fingerprint()
	f.Close()
	for _, place := range []string{"erase", "receipt"} {
		c := process(path, "stop", grant+" "+place)
		c.Env = append(c.Env, "USERSTORE_KEY="+string(testKey))
		stopped(t, c)
		again, s := openSealed(t, path, testKey)
		if again.Fingerprint() != before {
			t.Fatalf("%s: the state is not the state before the erase", place)
		}
		if place == "receipt" {
			if got := want(t, call(t, s, "user_commit", decision(grant)), "ok"); got["cleanup"] != "complete" {
				t.Fatalf("cleanup %v", got["cleanup"])
			}
		}
		again.Close()
	}
	absent(t, path, sealed[0], sealed[1])
}

// An open reader stops the commit of an erase, so no erase is complete while its bytes are in the file (USR-SEA-7).
func TestAnEraseWithAnOpenReader(t *testing.T) {
	for _, form := range []string{"plain", "sealed"} {
		path, f, s := create(t)
		if form == "sealed" {
			path, f, s = createSealed(t)
		}
		s.Debug = false
		grant := acquire(t, s)
		want(t, call(t, s, "user_commit", commit(grant, "r1", "none", []object{write("k", 0, value)}, nil)), "ok")
		sealed, before := columns(t, path), f.Fingerprint()
		f.db.SetMaxOpenConns(1)
		if _, err := f.db.Exec(`PRAGMA busy_timeout = 50`); err != nil {
			t.Fatal(err)
		}
		reader, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path}).String())
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		open, err := reader.Begin()
		if err != nil {
			t.Fatal(err)
		}
		var n int
		if err := open.QueryRow(`SELECT count(*) FROM revisions`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		got := want(t, call(t, s, "user_commit", decision(grant)), "storage_error")
		if got["cleanup"] != nil || f.Fingerprint() != before {
			t.Fatalf("%s: the erase with a reader gives %v", form, got)
		}
		if err := open.Rollback(); err != nil {
			t.Fatal(err)
		}
		if got := want(t, call(t, s, "user_commit", decision(grant)), "ok"); got["cleanup"] != "complete" {
			t.Fatalf("%s: cleanup %v", form, got["cleanup"])
		}
		absent(t, path, sealed[0])
	}
}

func TestAWrongKey(t *testing.T) { // USR-SEA-5
	path, f, _ := createSealed(t)
	f.Close()
	before := read(t, path)
	for _, key := range [][]byte{nil, {}, make([]byte, 16), otherKey} {
		if _, err := Open(path, Options{Key: key}); !errors.Is(err, ErrKey) {
			t.Fatalf("the key %q gives %v", key, err)
		}
	}
	if !bytes.Equal(read(t, path), before) {
		t.Fatal("a refused open changed the store")
	}
	openSealed(t, path, testKey)
}

func TestAChangedContent(t *testing.T) { // USR-SEA-4, USR-SEA-6
	get := func(key string, revision int) object {
		return object{"reads": []object{{"key": key, "revision": revision}}}
	}
	id := object{"request": "r1"}
	for _, c := range []struct {
		title, change, operation string
		request                  object
	}{
		{"a changed bit", `UPDATE revisions SET value = substr(value, 1, 20) || x'00' || substr(value, 22) WHERE key = 'a'`, "user_get", get("a", 1)},
		{"a short value", `UPDATE revisions SET value = x'0102' WHERE key = 'a'`, "user_get", get("a", 1)},
		{"no value", `UPDATE revisions SET value = NULL WHERE key = 'a'`, "user_get", get("a", 1)},
		{"the value of a different key", `UPDATE revisions SET value = (SELECT value FROM revisions WHERE key = 'b') WHERE key = 'a'`, "user_get", get("a", 1)},
		{"the value of a different revision", `UPDATE revisions SET value = (SELECT value FROM revisions WHERE key = 'a' AND revision = 1)`, "user_get", get("a", 2)},
		{"a removed source", `UPDATE revisions SET sources = '[]' WHERE key = 'b'`, "user_get", get("b", 1)},
		{"a changed request of a revision", `UPDATE revisions SET request = 'r1' WHERE key = 'a'`, "user_list", object{}},
		{"the input in the place of the decision", `UPDATE requests SET decision = input`, "user_request", id},
		{"a removed affected key", `UPDATE requests SET affects = '[]' WHERE request = 'r1'`, "user_request", id},
		{"a changed write", `UPDATE requests SET writes = '[]' WHERE request = 'r1'`, "user_request", id},
		{"a changed number", `UPDATE requests SET number = 7 WHERE request = 'r1'`, "user_request", id},
		{"a changed sequence", `UPDATE requests SET sequence = 7 WHERE request = 'r1'`, "user_requests", object{}},
	} {
		path, _, s := createSealed(t)
		grant := acquire(t, s)
		b := write("b", 0, value)
		b["sources"] = []object{{"request": "r1"}}
		want(t, call(t, s, "user_intent", intent("r1", value, "a")), "ok")
		want(t, call(t, s, "user_commit", commit(grant, "r1", "stored", []object{write("a", 0, value), b}, nil)), "ok")
		want(t, call(t, s, "user_commit", commit(grant, "r2", "none", []object{write("a", 1, value)}, nil)), "ok")
		want(t, call(t, s, c.operation, c.request), "ok")
		raw(t, path, c.change)
		got := want(t, call(t, s, c.operation, c.request), "storage_error")
		if text, _ := json.Marshal(got); bytes.Contains(text, []byte(b64(value))) {
			t.Fatalf("%s: the result has the content", c.title)
		}
		want(t, call(t, s, "user_info", object{}), "ok")
		// An erase reads no content, so it can remove a content that fails its check.
		if strings.HasPrefix(c.title, "a changed bit") {
			want(t, call(t, s, "user_commit", commit(grant, "r3", "none", nil, []object{erase("a", 2)})), "ok")
			want(t, call(t, s, "user_list", object{}), "ok")
		}
	}
}

func TestAContentOfADifferentStore(t *testing.T) { // USR-SEA-4
	path, _, s := createSealed(t)
	other, _, s2 := createSealed(t) // with the same key of the application
	for _, x := range []*user.Store{s, s2} {
		want(t, call(t, x, "user_commit", commit(acquire(t, x), "r", "none", []object{write("k", 0, value)}, nil)), "ok")
	}
	raw(t, path, `ATTACH '`+other+`' AS other; UPDATE revisions SET value = (SELECT value FROM other.revisions)`)
	want(t, call(t, s, "user_list", object{}), "storage_error")
	// The data key of a different store does not open, because the wrapped form has the identity of its store.
	raw(t, path, `ATTACH '`+other+`' AS other; UPDATE seal SET wrapped = (SELECT wrapped FROM other.seal)`)
	want(t, call(t, s, "user_info", object{}), "storage_error")
	if _, err := Open(path, Options{Key: testKey}); !errors.Is(err, ErrKey) {
		t.Fatalf("the open gives %v", err)
	}
}

// Each store has its own key, so the file of a different store does not open in its place (USR-SEA-3, USR-SEA-5).
func TestTheFileOfADifferentStore(t *testing.T) {
	path, f, s := createSealed(t)
	want(t, call(t, s, "user_commit", commit(acquire(t, s), "r", "none", []object{write("k", 0, value)}, nil)), "ok")
	f.Close()
	other := filepath.Join(t.TempDir(), "other.sqlite")
	made, err := Create(other, Options{Key: otherKey})
	if err != nil {
		t.Fatal(err)
	}
	made.Close()
	own, err := os.ReadFile(other)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, other); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(other, Options{Key: otherKey}); !errors.Is(err, ErrKey) {
		t.Fatalf("the open of the file of a different store gives %v", err)
	}
	if err := os.WriteFile(other, own, 0o600); err != nil {
		t.Fatal(err)
	}
	openSealed(t, other, otherKey)
}

func TestTheSealLimit(t *testing.T) { // USR-SEA-4
	path, f, s := createSealed(t)
	grant := acquire(t, s)
	want(t, call(t, s, "user_intent", intent("r1", "a")), "ok")
	want(t, call(t, s, "user_commit", commit(grant, "r1", "stored", []object{write("k", 0, "a")}, nil)), "ok")
	count := func() (n int64) {
		if err := f.db.QueryRow(`SELECT seals FROM seal`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(); n != 3 {
		t.Fatalf("%d seals", n)
	}
	raw(t, path, `UPDATE seal SET seals = 4294967296 - 2`)
	before := f.Fingerprint()
	two := []object{write("m", 0, "a"), write("n", 0, "a")}
	want(t, call(t, s, "user_commit", commit(grant, "r2", "none", two, nil)), "seal_limit")
	// It is the last check, so an erase changed nothing before it.
	want(t, call(t, s, "user_commit", commit(grant, "r2", "none", two, []object{erase("k", 1)})), "seal_limit")
	want(t, call(t, s, "user_commit", commit(grant, "r2", "none", append(two, write("k", 0, "a")), nil)), "revision_moved")
	if f.Fingerprint() != before {
		t.Fatal("a refused commit changed the store")
	}
	want(t, call(t, s, "user_commit", commit(grant, "r2", "none", two[:1], nil)), "ok") // the last two seals
	want(t, call(t, s, "user_intent", intent("r3", "a")), "seal_limit")
	want(t, call(t, s, "user_ack", object{"grant": grant, "request": "r1"}), "ok")
	want(t, call(t, s, "user_intent", intent("r1", "a")), "ok") // a retry makes no seal
	want(t, call(t, s, "user_request", object{"request": "r1"}), "ok")
	want(t, call(t, s, "user_release", object{"grant": grant}), "ok")
	if n := count(); n != mostSeals {
		t.Fatalf("%d seals", n)
	}
}

func TestAChangeOfTheKey(t *testing.T) { // USR-SEA-3, USR-SEA-7
	path, f, s := createSealed(t)
	want(t, call(t, s, "user_commit", commit(acquire(t, s), "r", "none", []object{write("k", 0, value)}, nil)), "ok")
	second, s2 := openSealed(t, path, testKey) // a different open with the earlier key
	before, wrapped, data := f.Fingerprint(), f.data.Load().wrapped, bytes.Clone(f.data.Load().key)
	for _, key := range [][]byte{nil, make([]byte, 31)} {
		if err := f.ChangeKey(context.Background(), key); !errors.Is(err, ErrKey) {
			t.Fatalf("the change gives %v", err)
		}
	}
	if err := f.ChangeKey(context.Background(), otherKey); err != nil {
		t.Fatal(err)
	}
	absent(t, path, wrapped, wrapped[nonceSize:nonceSize+KeySize], data, otherKey)
	if f.Fingerprint() != before || !bytes.Equal(f.data.Load().key, data) {
		t.Fatal("the change of the key changed the content or the data key")
	}
	want(t, call(t, s, "user_list", object{}), "ok")
	want(t, call(t, s2, "user_list", object{}), "storage_error") // the earlier key does not open the store
	second.Close()
	f.Close()
	if _, err := Open(path, Options{Key: testKey}); !errors.Is(err, ErrKey) {
		t.Fatalf("the earlier key gives %v", err)
	}
	f, _ = openSealed(t, path, otherKey)
	f.Close()

	// A stop in a change gives the earlier key again.
	c := process(path, "stop-key", string(testKey))
	c.Env = append(c.Env, "USERSTORE_KEY="+string(otherKey))
	stopped(t, c)
	if len(read(t, path+"-journal")) == 0 {
		t.Fatal("the stop left no journal, so this test shows nothing")
	}
	f, _ = openSealed(t, path, otherKey)
	if f.Fingerprint() != before {
		t.Fatal("the state is different after the stop")
	}
	_, plain, _ := create(t)
	if err := plain.ChangeKey(context.Background(), testKey); !errors.Is(err, ErrKey) {
		t.Fatalf("a plain store gives %v", err)
	}
}

// A file keeps the write-ahead mode, and its log can keep erased bytes. The open changes the mode back.
func TestAWriteAheadLog(t *testing.T) { // USR-SEA-7
	path, f, _ := createSealed(t)
	f.Close()
	raw(t, path, `PRAGMA journal_mode = WAL`)
	f, s := openSealed(t, path, testKey)
	var mode string
	if err := f.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "delete" {
		t.Fatalf("mode %q, error %v", mode, err)
	}
	want(t, call(t, s, "user_info", object{}), "ok")
}

// A restore gives the store a new identity. The storage then makes a new data key with no seal (USR-SEA-3).
func TestANewIdentityGetsANewDataKey(t *testing.T) {
	path, f, s := createSealed(t)
	first := bytes.Clone(f.data.Load().key)
	r := user.Revision{Key: "k", Number: 1, State: user.Live, Type: "t", Value: []byte(value), Request: "r"}
	f.Update(context.Background(), func(x user.Tx) {
		h := x.Head()
		h.StoreID, h.Generation = "store-a", user.Generation{Number: 2, ID: "g2"}
		x.SetHead(h)
		x.PutRevision(r)
	})
	if bytes.Equal(f.data.Load().key, first) {
		t.Fatal("the data key is the same")
	}
	want(t, call(t, s, "user_list", object{}), "ok")
	f.Close()
	f, s = openSealed(t, path, testKey)
	if got := items(call(t, s, "user_list", object{}))[0]["value"]; got != b64(value) {
		t.Fatalf("the value is %v", got)
	}
	var seals int
	if err := f.db.QueryRow(`SELECT seals FROM seal`).Scan(&seals); err != nil || seals != 1 {
		t.Fatalf("%d seals, error %v", seals, err)
	}
}
