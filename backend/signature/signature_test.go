package signature_test

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/signature"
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
	data, err := os.ReadFile("../../conformance/signature-cases.json")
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

// The public functions and the check of the reference store give the same result for each shared case:
// the public keys (SGN-SIG-3), the signatures of bytes with the tests of RFC 8032, section 7.1 (SGN-SIG-2),
// and the signed objects (SGN-SIG-1).
func TestSignatureCases(t *testing.T) {
	cases := readCases(t)
	for _, c := range cases.Keys {
		if _, found := signature.PublicKey(c.PublicKey); found != c.Valid {
			t.Errorf("key %q: valid is %v, the case has %v", c.Name, found, c.Valid)
		}
	}
	for _, c := range cases.Raw {
		found := signature.Verify(unhex(t, c.PublicKey), unhex(t, c.Message), unhex(t, c.Signature))
		if found != c.Passes {
			t.Errorf("bytes %q: passes is %v, the case has %v", c.Name, found, c.Passes)
		}
	}
	for _, c := range cases.Documents {
		if found := signature.Passes(parsed(t, c.Document), c.PublicKey); found != c.Passes {
			t.Errorf("object %q: passes is %v, the case has %v", c.Name, found, c.Passes)
		}
	}
}

// The signed bytes are the `format`, one line feed byte, then the RFC 8785 encoding of the object without
// `signature` (SGN-SIG-1).
func TestSignedBytes(t *testing.T) {
	value := parsed(t, []byte(`{"time":"t","signature":"s","roots":["r"],"key_id":"é","format":"aavanam-root-statement/v1"}`))
	expected := "aavanam-root-statement/v1\n" + `{"format":"aavanam-root-statement/v1","key_id":"é","roots":["r"],"time":"t"}`
	found, err := signature.SignedBytes(value)
	if err != nil || string(found) != expected {
		t.Errorf("signed bytes %q, %v, expected %q", found, err, expected)
	}
	for _, text := range []string{`[]`, `"x"`, `{}`, `{"format":7}`, `{"format":null,"roots":[]}`} {
		if _, err := signature.SignedBytes(parsed(t, []byte(text))); err == nil {
			t.Errorf("%s has signed bytes", text)
		}
		if signature.Passes(parsed(t, []byte(text)), "VOwlh2lu0L6XolUjFST5pTvOgMg+LmVMkauRxM1jF0g=") {
			t.Errorf("%s passes", text)
		}
	}
	if _, err := signature.SignedBytes(jsontext.Value{}); err == nil {
		t.Error("the zero value has signed bytes")
	}
}

// A release tool signs the signed bytes of its statement with crypto/ed25519, and the check passes. A
// change of a signed field, or a different key, makes the check fail (SGN-STM-3, SGN-SIG-2).
func TestSignAndPass(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	statement := `{"format":"aavanam-root-statement/v1","key_id":"a","roots":["sha256:` +
		"2b53d21379ba77e920034c3734e7cbea835bb9cfe19db252687bfa0d505139cf" + `"],"time":"2026-05-01T08:00:00Z"`
	message, err := signature.SignedBytes(parsed(t, []byte(statement+"}")))
	if err != nil {
		t.Fatal(err)
	}
	signed := statement + `,"signature":"` + base64.StdEncoding.EncodeToString(ed25519.Sign(private, message)) + `"}`
	key := base64.StdEncoding.EncodeToString(public)
	if _, ok := signature.PublicKey(key); !ok {
		t.Fatal("a key of ed25519.GenerateKey is not valid")
	}
	if !signature.Passes(parsed(t, []byte(signed)), key) {
		t.Error("the signed statement does not pass")
	}
	if signature.Passes(parsed(t, []byte(signed)), base64.StdEncoding.EncodeToString(other)) {
		t.Error("the signed statement passes with a different key")
	}
	changed := []byte(signed)
	changed[len(`{"format":"aavanam-root-statement/v1","key_id":"`)] = 'b'
	if signature.Passes(parsed(t, changed), key) {
		t.Error("a statement with a changed key_id passes")
	}
}
