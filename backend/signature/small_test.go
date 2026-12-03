package signature

import (
	"encoding/json"
	"os"
	"testing"
)

// The shared cases have each of the 8 points of small order of SGN-SIG-3, and each one is not valid.
func TestSmallOrderCases(t *testing.T) {
	data, err := os.ReadFile("../../conformance/signature-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		Keys []struct {
			PublicKey string `json:"public_key"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	found := map[[32]byte]bool{}
	for _, c := range cases.Keys {
		if key, ok := decode(c.PublicKey, 32); ok && smallOrder[[32]byte(key)] {
			found[[32]byte(key)] = true
			if ValidPublicKey(key) {
				t.Errorf("the point of small order %s is valid", c.PublicKey)
			}
		}
	}
	if len(found) != 8 || len(smallOrder) != 8 {
		t.Errorf("the cases have %d of the %d points of small order, and SGN-SIG-3 has 8", len(found), len(smallOrder))
	}
}
