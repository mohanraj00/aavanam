package transfer_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/check"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/storagetest"
	"github.com/mohanraj00/aavanam/backend/internal/read"
	"github.com/mohanraj00/aavanam/backend/internal/transfer"
	"github.com/mohanraj00/aavanam/backend/internal/write"
	"github.com/mohanraj00/aavanam/backend/signature"
)

// imports is the record of each `ok` import of a device store (DEV-UPD-2).
type imports struct {
	mu    sync.Mutex
	roots [][]string
	fail  bool // the record gives a storage fault
}

func (x *imports) ImportRoots() []string { return nil }

func (x *imports) PutImport(roots []string) {
	if x.fail {
		ops.Raise(errors.New("the record failed"))
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.roots = append(x.roots, roots)
}

// logged is a storage in memory whose Tx has an import record.
type logged struct {
	mem *memstore.Store
	*imports
}

type session struct {
	ops.Session
	*imports
}

type tx struct {
	ops.Tx
	*imports
}

func (s *logged) Session(ctx context.Context) ops.Session {
	return session{s.mem.Session(ctx), s.imports}
}

func (s session) Update(fn func(t ops.Tx)) { s.Session.Update(func(t ops.Tx) { fn(tx{t, s.imports}) }) }

const profile = `"descriptor_profile":"aavanam/base/v1"`

func ref(t *testing.T, desc string) string {
	t.Helper()
	value, err := jsontext.Parse([]byte(desc), jsontext.Strict)
	if err != nil {
		t.Fatal(err)
	}
	normal, refusal := check.Normal(value)
	if refusal != nil {
		t.Fatal(refusal)
	}
	return canon.Revision(normal)
}

func registry() *ops.Registry {
	r := ops.NewRegistry()
	read.Register(r)
	write.Register(r)
	transfer.Register(r)
	return r
}

func call(t *testing.T, store *ops.Store, operation, request string) envelope.Envelope {
	t.Helper()
	return store.Call(context.Background(), jsontext.S(operation), []byte(request))
}

// exported returns the bundle of one snapshot that a writer store exports, and the ref of the snapshot.
func exported(t *testing.T) (jsontext.Value, string) {
	t.Helper()
	writer := ops.New(ops.Writer, memstore.New(), registry())
	bindings := `{` + profile + `,"kind":"binding-set"}`
	unit := `{` + profile + `,"kind":"knowledge-unit","binding_set":"` + ref(t, bindings) + `"}`
	snapshot := `{` + profile + `,"kind":"snapshot","collection":"c","units":["` + ref(t, unit) + `"]}`
	var texts []string
	for _, d := range []string{bindings, unit, snapshot} {
		texts = append(texts, string(canon.AppendString(nil, d)))
	}
	if e := call(t, writer, "put", `{"descriptors":[`+strings.Join(texts, ",")+`]}`); e.Status != "ok" {
		t.Fatalf("put: %s", e.JSON())
	}
	opened := call(t, writer, "open_context", `{"roots":["`+ref(t, snapshot)+`"],"capabilities":["aavanam/export/v1"]}`)
	if opened.Status != "ok" {
		t.Fatalf("open_context: %s", opened.JSON())
	}
	answer := call(t, writer, "export", `{"context":"`+opened.Context.Str+`","roots":["`+ref(t, snapshot)+`"]}`)
	if answer.Status != "ok" {
		t.Fatalf("export: %s", answer.JSON())
	}
	var bundle jsontext.Value
	for _, f := range answer.Fields {
		if f.Key == "bundle" {
			bundle = f.Val
		}
	}
	return bundle, ref(t, snapshot)
}

// Each `ok` import of a device store adds one record with the roots of the bundle, also an import of
// objects that the store has. An import that is not `ok` adds no record (DEV-UPD-2, BUN-UPD-6). The record
// is in the update of the import, so a failure of the record leaves the store unchanged (DEV-UPD-1, BUN-IMP-4).
func TestDeviceImportRecord(t *testing.T) {
	bundle, root := exported(t)
	request := string(canon.Canonical(jsontext.O(jsontext.M("bundle", bundle))))
	storage := &logged{mem: memstore.New(), imports: &imports{}}
	device := ops.New(ops.Device, storage, registry())
	for n := 0; n < 2; n++ {
		if e := call(t, device, "import", request); e.Status != "ok" {
			t.Fatalf("import %d: %s", n, e.JSON())
		}
	}
	want := [][]string{{root}, {root}}
	if !reflect.DeepEqual(storage.roots, want) {
		t.Fatalf("records %v, want %v", storage.roots, want)
	}
	incomplete := strings.Replace(request, `"roots":["`, `"roots":["sha256:`+strings.Repeat("0", 64)+`","`, 1)
	if e := call(t, device, "import", incomplete); e.Status == "ok" {
		t.Fatalf("an import with an absent root: %s", e.JSON())
	}
	if len(storage.roots) != 2 {
		t.Fatalf("an import that is not ok added a record: %v", storage.roots)
	}
	broken := &logged{mem: memstore.New(), imports: &imports{fail: true}}
	empty := broken.mem.Fingerprint()
	if e := call(t, ops.New(ops.Device, broken, registry()), "import", request); e.Status != "failed" {
		t.Fatalf("an import whose record failed: %s", e.JSON())
	}
	if broken.mem.Fingerprint() != empty {
		t.Fatal("an import whose record failed changed the store")
	}
}

// signedText adds the signature of the key to the JSON text of a statement or of a key set document (SGN-SIG-1).
func signedText(t *testing.T, key ed25519.PrivateKey, text string) string {
	t.Helper()
	value, err := jsontext.Parse([]byte(text), jsontext.Strict)
	if err != nil {
		t.Fatal(err)
	}
	message, signedErr := signature.SignedBytes(value)
	if signedErr != nil {
		t.Fatal(signedErr)
	}
	signed := base64.StdEncoding.EncodeToString(ed25519.Sign(key, message))
	return text[:len(text)-1] + `,"signature":"` + signed + `"}`
}

// SGN-IMP-1, SGN-IMP-2: a device store on the storage in memory does the checks of a signed bundle with the
// trust state that its operations wrote. A device store whose storage gives no trust state does no import.
func TestSignedImportOnTheStorageInMemory(t *testing.T) {
	bundle, _ := exported(t)
	seed := func(b byte) ed25519.PrivateKey {
		return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{b}, ed25519.SeedSize))
	}
	public := func(key ed25519.PrivateKey) string {
		return base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
	}
	root, signer, other := seed(1), seed(2), seed(3)
	request := func(key ed25519.PrivateKey) string {
		roots, _ := bundle.Get("roots")
		statement, err := jsontext.Parse([]byte(signedText(t, key, `{"format":"aavanam-root-statement/v1","roots":`+
			string(canon.Canonical(roots))+`,"time":"2026-01-01T00:00:00Z","key_id":"k1"}`)), jsontext.Strict)
		if err != nil {
			t.Fatal(err)
		}
		with := jsontext.O(append(append([]jsontext.Member(nil), bundle.Obj...), jsontext.M("statement", statement))...)
		return string(canon.Canonical(jsontext.O(jsontext.M("bundle", with))))
	}
	unsigned := string(canon.Canonical(jsontext.O(jsontext.M("bundle", bundle))))
	profiles := kinds.Profiles{kinds.SignedProfile: true}
	device := ops.New(ops.Device, memstore.New(), registry())
	device.Profiles = profiles
	step := func(name, operation, text, status, reason string) {
		t.Helper()
		e := call(t, device, operation, text)
		if got := string(e.JSON()); e.Status != status || (reason != "" && !strings.Contains(got, `"`+reason+`"`)) {
			t.Fatalf("%s: %s, want %s %s", name, got, status, reason)
		}
	}
	step("an import with no statement and no root key", "import", unsigned, "ok", "")
	step("the root key", "declare_statement_root", `{"root_key":"`+public(root)+`"}`, "ok", "")
	step("an import with no statement after the root key", "import", unsigned, "failed", "statement_required")
	step("a signed import with no key set", "import", request(signer), "failed", "unknown_key")
	keys := signedText(t, root, `{"format":"aavanam-statement-keys/v1","version":1,"keys":[{"key_id":"k1","public_key":"`+public(signer)+`"}]}`)
	step("the key set", "rotate_statement_keys", `{"key_set":`+keys+`}`, "ok", "")
	step("an import with a signature of a different key", "import", request(other), "failed", "signature_invalid")
	step("a signed import", "import", request(signer), "ok", "")

	device = ops.New(ops.Device, &logged{mem: memstore.New(), imports: &imports{}}, registry()) // its session has no Trust method
	device.Profiles = profiles
	step("an import on a storage with no trust state", "import", unsigned, "failed", "storage_error")
}

