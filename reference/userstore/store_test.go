package userstore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/user"
	"github.com/mohanraj00/aavanam/reference/device"
)

// The tests of the user store that a vector cannot express: the file, a stop of a process, two processes and the clock.

const value = "a synthetic value that the erase removes"

type object = map[string]any

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func intent(request, input string, affects ...string) object {
	return object{"request": request, "type": "sample/request/v1", "input": b64(input), "affects": append([]string{}, affects...), "sources": []any{}}
}

func write(key string, expected int, v string) object {
	return object{"key": key, "expected": expected, "type": "sample/text/v1", "value": b64(v), "sources": []any{}}
}

func erase(key string, expected int) object { return object{"key": key, "expected": expected} }

func commit(grant, request, how string, writes, erases []object) object {
	return object{"grant": grant, "request": request, "intent": how, "type": "sample/decision/v1", "decision": b64("done"), "sources": []any{},
		"writes": append([]object{}, writes...), "erases": append([]object{}, erases...)}
}

func call(t *testing.T, s *user.Store, operation string, request any) object {
	t.Helper()
	text, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	var out object
	if err := json.Unmarshal(s.Call(context.Background(), jsontext.S(operation), text).JSON(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// code returns the status of an `ok` result, or the one reason of each other result.
func code(result object) string {
	if reasons := result["reasons"].([]any); len(reasons) == 1 {
		return reasons[0].(object)["code"].(string)
	}
	return result["status"].(string)
}

func want(t *testing.T, result object, expected string) object {
	t.Helper()
	if got := code(result); got != expected {
		t.Fatalf("%s: got %s, want %s", result["operation"], got, expected)
	}
	return result
}

func items(result object) []object {
	var out []object
	for _, i := range result["items"].([]any) {
		out = append(out, i.(object))
	}
	return out
}

func acquire(t *testing.T, s *user.Store) string {
	t.Helper()
	return want(t, call(t, s, "user_acquire", object{"life": 600}), "ok")["grant"].(string)
}

func create(t *testing.T) (string, *File, *user.Store) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a user?%store.sqlite")
	f, err := Create(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return path, f, &user.Store{Storage: f, Debug: true}
}

func open(t *testing.T, path string) (*File, *user.Store) {
	t.Helper()
	f, err := Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f, &user.Store{Storage: f, Debug: true}
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestAStoreOpensOnlyItsOwnForm(t *testing.T) { // USR-ISO-3
	path, f, _ := create(t)
	f.Close()
	if _, err := Create(path, Options{}); err == nil {
		t.Fatal("a create took the file of a store")
	}
	before := read(t, path)
	dir := t.TempDir()
	if err := device.Create(dir); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, device.OutputFile)
	base := read(t, other)
	if _, err := Open(other, Options{}); !errors.Is(err, ErrWrongStore) {
		t.Fatalf("the open of a local output store gives %v", err)
	}
	if !bytes.Equal(read(t, other), base) {
		t.Fatal("the refused open changed the local output store")
	}
	swapped := filepath.Join(dir, device.DeviceFile)
	if err := os.WriteFile(swapped, before, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, openDevice := range map[string]func(string) (*device.Store, *device.Store, error){"open": device.Open, "read-only": device.OpenReadOnly} {
		if _, _, err := openDevice(dir); err == nil {
			t.Fatalf("%s: the device store opened a user store", name)
		}
		if !bytes.Equal(read(t, swapped), before) {
			t.Fatalf("%s: the refused open changed the user store", name)
		}
	}
	text := filepath.Join(dir, "text")
	if err := os.WriteFile(text, []byte("not a database, but a text with some length"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(text, Options{}); !errors.Is(err, ErrWrongStore) {
		t.Fatalf("the open of a text file gives %v", err)
	}
	absent := filepath.Join(dir, "absent")
	if _, err := Open(absent, Options{}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the open of no file gives %v", err)
	}
	if _, err := os.Stat(absent); err == nil {
		t.Fatal("the open made a file")
	}
}

func TestAKeyNeverGivesAPlainStore(t *testing.T) { // USR-SEA-5
	path, f, _ := create(t)
	f.Close()
	before := read(t, path)
	for _, key := range [][]byte{{}, make([]byte, 31), make([]byte, 32)} {
		if _, err := Open(path, Options{Key: key}); !errors.Is(err, ErrKey) {
			t.Fatalf("the open of a plain store with a key gives %v", err)
		}
		if len(key) == KeySize {
			continue
		}
		absent := path + "-new"
		if _, err := Create(absent, Options{Key: key}); !errors.Is(err, ErrKey) {
			t.Fatalf("the create with a key gives %v", err)
		}
		if _, err := os.Stat(absent); err == nil {
			t.Fatal("the create with a key made a file")
		}
	}
	if !bytes.Equal(read(t, path), before) {
		t.Fatal("the refused open changed the store")
	}
	other, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path}).String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Exec(`UPDATE store SET content_form = 'other'`); err != nil {
		t.Fatal(err)
	}
	other.Close()
	if _, err := Open(path, Options{}); !errors.Is(err, ErrWrongStore) {
		t.Fatalf("the open of an unknown content form gives %v", err)
	}
}

func TestTheFileIsForItsOwnerOnly(t *testing.T) {
	path, _, _ := create(t)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, error %v", info.Mode(), err)
	}
}

func TestTheStateStaysAfterAClose(t *testing.T) { // USR-ID-1, USR-ID-2
	path, f, s := create(t)
	grant := acquire(t, s)
	want(t, call(t, s, "user_commit", commit(grant, "r", "none", []object{write("k", 0, "")}, nil)), "ok")
	before, info := f.Fingerprint(), call(t, s, "user_info", object{})
	f.Close()
	again, s := open(t, path)
	if again.Fingerprint() != before || !reflect.DeepEqual(call(t, s, "user_info", object{}), info) {
		t.Fatal("the state is different after a close")
	}
	want(t, call(t, s, "user_acquire", object{"life": 60}), "writer_busy") // the grant is in the store
	if got := items(call(t, s, "user_get", object{"reads": []object{{"key": "k"}}}))[0]["value"]; got != "" {
		t.Fatalf("the empty value is %v", got)
	}
}

func TestAnEraseLeavesNoBytesInTheFile(t *testing.T) { // USR-ERS-3
	path, _, s := create(t)
	grant := acquire(t, s)
	want(t, call(t, s, "user_intent", intent("r1", value, "k")), "ok")
	want(t, call(t, s, "user_commit", commit(grant, "r1", "stored", []object{write("k", 0, value), write("large", 0, strings.Repeat(value, 1000))}, nil)), "ok")
	if !bytes.Contains(read(t, path), []byte(value)) {
		t.Fatal("the file does not have the value before the erase")
	}
	want(t, call(t, s, "user_commit", commit(grant, "r2", "none", nil, []object{erase("k", 1), erase("large", 1)})), "ok")
	files, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(files) != 1 {
		t.Fatalf("files %v, error %v", files, err)
	}
	if data := read(t, path); bytes.Contains(data, []byte(value)) || bytes.Contains(data, []byte(b64(value))) {
		t.Fatal("the file has the erased value")
	}
}

func TestAKeyWithANulCharacter(t *testing.T) { // USR-REC-1, USR-REC-5
	_, _, s := create(t)
	keys := []string{"a", "a\x00", "a\x00b", "b", "\uffee", "\U0001f600"}
	var writes []object
	for _, k := range keys {
		writes = slices.Insert(writes, 0, write(k, 0, k))
	}
	want(t, call(t, s, "user_commit", commit(acquire(t, s), "r", "none", writes, nil)), "ok")
	for prefix, expected := range map[string][]string{"": keys, "a\x00": keys[1:3], "b": keys[3:4], "c": nil} {
		var got []string
		for _, i := range items(call(t, s, "user_list", object{"prefix": prefix})) {
			got = append(got, i["key"].(string))
		}
		if !slices.Equal(got, expected) {
			t.Fatalf("prefix %q: keys %q", prefix, got)
		}
	}
}

func TestTheClock(t *testing.T) { // USR-WRT-5
	_, _, s := create(t)
	base := time.Now()
	now := time.Duration(0)
	s.Clock = func() time.Time { return base.Add(now) }
	none := func(grant, request string) object { return commit(grant, request, "none", nil, nil) }
	life := func() string {
		return want(t, call(t, s, "user_acquire", object{"life": 60}), "ok")["grant"].(string)
	}
	grant := life()
	now = 60*time.Second - time.Millisecond
	want(t, call(t, s, "user_commit", none(grant, "r")), "ok")
	now = 60 * time.Second
	want(t, call(t, s, "user_commit", none(grant, "r2")), "writer_lost")
	now = 0 // the store recorded the end, so the grant does not get the role back
	want(t, call(t, s, "user_commit", none(grant, "r2")), "writer_lost")
	grant = life()
	held := intent("i", "input")
	held["grant"] = grant
	now = 100 * time.Second // an intent with the grant also records the end (USR-REQ-10)
	want(t, call(t, s, "user_intent", held), "writer_lost")
	now = 0
	want(t, call(t, s, "user_intent", held), "writer_lost")
	grant = life()
	now = 100 * time.Second // a request with a wrong form also finds the end
	want(t, call(t, s, "user_ack", object{}), "field_count")
	now = 0
	want(t, call(t, s, "user_commit", none(grant, "r2")), "writer_lost")
	grant = life()
	now = -1e6 * time.Second
	want(t, call(t, s, "user_acquire", object{"life": 60}), "writer_busy")
	now += 61 * time.Second // the life started again at the time that the last call found
	want(t, call(t, s, "user_commit", none(grant, "r2")), "writer_lost")
}

func TestAStorageErrorHasNoValues(t *testing.T) { // USR-PRF-5, STS-MAL-1
	path, _, s := create(t)
	other, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path}).String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Exec(`DROP TABLE revisions`); err != nil {
		t.Fatal(err)
	}
	other.Close()
	result := want(t, call(t, s, "user_get", object{"reads": []object{{"key": "k"}}}), "storage_error")
	if result["store_id"] != nil || result["generation"] != nil || result["sequence"] != nil || len(items(result)) != 0 {
		t.Fatalf("the result has values: %v", result)
	}
	want(t, call(t, s, "user_info", object{}), "ok") // the connection stays usable
}

func TestACallAfterItsDeadlineChangesNothing(t *testing.T) { // STS-MAL-2
	_, f, s := create(t)
	before := f.Fingerprint()
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	text, _ := json.Marshal(intent("r", "input"))
	e := s.Call(ctx, jsontext.S("user_intent"), text)
	if e.Status != "failed" || e.Reasons[0].Code != "deadline_exceeded" || f.Fingerprint() != before {
		t.Fatalf("status %s, reasons %v", e.Status, e.Reasons)
	}
	want(t, call(t, s, "user_intent", intent("r", "input")), "ok")
}

func TestARequestThatIsNotJSON(t *testing.T) { // STS-MAL-1, USR-PRF-5
	_, _, s := create(t)
	for text, expected := range map[string]string{`{`: "malformed_json", `{"life": 1, "life": 2}`: "duplicate_key", `7`: "field_type"} {
		e := s.Call(context.Background(), jsontext.S("user_acquire"), []byte(text))
		if e.Reasons[0].Code != expected || e.Fields[0].Val.Str == "" {
			t.Errorf("%s: reasons %v, fields %v", text, e.Reasons, e.Fields)
		}
	}
}

func TestEachOperationOfTheBaseProfileIsRefused(t *testing.T) { // USR-PRF-4
	_, f, s := create(t)
	before := f.Fingerprint()
	for _, operation := range append(ops.Operations(), "no_such_operation", "user_restore") {
		expected := "unsupported_role"
		switch {
		case ops.Reserved[operation] != "":
			expected = "reserved_profile"
		case strings.HasPrefix(operation, "producer_"):
			expected = "producer_section_absent"
		case !ops.Known(operation):
			expected = "unsupported_operation"
		}
		for _, request := range []any{object{}, nil, 7} {
			if result := want(t, call(t, s, operation, request), expected); len(items(result)) != 0 {
				t.Fatalf("%s has items", operation)
			}
		}
	}
	if f.Fingerprint() != before {
		t.Fatal("a refusal changed the store")
	}
}

// stopping is a storage that stops the process in an update, at the call of one method.
type stopping struct {
	user.Storage
	place string
}

type stoppingTx struct {
	user.Tx
	place string
}

func (s stopping) Update(ctx context.Context, f func(user.Tx)) {
	s.Storage.Update(ctx, func(tx user.Tx) { f(stoppingTx{tx, s.place}) })
}

func (t stoppingTx) at(place string) {
	if t.place == place {
		os.Exit(9)
	}
}

func (t stoppingTx) PutRevision(r user.Revision) { t.Tx.PutRevision(r); t.at("revision") }
func (t stoppingTx) AddErase(e user.Erase)       { t.Tx.AddErase(e); t.at("erase") }
func (t stoppingTx) PutRequest(r user.Request) {
	t.Tx.PutRequest(r)
	if r.State != user.Erased {
		t.at("receipt")
	}
}

// TestProcess is the body of a different process of the tests below.
func TestProcess(t *testing.T) {
	path, role, arg := os.Getenv("USERSTORE_PATH"), os.Getenv("USERSTORE_ROLE"), os.Getenv("USERSTORE_ARG")
	if path == "" {
		t.Skip("only a different test starts this")
	}
	var o Options
	if key := os.Getenv("USERSTORE_KEY"); key != "" {
		o.Key = []byte(key)
	}
	f, err := Open(path, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	s := &user.Store{Storage: f, Debug: true}
	switch role {
	case "stop-key":
		f.use.Lock()
		f.run(context.Background(), `BEGIN IMMEDIATE`, func(x *tx) {
			changed, err := wrap([]byte(arg), x.data.key, x.head)
			raise(err)
			x.exec(`UPDATE seal SET wrapped = ?`, changed.wrapped)
			x.exec(`PRAGMA cache_size = 1`)
			x.exec(`PRAGMA cache_spill = 1`)
			x.exec(`CREATE TABLE filler (v BLOB)`)
			x.exec(`INSERT INTO filler VALUES (zeroblob(9000000))`) // the change goes to the file before the commit
			os.Exit(9)
		})
	case "stop":
		grant, place, _ := strings.Cut(arg, " ")
		s.Storage = stopping{f, place}
		call(t, s, "user_commit", decision(grant))
		if place == "after" {
			os.Exit(9)
		}
	case "stop-large":
		s.Storage = stopping{f, "receipt"}
		large := strings.Repeat("x", 9_000_000)
		call(t, s, "user_commit", commit(arg, "r2", "none", []object{write("k", 1, large), write("n", 0, large)}, nil))
	case "acquire":
		fmt.Println("result:" + code(call(t, s, "user_acquire", object{"life": 60})))
	case "intents":
		for n := range 10 {
			for { // the input contains its own number (USR-REQ-9)
				number := int(call(t, s, "user_info", object{})["last_number"].(float64)) + 1
				request := intent(fmt.Sprintf("%s-%d", arg, n), fmt.Sprintf("event %d", number))
				request["number"] = number
				result := call(t, s, "user_intent", request)
				if code(result) == "ok" {
					break
				}
				want(t, result, "number_moved")
			}
		}
	}
}

func decision(grant string) object {
	return commit(grant, "r2", "none", []object{write("n", 0, "new")}, []object{erase("k", 1)})
}

func process(path, role, arg string) *exec.Cmd {
	c := exec.Command(os.Args[0], "-test.run=^TestProcess$")
	c.Env = append(os.Environ(), "USERSTORE_PATH="+path, "USERSTORE_ROLE="+role, "USERSTORE_ARG="+arg)
	return c
}

func TestAStopInACommit(t *testing.T) { // USR-CMT-8
	path, f, s := create(t)
	grant := acquire(t, s)
	want(t, call(t, s, "user_intent", intent("open", "input")), "ok")
	want(t, call(t, s, "user_commit", commit(grant, "r1", "none", []object{write("k", 0, value)}, nil)), "ok")
	before := f.Fingerprint()
	f.Close()
	for _, place := range []string{"revision", "erase", "receipt", "after"} {
		out, err := process(path, "stop", grant+" "+place).CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 9 {
			t.Fatalf("%s: error %v\n%s", place, err, out)
		}
		again, s := open(t, path)
		if same := again.Fingerprint() == before; same != (place != "after") {
			t.Fatalf("%s: the state before the commit: %v", place, same)
		}
		want(t, call(t, s, "user_request", object{"request": "open"}), "ok") // the intent from before the stop stays
		if place == "after" {                                                // the retry gives the receipt (USR-CMT-4)
			if item := items(want(t, call(t, s, "user_commit", decision(grant)), "ok"))[0]; item["repeated"] != true {
				t.Fatalf("the retry wrote the commit again: %v", item)
			}
		}
		again.Close()
	}
}

// A commit that is larger than the page cache of SQLite writes to the file before its end. A stop then leaves a rollback
// journal that the next open must apply.
func TestAStopInALargeCommit(t *testing.T) { // USR-CMT-8
	path, f, s := create(t)
	grant := acquire(t, s)
	want(t, call(t, s, "user_commit", commit(grant, "r1", "none", []object{write("k", 0, value)}, nil)), "ok")
	before, bytesBefore := f.Fingerprint(), read(t, path)
	f.Close()
	out, err := process(path, "stop-large", grant).CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 9 {
		t.Fatalf("error %v\n%s", err, out)
	}
	if bytes.Equal(read(t, path), bytesBefore) || len(read(t, path+"-journal")) == 0 {
		t.Fatal("the stop left no change to remove, so this test shows nothing")
	}
	again, _ := open(t, path)
	if again.Fingerprint() != before {
		t.Fatal("the open does not give the state before the commit")
	}
}

// A refused open changes no byte of a different store, also if that store has a journal to apply.
func TestARefusedOpenLeavesAJournal(t *testing.T) { // USR-ISO-3
	path := filepath.Join(t.TempDir(), "other.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, statement := range []string{`PRAGMA user_version = 7`, `CREATE TABLE notes (v BLOB)`, `INSERT INTO notes VALUES (zeroblob(9000000))`,
		`BEGIN`, `UPDATE notes SET v = randomblob(9000000)`} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	stopped := path + "-stopped" // the files of a process that stopped here
	files := map[string][]byte{stopped: read(t, path), stopped + "-journal": read(t, path+"-journal")}
	for name, data := range files {
		if err := os.WriteFile(name, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Open(stopped, Options{}); !errors.Is(err, ErrWrongStore) {
		t.Fatalf("the open gives %v", err)
	}
	for name, data := range files {
		if !bytes.Equal(read(t, name), data) {
			t.Fatalf("the refused open changed %s", filepath.Base(name))
		}
	}
}

func TestManyProcesses(t *testing.T) { // USR-PRF-8, USR-REQ-4, USR-REQ-9, USR-WRT-1
	path, _, s := create(t)
	outputs := func(role string) []string {
		var runs []*exec.Cmd
		var texts []*bytes.Buffer
		for n := range 4 {
			c, out := process(path, role, fmt.Sprint(n)), &bytes.Buffer{}
			c.Stdout, c.Stderr = out, out
			if err := c.Start(); err != nil {
				t.Fatal(err)
			}
			runs, texts = append(runs, c), append(texts, out)
		}
		var out []string
		for n, c := range runs {
			if err := c.Wait(); err != nil {
				t.Fatalf("%s: %v\n%s", role, err, texts[n])
			}
			out = append(out, texts[n].String())
		}
		return out
	}
	outputs("intents")
	found := items(call(t, s, "user_requests", object{}))
	if len(found) != 40 {
		t.Fatalf("%d intents", len(found))
	}
	for n, i := range found {
		if i["number"] != float64(n+1) || i["intent"].(object)["input"] != b64(fmt.Sprintf("event %d", n+1)) {
			t.Fatalf("intent %d is %v", n+1, i)
		}
	}
	got := 0
	for _, text := range outputs("acquire") {
		if strings.Contains(text, "result:ok") {
			got++
		} else if !strings.Contains(text, "result:writer_busy") {
			t.Fatal(text)
		}
	}
	if got != 1 {
		t.Fatalf("%d processes have the writer role", got)
	}
}

func TestEachGivesTheOrderOfUTF8(t *testing.T) { // USR-BAK-2
	file, err := Create(filepath.Join(t.TempDir(), "user.sqlite"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	erased := user.Revision{Key: "\uff5e", Number: 1, State: user.Erased}
	live := user.Revision{Key: "a", Number: 1, State: user.Live, Type: "t", Value: []byte("v"), Sources: []user.Source{{Request: "\U0001f600"}}, Request: "\U0001f600"}
	receipt := user.Receipt{Type: "t", Decision: []byte("d"), Sources: []user.Source{}, Writes: []user.Change{{Key: "a", Revision: 1}}, Erases: []user.Change{},
		Sequence: 1, Generation: user.Generation{Number: 1, ID: "g"}}
	file.Update(context.Background(), func(tx user.Tx) {
		for _, r := range []user.Revision{{Key: "\U0001f600", Number: 1, State: user.Erased}, erased, {Key: "a", Number: 10, State: user.Erased}, live} {
			tx.PutRevision(r)
		}
		tx.PutRequest(user.Request{Key: "\U0001f600", State: user.Committed, Receipt: &receipt})
		tx.PutRequest(user.Request{Key: "\uff5e", Number: 1, State: user.Erased})
	})
	var order []string
	file.View(context.Background(), func(tx user.Tx) {
		tx.Each(func(r user.Revision) {
			order = append(order, fmt.Sprint(r.Key, r.Number))
			if r.State == user.Live && !reflect.DeepEqual(r, live) {
				t.Errorf("%+v", r)
			}
		}, func(r user.Request) {
			order = append(order, r.Key)
			if r.Receipt != nil && !reflect.DeepEqual(*r.Receipt, receipt) {
				t.Errorf("%+v", r.Receipt)
			}
		})
		tx.LiveLinks(func(user.Revision) {}, func(r user.Request) {
			if !reflect.DeepEqual(r.Receipt.Writes, receipt.Writes) {
				t.Errorf("%+v", r.Receipt)
			}
		})
	})
	if want := []string{"a1", "a10", "\uff5e1", "\U0001f6001", "\uff5e", "\U0001f600"}; !slices.Equal(order, want) {
		t.Errorf("%q in place of %q", order, want)
	}
}
