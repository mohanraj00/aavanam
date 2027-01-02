package user

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
)

// The tests use the fixed bodies of conformance/user-backup/, as tests/test_user_backup.py does.

// memory is a user store in memory, for these tests.
type memory struct {
	head      Head
	revisions map[string][]Revision
	requests  map[string]Request
	erases    []Erase
}

func newMemory() *memory {
	return &memory{head: NewHead(), revisions: map[string][]Revision{}, requests: map[string]Request{}}
}

func (m *memory) View(_ context.Context, f func(Tx)) { f(m) }

func (m *memory) Update(_ context.Context, f func(Tx)) {
	old := *m
	old.revisions, old.requests, old.erases = map[string][]Revision{}, maps.Clone(m.requests), slices.Clone(m.erases)
	for key, list := range m.revisions {
		old.revisions[key] = slices.Clone(list)
	}
	done := false
	defer func() {
		if !done {
			*m = old
		}
	}()
	f(m)
	done = true
}

func (m *memory) Head() Head     { return m.head }
func (m *memory) SetHead(h Head) { m.head = h }

func (m *memory) Current(key string) int64 {
	if list := m.revisions[key]; len(list) > 0 {
		return list[len(list)-1].Number
	}
	return 0
}

func (m *memory) Revision(key string, number int64) (Revision, bool) {
	for _, r := range m.revisions[key] {
		if r.Number == number {
			return r, true
		}
	}
	return Revision{}, false
}

func (m *memory) List(string, string, int64) []Revision { panic("these tests do not list") }

func (m *memory) Request(key string) (Request, bool) {
	r, has := m.requests[key]
	return r, has
}

func (m *memory) RequestNumber(int64) (Request, bool) { panic("these tests do not read by number") }
func (m *memory) Requests(states []string, after, _ int64) []Request {
	out := slices.DeleteFunc(slices.Collect(maps.Values(m.requests)), func(r Request) bool {
		return !slices.Contains(states, r.State) || r.Number <= after
	})
	slices.SortFunc(out, func(a, b Request) int { return int(a.Number - b.Number) })
	return out
}

func (m *memory) Erases(after int64) []Erase {
	list := slices.DeleteFunc(slices.Clone(m.erases), func(e Erase) bool { return e.Sequence <= after })
	slices.SortFunc(list, func(a, b Erase) int {
		if a.Sequence != b.Sequence {
			return int(a.Sequence - b.Sequence)
		}
		return int(a.Position - b.Position)
	})
	return list
}

func (m *memory) LiveLinks(revision func(Revision), request func(Request)) {
	m.Each(func(r Revision) {
		if r.State == Live {
			revision(r)
		}
	}, func(r Request) {
		if r.State != Erased {
			request(r)
		}
	})
}

