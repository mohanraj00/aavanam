// Package signature has the signed bytes and the signature check of the signed bundle profile
// `aavanam/signed-bundle/v1` (document 26). An application that releases a bundle gets the signed bytes of
// its statement or of a key set document here, and signs them with its own key, for example with
// crypto/ed25519 (SGN-STM-3). The store checks a signature with the same functions. This package does not
// sign and does not keep a private key.
package signature

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math/big"

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
)

var (
	fieldPrime = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 255), big.NewInt(19))
	// curveD is the constant d of the curve -x^2 + y^2 = 1 + d x^2 y^2: -121665/121666.
	curveD = func() *big.Int {
		d := new(big.Int).ModInverse(big.NewInt(121666), fieldPrime)
		return d.Mod(d.Mul(d, big.NewInt(-121665)), fieldPrime)
	}()
	// smallOrder has the encoding of each of the 8 points of small order (SGN-SIG-3, condition 2). A test
	// of the reference store finds the same 8 encodings with `[8]A`.
	smallOrder = func() map[[32]byte]bool {
		out := map[[32]byte]bool{}
		for _, text := range []string{
			"0100000000000000000000000000000000000000000000000000000000000000",
			"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
			"0000000000000000000000000000000000000000000000000000000000000000",
			"0000000000000000000000000000000000000000000000000000000000000080",
			"26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc05",
			"26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc85",
			"c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac037a",
			"c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac03fa",
		} {
			data, _ := hex.DecodeString(text)
			out[[32]byte(data)] = true
		}
		return out
	}()
)

// SignedBytes returns the signed bytes of a statement or of a key set document: the `format`, one line
// feed byte, then the RFC 8785 encoding of the object without `signature` (SGN-SIG-1). It returns an error
// if the value is not an object or its `format` is not a text. It does not check the other fields.
func SignedBytes(v jsontext.Value) ([]byte, error) {
	if v.Kind != jsontext.Object {
		return nil, errors.New("a signed object is a JSON object")
	}
	format, ok := v.Get("format")
	if !ok || format.Kind != jsontext.String {
		return nil, errors.New("a signed object has the text field format")
	}
	body := make([]jsontext.Member, 0, len(v.Obj))
	for _, mem := range v.Obj {
		if mem.Key != "signature" {
			body = append(body, mem)
		}
	}
	out := append([]byte(format.Str), '\n')
	return append(out, canon.Canonical(jsontext.O(body...))...), nil
}

// ValidPublicKey tells if 32 bytes are a valid public key (SGN-SIG-3): they decode to a point by RFC 8032,
// section 5.1.3, and the point is not a point of small order. The package crypto/ed25519 also accepts an
// encoding with `y` not less than `p`, so this check comes before each use of a key.
func ValidPublicKey(key []byte) bool {
	if len(key) != 32 || smallOrder[[32]byte(key)] {
		return false
	}
	big32 := make([]byte, 32) // the bytes are little-endian, and the highest bit is the sign of x
	for i, b := range key {
		big32[31-i] = b
	}
	sign := big32[0] >> 7
	big32[0] &= 0x7f
	y := new(big.Int).SetBytes(big32)
	if y.Cmp(fieldPrime) >= 0 {
		return false
	}
	y2 := new(big.Int).Mul(y, y)
	u := new(big.Int).Sub(y2, big.NewInt(1))
	v := new(big.Int).Mul(y2, curveD)
	v.Add(v, big.NewInt(1)).Mod(v, fieldPrime)
	if v.Sign() == 0 || v.ModInverse(v, fieldPrime) == nil {
		return false
	}
	x2 := u.Mul(u, v).Mod(u, fieldPrime)
	x := new(big.Int).ModSqrt(x2, fieldPrime)
	if x == nil {
		return false // no point of the curve has this y
	}
	return !(x.Sign() == 0 && sign == 1)
}

// PublicKey returns the 32 bytes of the text of a public key, if the text is a valid public key: the
// base64 encoding of 32 bytes that ValidPublicKey accepts (SGN-SIG-3).
func PublicKey(text string) ([]byte, bool) {
	data, ok := decode(text, 32)
	if !ok || !ValidPublicKey(data) {
		return nil, false
	}
	return data, true
}

// Verify is the check of SGN-SIG-2 for the 32 bytes of a public key, the signed bytes and the bytes of a
// signature. For a valid public key (SGN-SIG-3), ed25519.Verify is the check of the other conditions: it
// refuses an `S` that is not less than `L`, and it compares the encoding of `[S]B - [k]A` with `R`.
func Verify(key, message, signature []byte) bool {
	return len(signature) == ed25519.SignatureSize && ValidPublicKey(key) && ed25519.Verify(ed25519.PublicKey(key), message, signature)
}

// Passes is the check of SGN-SIG-2 for a signed object and the text of a public key. The field
// `signature` of the object is the base64 encoding of 64 bytes. A value that SignedBytes refuses does not
// pass.
func Passes(v jsontext.Value, publicKey string) bool {
	key, isKey := decode(publicKey, 32)
	field, _ := v.Get("signature")
	if !isKey || field.Kind != jsontext.String {
		return false
	}
	signature, isSignature := decode(field.Str, 64)
	message, err := SignedBytes(v)
	return isSignature && err == nil && Verify(key, message, signature)
}

// decode returns the bytes of a text that is the base64 encoding of `size` bytes. The text is the encoding
// of its bytes, so a text with a different padding or with unused bits that are not 0 gives false.
func decode(text string, size int) ([]byte, bool) {
	data, err := base64.StdEncoding.DecodeString(text)
	if err != nil || len(data) != size || base64.StdEncoding.EncodeToString(data) != text {
		return nil, false
	}
	return data, true
}