// SGN-SET-2 to SGN-SET-5: a device store on the storage in memory keeps the pairs of each import with
// requires, checks them in activate_set with the missing roots in ascending order, and removes the pairs of
// a root that gc_collect removes.
func TestRequirementsOnTheStorageInMemory(t *testing.T) {
	bundle, _ := exported(t)
	seed := func(b byte) ed25519.PrivateKey {
		return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{b}, ed25519.SeedSize))
	}
	public := func(key ed25519.PrivateKey) string {
		return base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
	}
	rootKey, signer := seed(1), seed(2)
	roots, _ := bundle.Get("roots")
	root := roots.Arr[0].Str
	low, high := "sha256:"+strings.Repeat("1", 64), "sha256:"+strings.Repeat("e", 64)
	request := func(requires string, time string) string {
		text := `{"format":"aavanam-root-statement/v1","roots":` + string(canon.Canonical(roots))
		if requires != "" {
			text += `,"requires":` + requires
		}
		statement, err := jsontext.Parse([]byte(signedText(t, signer, text+`,"time":"`+time+`","key_id":"k1"}`)), jsontext.Strict)
		if err != nil {
			t.Fatal(err)
		}
		with := jsontext.O(append(append([]jsontext.Member(nil), bundle.Obj...), jsontext.M("statement", statement))...)
		return string(canon.Canonical(jsontext.O(jsontext.M("bundle", with))))
	}
	store := memstore.New()
	device := ops.New(ops.Device, store, registry())
	device.Profiles = kinds.Profiles{kinds.SignedProfile: true}
	step := func(name, operation, text, want string) {
		t.Helper()
		if got := string(call(t, device, operation, text).JSON()); !strings.Contains(got, want) {
			t.Fatalf("%s: %s, want %s", name, got, want)
		}
	}
	step("the root key", "declare_statement_root", `{"root_key":"`+public(rootKey)+`"}`, `"status":"ok"`)
	keys := signedText(t, rootKey, `{"format":"aavanam-statement-keys/v1","version":1,"keys":[{"key_id":"k1","public_key":"`+public(signer)+`"}]}`)
	step("the key set", "rotate_statement_keys", `{"key_set":`+keys+`}`, `"status":"ok"`)
	step("an import that requires a root", "import", request(`["`+high+`"]`, "2026-01-01T00:00:00Z"), `"status":"ok"`)
	step("an import that requires a second root", "import", request(`["`+low+`"]`, "2026-01-02T00:00:00Z"), `"status":"ok"`)
	activate := `{"set_id":"s","roots":["` + root + `"]}`
	step("the missing roots in ascending order", "activate_set", activate,
		`"code":"requirement_missing","refs":["`+root+`","`+low+`","`+high+`"]}`)
	before := store.Fingerprint()
	step("the same refusal", "activate_set", activate, `"status":"incompatible"`)
	if store.Fingerprint() != before {
		t.Fatal("a refused activate_set changed the store")
	}
	step("the checks of BUN-SET-3 come first", "activate_set", `{"set_id":"s","roots":["`+root+`","`+low+`"]}`, `"status":"not_found"`)
	step("gc_collect removes the root and its pairs", "gc_collect", `{"roots":[]}`, `"status":"ok"`)
	step("an import with no requires", "import", request("", "2026-01-03T00:00:00Z"), `"status":"ok"`)
	step("the root has no pair", "activate_set", activate, `"status":"ok"`)
}