func (m *memory) Each(revision func(Revision), request func(Request)) {
	for _, key := range slices.Sorted(maps.Keys(m.revisions)) {
		for _, r := range m.revisions[key] {
			revision(r)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(m.requests)) {
		request(m.requests[key])
	}
}

func (m *memory) PutRevision(r Revision) {
	list := slices.DeleteFunc(m.revisions[r.Key], func(x Revision) bool { return x.Number == r.Number })
	list = append(list, r)
	slices.SortFunc(list, func(a, b Revision) int { return int(a.Number - b.Number) })
	m.revisions[r.Key] = list
}

func (m *memory) PutRequest(r Request) { m.requests[r.Key] = r }
func (m *memory) AddErase(e Erase)     { m.erases = append(m.erases, e) }

type backupCase struct {
	Title            string
	Body, Result     string
	Steps            [][]json.RawMessage
	EraseList        json.RawMessage `json:"erase_list"`
	NewestGeneration int64           `json:"newest_generation"`
	Edit             []string
	Cut              int
	Swap             []int
	Inputs           json.RawMessage
	Reason           string
}

// The key and the file ID of the first file of files.json.
var fixedKey, fixedID = sequence(0, 32), sequence(160, 16)

func sequence(first, count int) []byte {
	out := make([]byte, count)
	for i := range out {
		out[i] = byte(first + i)
	}
	return out
}

const folder = "../../../conformance/user-backup"

func fixed(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(folder, name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func cases(t *testing.T, group string) []backupCase {
	t.Helper()
	var all map[string]json.RawMessage
	var out []backupCase
	if err := json.Unmarshal(fixed(t, "cases.json"), &all); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(all[group], &out); err != nil || len(out) == 0 {
		t.Fatal(group, err, len(out))
	}
	return out
}

// inputs returns the request of a restore (USR-BAK-14). `restored` puts the file in it.
func (c backupCase) inputs() string {
	list := "[]"
	if c.EraseList != nil {
		list = string(c.EraseList)
	}
	newest, _ := json.Marshal(c.NewestGeneration)
	return `{"key":"` + base64.StdEncoding.EncodeToString(fixedKey) + `","file":"$file","expected_store_id":"store-a","erase_list":` + list + `,"newest_generation":` + string(newest) + `}`
}

// changed returns the body of a case with its one fault.
func (c backupCase) changed(t *testing.T) []byte {
	t.Helper()
	text := string(fixed(t, c.Body))
	for i := 0; i < len(c.Edit); i += 2 {
		if strings.Count(text, c.Edit[i]) != 1 {
			t.Fatal(c.Title, c.Edit[i])
		}
		text = strings.Replace(text, c.Edit[i], c.Edit[i+1], 1)
	}
	lines := strings.SplitAfter(text, "\n")
	if c.Swap != nil {
		lines[c.Swap[0]], lines[c.Swap[1]] = lines[c.Swap[1]], lines[c.Swap[0]]
	}
	if c.Cut > 0 {
		lines = lines[:len(lines)-1-c.Cut] // the text after the last line feed is empty
	}
	return []byte(strings.Join(lines, ""))
}

// attempt returns the reason of a refusal, or an empty string.
func attempt(f func()) (code string) {
	defer func() {
		if p := recover(); p != nil {
			refusal, ok := p.(*envelope.Failure)
			if !ok {
				panic(p)
			}
			code = refusal.Reasons[0].Code
		}
	}()
	f()
	return ""
}

func restored(t *testing.T, m *memory, data []byte, inputs string, most int) string {
	t.Helper()
	file := base64.StdEncoding.EncodeToString(sealFile(fixedKey, fixedID, data))
	request, formError := jsontext.Parse([]byte(strings.Replace(inputs, "$file", file, 1)), jsontext.Strict)
	if formError != nil {
		t.Fatal(formError)
	}
	return attempt(func() {
		m.Update(context.Background(), func(tx Tx) {
			out := answer(&call{tx: tx, head: tx.Head(), request: request}, func(c *call) result { return restore(c, most) }, "user_restore", nil)
			if out.status != "ok" {
				panic(&envelope.Failure{Status: out.status, Reasons: out.reasons})
			}
		})
	})
}

// named returns the body with the names of the fixtures in the place of the random IDs.
func named(m *memory, store, generation string) string {
	return strings.NewReplacer(m.head.StoreID, store, m.head.Generation.ID, generation).Replace(string(body(m, bodyLimit)))
}

func TestExportGivesTheFixedBytes(t *testing.T) { // USR-BAK-2, USR-BAK-3
	for _, c := range cases(t, "exports") {
		m := newMemory()
		s := &Store{Storage: m, Debug: true}
		run := func(operation string, request []byte) envelope.Envelope {
			out := s.Call(context.Background(), jsontext.S(operation), request)
			if out.Status != "ok" {
				t.Fatalf("%s: %s: %s", c.Title, operation, out.JSON())
			}
			return out
		}
		run("user_acquire", []byte(`{"life":600}`))
		for _, step := range c.Steps {
			var operation string
			if err := json.Unmarshal(step[0], &operation); err != nil {
				t.Fatal(err)
			}
			run(operation, bytes.ReplaceAll(step[1], []byte("$grant"), []byte(m.head.Writer)))
		}
		if got, want := named(m, "store-a", "g1"), string(fixed(t, c.Body)); got != want {
			t.Errorf("%s:\n%s\nin place of\n%s", c.Title, got, want)
		}
	}
}

func TestRestoreGivesTheFixedState(t *testing.T) { // USR-BAK-8
	for _, c := range cases(t, "restores") {
		m := newMemory()
		old := m.head.Generation.ID
		if code := restored(t, m, fixed(t, c.Body), c.inputs(), bodyLimit); code != "" {
			t.Errorf("%s: %s", c.Title, code)
			continue
		}
		if got, want := named(m, "store-a", "new"), string(fixed(t, c.Result)); got != want {
			t.Errorf("%s:\n%s\nin place of\n%s", c.Title, got, want)
		}
		if id := m.head.Generation.ID; id == old || id == "g1" || m.head.Writer != "" {
			t.Errorf("%s: %+v", c.Title, m.head)
		}
		again := newMemory() // a second backup and restore loses nothing
		first := body(m, bodyLimit)
		if code := restored(t, again, first, backupCase{EraseList: c.EraseList}.inputs(), bodyLimit); code != "" {
			t.Errorf("%s: the second restore: %s", c.Title, code)
			continue
		}
		_, want, _ := bytes.Cut(first, []byte("\n"))
		if _, got, _ := bytes.Cut(body(again, bodyLimit), []byte("\n")); !bytes.Equal(got, want) {
			t.Errorf("%s: the second restore:\n%s\nin place of\n%s", c.Title, got, want)
		}
	}
}

func refused(t *testing.T, title string, m *memory, data []byte, inputs string, most int, want string) {
	t.Helper()
	before := string(body(m, bodyLimit))
	if got := restored(t, m, data, inputs, most); got != want {
		t.Errorf("%s: %q in place of %q", title, got, want)
	}
	if string(body(m, bodyLimit)) != before {
		t.Errorf("%s: the store changed", title)
	}
}

func TestBodyWithAFaultIsRefused(t *testing.T) { // USR-BAK-5
	for _, c := range cases(t, "invalid") {
		refused(t, c.Title, newMemory(), c.changed(t), backupCase{}.inputs(), bodyLimit, "backup_invalid")
	}
	refused(t, "not UTF-8", newMemory(), []byte("\xff\n"), backupCase{}.inputs(), bodyLimit, "backup_invalid")
	refused(t, "deep", newMemory(), []byte(strings.Repeat("[", 100000)+"\n"), backupCase{}.inputs(), bodyLimit, "backup_invalid")
}

func TestInputsWithAFaultAreRefused(t *testing.T) { // USR-BAK-6, USR-BAK-7
	for _, c := range cases(t, "refused") {
		both := strings.Replace(backupCase{}.inputs(), `"expected_store_id":"store-a","erase_list":[],"newest_generation":0}`, string(c.Inputs)[1:], 1)
		if string(c.Inputs) == "{}" {
			both = `{}`
		}
		refused(t, c.Title, newMemory(), fixed(t, "before.jsonl"), both, bodyLimit, c.Reason)
	}
}

func TestOrderOfTheChecksAndTheLimit(t *testing.T) { // USR-BAK-4, USR-BAK-7
	data, right := fixed(t, "before.jsonl"), backupCase{}.inputs()
	wrong := strings.Replace(right, "store-a", "store-b", 1)
	held, used := newMemory(), newMemory()
	held.head.Writer = "g"
	if code := restored(t, used, data, right, len(data)); code != "" {
		t.Fatal(code)
	}
	for _, m := range []*memory{held, used} {
		refused(t, "the form", m, nil, `{}`, 1, "field_count")
		refused(t, "a store that is not new", m, []byte("xx"), wrong, 1, "store_not_empty")
	}
	refused(t, "the size", newMemory(), []byte("xx"), wrong, 1, "backup_too_large")
	refused(t, "the body", newMemory(), []byte("xx"), wrong, bodyLimit, "backup_invalid")
	refused(t, "one byte more", newMemory(), data, right, len(data)-1, "backup_too_large")
	size := len(body(used, bodyLimit))
	if code := attempt(func() { body(used, size) }); code != "" {
		t.Error(code)
	}
	if code := attempt(func() { body(used, size-1) }); code != "backup_too_large" {
		t.Error(code)
	}
}

type backupFile struct {
	Title, Body, Reason                   string
	Key, MacKey, S, FileKey, FileID, File []byte
}

func files(t *testing.T, group string) (out []backupFile) {
	t.Helper()
	var all map[string]json.RawMessage
	if err := json.Unmarshal(fixed(t, "files.json"), &all); err != nil {
		t.Fatal(err)
	}
	var list []map[string]any
	if err := json.Unmarshal(all[group], &list); err != nil || len(list) == 0 {
		t.Fatal(group, err)
	}
	for _, c := range list {
		data := func(name string) []byte {
			text, _ := c[name].(string)
			b, err := base64.StdEncoding.DecodeString(text)
			if err != nil {
				t.Fatal(err)
			}
			return b
		}
		f := backupFile{Key: data("key"), MacKey: data("mac_key"), S: data("s"), FileKey: data("file_key"), FileID: data("file_id"), File: data("file")}
		f.Title, _ = c["title"].(string)
		f.Body, _ = c["body"].(string)
		f.Reason, _ = c["reason"].(string)
		out = append(out, f)
	}
	return out
}

func TestTheFixedFiles(t *testing.T) { // USR-BAK-11, USR-BAK-12
	for _, c := range files(t, "files") {
		data := fixed(t, c.Body)
		for name, pair := range map[string][2][]byte{
			"mac_key": {derive(c.Key, nil, " mac"), c.MacKey}, "s": {synthetic(c.Key, c.File[:headerSize], data), c.S},
			"file_key": {derive(c.Key, c.S, " file"), c.FileKey}, "file": {sealFile(c.Key, c.FileID, data), c.File},
			"body": {openFile(c.Key, c.File, bodyLimit), data},
		} {
			if !bytes.Equal(pair[0], pair[1]) {
				t.Errorf("%s: %s", c.Title, name)
			}
		}
	}
}

func TestAFileWithAFaultIsRefused(t *testing.T) { // USR-BAK-7
	for _, c := range files(t, "refused") {
		code := attempt(func() { checked(openFile(c.Key, c.File, bodyLimit)) })
		if code != c.Reason {
			t.Errorf("%s: %q in place of %q", c.Title, code, c.Reason)
		}
	}
	file := files(t, "files")[1].File
	for n := range file {
		changed := bytes.Clone(file)
		changed[n] ^= 128
		want := "backup_refused"
		if n < len(fileFormat) {
			want = "unknown_backup_format"
		}
		if code := attempt(func() { openFile(fixedKey, changed, bodyLimit) }); code != want {
			t.Errorf("byte %d: %q", n, code)
		}
	}
}

func TestExportMakesARandomFileID(t *testing.T) { // USR-BAK-14
	m := newMemory()
	s := &Store{Storage: m, Debug: true}
	before := string(body(m, bodyLimit))
	run := func(more string) [2]string {
		out := s.Call(context.Background(), jsontext.S("user_export"), []byte(`{"key":"`+base64.StdEncoding.EncodeToString(fixedKey)+`"`+more+`}`))
		if out.Status != "ok" || len(out.Items) != 1 {
			t.Fatalf("%s", out.JSON())
		}
		var got struct {
			Items []struct {
				FileID string `json:"file_id"`
				File   string
			}
		}
		if err := json.Unmarshal(out.JSON(), &got); err != nil {
			t.Fatal(err)
		}
		return [2]string{got.Items[0].FileID, got.Items[0].File}
	}
	one, two := run(""), run("")
	if one[0] == two[0] || one[1] == two[1] {
		t.Error("two exports have one file ID")
	}
	if again := run(`,"file_id":"` + one[0] + `"`); again != one {
		t.Error("equal inputs gave different files")
	}
	if string(body(m, bodyLimit)) != before {
		t.Error("an export changed the store")
	}
}
