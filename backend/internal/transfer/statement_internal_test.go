package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// signatureCases is the file of the shared cases of the signature check. A test of the reference store
// reads the same file, so the two checks agree (conformance/signature_cases.py).
type signatureCases struct {
	Keys []struct {
		Name      string `json:"name"`
		PublicKey string `json:"public_key"`
		Valid     bool   `json:"valid"`
	} `json:"keys"`
	Raw []struct {
		Name      string `json:"name"`
		PublicKey string `json:"public_key"`
		Message   string `json:"message"`
		Signature string `json:"signature"`
		Passes    bool   `json:"passes"`
	} `json:"raw"`
	Documents []struct {
		Name      string          `json:"name"`
		PublicKey string          `json:"public_key"`
		Document  json.RawMessage `json:"document"`
		Passes    bool            `json:"passes"`
	} `json:"documents"`
}

func readCases(t *testing.T) signatureCases {
	t.Helper()
	data, err := os.ReadFile("../../../conformance/signature-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases signatureCases
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases.Keys) == 0 || len(cases.Raw) == 0 || len(cases.Documents) == 0 {
		t.Fatal("the case file has an empty group")
	}
	return cases
}

func unhex(t *testing.T, text string) []byte {
	t.Helper()
	data, err := hex.DecodeString(text)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func parsed(t *testing.T, text []byte) jsontext.Value {
	t.Helper()
	value, formError := jsontext.Parse(text, jsontext.Strict)
	if formError != nil {
		t.Fatalf("%s: %v", text, formError)
	}
	return value
}

// The Go check and the check of the reference store give the same result for each shared case: the public
// keys (SGN-SIG-3), the signatures of bytes with the tests of RFC 8032, section 7.1 (SGN-SIG-2), and the
// signed objects (SGN-SIG-1).
func TestSignatureCases(t *testing.T) {
	cases := readCases(t)
	small := 0
	for _, c := range cases.Keys {
		if found := isPublicKey(jsontext.S(c.PublicKey)); found != c.Valid {
			t.Errorf("key %q: valid is %v, the case has %v", c.Name, found, c.Valid)
		}
		if data, ok := coded(jsontext.S(c.PublicKey), 32); ok && smallOrder[[32]byte(data)] {
			small++
		}
	}
	if small != 8 || len(smallOrder) != 8 {
		t.Errorf("the cases have %d of the %d points of small order, and SGN-SIG-3 has 8", small, len(smallOrder))
	}
	for _, c := range cases.Raw {
		found := Verify(unhex(t, c.PublicKey), unhex(t, c.Message), unhex(t, c.Signature))
		if found != c.Passes {
			t.Errorf("bytes %q: passes is %v, the case has %v", c.Name, found, c.Passes)
		}
	}
	for _, c := range cases.Documents {
		if found := signaturePasses(parsed(t, c.Document), c.PublicKey); found != c.Passes {
			t.Errorf("object %q: passes is %v, the case has %v", c.Name, found, c.Passes)
		}
	}
	for _, v := range []jsontext.Value{{}, jsontext.O(), jsontext.A(nil)} {
		if isPublicKey(v) || isSignature(v) {
			t.Errorf("a value of kind %v is not a text", v.Kind)
		}
	}
}

// The signed bytes are the `format`, one line feed byte, then the RFC 8785 encoding of the object without
// `signature` (SGN-SIG-1).
func TestSignedBytes(t *testing.T) {
	value := parsed(t, []byte(`{"time":"t","signature":"s","roots":["r"],"key_id":"é","format":"aavanam-root-statement/v1"}`))
	expected := "aavanam-root-statement/v1\n" + `{"format":"aavanam-root-statement/v1","key_id":"é","roots":["r"],"time":"t"}`
	if found := string(SignedBytes(value)); found != expected {
		t.Errorf("signed bytes %q, expected %q", found, expected)
	}
}

// The time of a statement is a valid UTC date and time in one form (SGN-STM-1).
func TestTimeForm(t *testing.T) {
	for _, good := range []string{"2026-05-01T08:00:00Z", "0001-01-01T00:00:00Z", "9999-12-31T23:59:59Z", "2024-02-29T12:00:00Z"} {
		if !isTime(jsontext.S(good)) {
			t.Errorf("%q is a time", good)
		}
	}
	for _, bad := range []string{"2026-05-01T08:00:00", "2026-05-01T08:00:00+00:00", "2026-05-01t08:00:00Z", "2026-05-01 08:00:00Z",
		"2026-05-01T08:00:00.5Z", "2026-05-01T08:00:60Z", "2026-05-01T24:00:00Z", "2026-13-01T08:00:00Z", "2026-02-29T08:00:00Z",
		"0000-01-01T00:00:00Z", "2026-5-1T08:00:00Z", "2026-05-01T08:00:00Z\n", "٢٠٢٦-05-01T08:00:00Z", ""} {
		if isTime(jsontext.S(bad)) {
			t.Errorf("%q is not a time", bad)
		}
	}
	if isTime(jsontext.Value{}) || isTime(parsed(t, []byte("20260501"))) {
		t.Error("a value that is not a string is not a time")
	}
}

// The forms of a statement (SGN-STM-1) and of a key set document (SGN-KEY-4), with the same changes as the
// test of the reference store.
func TestStatementForms(t *testing.T) {
	cases := readCases(t)
	document := func(name string) jsontext.Value {
		for _, c := range cases.Documents {
			if c.Name == name {
				return parsed(t, c.Document)
			}
		}
		t.Fatalf("no case %q", name)
		return jsontext.Value{}
	}
	with := func(v jsontext.Value, key, text string) jsontext.Value {
		out := []jsontext.Member{}
		for _, mem := range v.Obj {
			if mem.Key != key {
				out = append(out, mem)
			}
		}
		if text != "" {
			out = append(out, jsontext.Member{Key: key, Val: parsed(t, []byte(text))})
		}
		return jsontext.O(out...)
	}
	statement, keySet := document("a statement with each optional field"), document("a key set")
	if !isStatement(statement) || !isStatement(document("a statement")) || !isKeySet(keySet) ||
		!isKeySet(document("a key set with only the necessary fields")) {
		t.Fatal("a good case does not have the form")
	}
	ref := `"sha256:` + strings.Repeat("a", 64) + `"`
	if !isStatement(with(statement, "requires", `[`+ref+`]`)) {
		t.Error("a statement can have requires (SGN-STM-5)")
	}
	for _, requires := range []string{`[]`, `[` + ref + `,` + ref + `]`, `["r"]`, ref, `null`} {
		if isStatement(with(statement, "requires", requires)) {
			t.Errorf("a statement with requires = %s has the form (SGN-STM-5)", requires)
		}
	}
	long := `"` + strings.Repeat("k", 128) + `"`
	if !isStatement(with(statement, "key_id", long)) || isStatement(with(statement, "key_id", long[:129]+`k"`)) {
		t.Error("a key ID has 1 to 128 characters (SGN-KEY-1)")
	}
	for _, change := range [][2]string{{"format", `"aavanam-root-statement/v2"`}, {"roots", `[]`}, {"roots", `"r"`}, {"base", `[]`},
		{"withheld", `[]`}, {"time", `"2026-05-01"`}, {"key_id", `""`}, {"key_id", `7`}, {"signature", `7`}, {"signature", `""`},
		{"note", `""`}, {"filter", `"f"`}, {"format", ""}, {"roots", ""}, {"time", ""}, {"key_id", ""}, {"signature", ""}} {
		if isStatement(with(statement, change[0], change[1])) {
			t.Errorf("a statement with %s = %s has the form", change[0], change[1])
		}
	}
	small := `"AQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="` // the neutral point
	key := `{"key_id":"a","public_key":"` + field(field(keySet, "keys").Arr[0], "public_key").Str + `"}`
	for _, change := range [][2]string{{"format", `"aavanam-root-statement/v1"`}, {"version", `0`}, {"version", `9007199254740992`},
		{"version", `1.5`}, {"version", `true`}, {"version", `"1"`}, {"keys", `{}`}, {"keys", `[` + key + `,` + key + `]`},
		{"keys", `[{"key_id":"a"}]`}, {"keys", `[{"key_id":"a","public_key":` + small + `}]`}, {"keys", `[{"key_id":"","public_key":` + small + `}]`},
		{"compromised", `[]`}, {"compromised", `["x","x"]`}, {"compromised", `[7]`}, {"compromised", `"x"`}, {"compromised", `["a"]`}, {"compromised", `null`},
		{"root", small}, {"root", `7`}, {"signature", `""`}, {"note", `""`}, {"version", ""}, {"keys", ""}, {"signature", ""}} {
		if isKeySet(with(keySet, change[0], change[1])) {
			t.Errorf("a key set with %s = %s has the form", change[0], change[1])
		}
	}
	if !isKeySet(with(keySet, "version", `9007199254740991`)) {
		t.Error("the highest version is 2^53 - 1 (SGN-KEY-4)")
	}
}

// SGN-SET-5: the entry of a statement has each root and each required root one time, in ascending order,
// and the statement digest of its signed bytes. The case of a root 800 times with 800 required roots gives
// 1 and 800 values, not 640000 pairs. A statement with no `requires` gives no entry.
func TestEntryOfAStatement(t *testing.T) {
	value := func(i int) string {
		return "sha256:" + strings.Repeat("0", 60) + hex.EncodeToString([]byte{byte(i >> 8), byte(i)})
	}
	list := func(from, count, repeat int) string {
		var out []string
		for r := 0; r < repeat; r++ {
			for i := from + count - 1; i >= from; i-- { // descending, so the entry must sort
				out = append(out, `"`+value(i)+`"`)
			}
		}
		return "[" + strings.Join(out, ",") + "]"
	}
	parse := func(text string) jsontext.Value {
		v, err := jsontext.Parse([]byte(text), jsontext.Strict)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, c := range []struct{ count, repeat, roots int }{{1, 800, 1}, {800, 1, 800}} {
		statement := parse(`{"format":"aavanam-root-statement/v1","roots":` + list(1, c.count, c.repeat) +
			`,"requires":` + list(2001, 800, 1) + `,"time":"2026-05-01T00:00:00Z","key_id":"k1","signature":"x"}`)
		r := entryOf(recorded{}, statement)
		sum := sha256.Sum256(SignedBytes(statement))
		if r.statement != "sha256:"+hex.EncodeToString(sum[:]) || len(r.entry) != c.roots || len(r.required) != 800 {
			t.Fatalf("%d roots %d times: the entry has %d roots and %d required roots", c.count, c.repeat, len(r.entry), len(r.required))
		}
		if !slices.IsSorted(r.entry) || !slices.IsSorted(r.required) || r.entry[0] != value(1) {
			t.Fatal("the values of the entry are not in ascending order")
		}
	}
	none := entryOf(recorded{}, parse(`{"format":"aavanam-root-statement/v1","roots":["`+value(1)+`"],"time":"2026-05-01T00:00:00Z","key_id":"k1","signature":"x"}`))
	if none.statement != "" || none.entry != nil || none.required != nil {
		t.Fatal("a statement with no requires gives an entry")
	}
}

// rotating is a session whose first read of the trust state commits two key rotations after the read: the
// first marks k9 as compromised, and the second lists k9 again (#226).
type rotating struct {
	ops.Session
	store *memstore.Store
	reads *int
}

func (r rotating) Trust() map[string]string {
	state := r.Session.(ops.TrustState).Trust()
	if *r.reads++; *r.reads == 1 {
		update := func(fn func(put ops.TrustUpdate)) {
			r.store.Session(context.Background()).Update(func(tx ops.Tx) { fn(tx.(ops.TrustUpdate)) })
		}
		update(func(put ops.TrustUpdate) { put.PutTrust(ops.TrustCompromised, `["k9"]`) })
		update(func(put ops.TrustUpdate) {
			put.PutTrust(ops.TrustKeys, `{"format":"aavanam-statement-keys/v1","keys":[{"key_id":"k9","public_key":"x"}],"version":3}`)
		})
	}
	return state
}

// SGN-IMP-1: the import checks read the trust state one time. Two rotations that commit after that read do
// not change the result: the state at the start of the call has no key k9, so the result is unknown_key. A
// check that read each part again would see the compromise mark and give compromised_key.
func TestTrustStateOfAnImportIsOneState(t *testing.T) {
	store := memstore.New()
	store.Session(context.Background()).Update(func(tx ops.Tx) {
		put := tx.(ops.TrustUpdate)
		put.PutTrust(ops.TrustRoot, "root")
		put.PutTrust(ops.TrustKeys, `{"format":"aavanam-statement-keys/v1","keys":[{"key_id":"k1","public_key":"x"}],"version":2}`)
	})
	reads := 0
	c := &ops.Call{Ctx: context.Background(), Store: &ops.Store{Role: ops.Device},
		S: rotating{store.Session(context.Background()), store, &reads}}
	bundle, err := jsontext.Parse([]byte(`{"statement":{"key_id":"k9"}}`), jsontext.Strict)
	if err != nil {
		t.Fatal(err)
	}
	var codes []string
	func() {
		defer func() {
			if failure, ok := recover().(*envelope.Failure); ok {
				for _, r := range failure.Reasons {
					codes = append(codes, r.Code)
				}
			}
		}()
		statementChecks(c, bundle)
	}()
	if !slices.Equal(codes, []string{"unknown_key"}) || reads != 1 {
		t.Fatalf("the checks gave %v with %d reads of the trust state, not unknown_key with 1 read", codes, reads)
	}
	if now := store.Session(context.Background()).(ops.TrustState).Trust(); now[ops.TrustCompromised] != `["k9"]` {
		t.Fatalf("the rotations did not commit: %v", now)
	}
}