// LIF-GC-5, BUN-IMP-7: a lock call on a device store checks its inputs, and its update writes the lock to
// the local output store. A different call ends the context and collects the inputs after the checks and
// before that update. The update does not write, and the call runs again.
func TestLockAfterCollect(t *testing.T) {
	writer := ops.New(ops.Writer, memstore.New(), registry())
	bindings := `{` + profile + `,"kind":"binding-set"}`
	unit := `{` + profile + `,"kind":"knowledge-unit","binding_set":"` + ref(t, bindings) + `"}`
	snapshot := `{` + profile + `,"kind":"snapshot","collection":"c","units":["` + ref(t, unit) + `"]}`
	var texts []string
	for _, d := range []string{bindings, unit, snapshot} {
		texts = append(texts, string(canon.AppendString(nil, d)))
	}
	if e := call(t, writer, "put", `{"descriptors":[`+strings.Join(texts, ",")+`]}`); e.Status != "ok" {
		t.Fatalf("put: %s", e.JSON())
	}
	opened := call(t, writer, "open_context", `{"roots":["`+ref(t, snapshot)+`"]}`)
	exported := call(t, writer, "export", `{"context":"`+opened.Context.Str+`","roots":["`+ref(t, snapshot)+`"]}`)
	if exported.Status != "ok" {
		t.Fatalf("export: %s", exported.JSON())
	}
	var bundle jsontext.Value
	for _, f := range exported.Fields {
		if f.Key == "bundle" {
			bundle = f.Val
		}
	}
	deviceFile := memstore.New()
	outputFile := deviceFile.Output()
	other := ops.New(ops.Device, deviceFile, registry())
	other.Output = ops.New(ops.Output, outputFile, registry())
	if e := call(t, other, "import", string(canon.Canonical(jsontext.O(jsontext.M("bundle", bundle))))); e.Status != "ok" {
		t.Fatalf("import: %s", e.JSON())
	}
	contextID := call(t, other, "open_context", `{"roots":["`+ref(t, snapshot)+`"]}`).Context.Str
	ran := false
	device := ops.New(ops.Device, deviceFile, registry())
	device.Output = ops.New(ops.Output, storagetest.Racing(outputFile, func() {
		if ran {
			return
		}
		ran = true
		if e := call(t, other, "close_context", `{"context":"`+contextID+`"}`); e.Status != "ok" {
			t.Errorf("close_context: %s", e.JSON())
		}
		if e := call(t, other, "gc_collect", `{"roots":[]}`); e.Status != "ok" || len(e.Items) != 3 {
			t.Errorf("gc_collect: %s", e.JSON())
		}
	}), registry())
	e := call(t, device, "build_inputs", `{"context":"`+contextID+`","inputs":["`+ref(t, unit)+`"],"consumer":"sample/emitter/build/v1","completeness":"sample/declared/v1"}`)
	if got := storagetest.Summary(e); !ran || got != "failed:context_expired" {
		t.Errorf("a lock call after a collection of its inputs: %s", got)
	}
	if listed := outputFile.Session(context.Background()).OwnObjects(); len(listed) != 0 {
		t.Errorf("the output store has %d objects", len(listed))
	}
}
