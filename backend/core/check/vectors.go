package check

import (
	"encoding/hex"
	"strings"
	"unicode/utf8"

	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
)

// The limits of the method `aavanam/supplied-vectors/v1` (IDX-VEC-1, IDX-VEC-2).
const (
	MaxDimensions   = 4096
	MaxVectorsBytes = 64 << 20
)

// vectorKey is the number of bytes of the key of a record: a SHA-256 digest (IDX-VEC-3).
const vectorKey = 32

// IsModelText checks the name or the digest of a model: a string of 1 to 256 Unicode scalar values
// (IDX-VEC-1, IDX-SRC-8).
func IsModelText(v jsontext.Value) bool {
	if v.Kind != jsontext.String || !utf8.ValidString(v.Str) { // no surrogate code point
		return false
	}
	n := utf8.RuneCountInString(v.Str)
	return 1 <= n && n <= 256
}

// IsVectorParameters checks the parameters of the method `aavanam/supplied-vectors/v1` (IDX-VEC-1).
func IsVectorParameters(v jsontext.Value) bool {
	model, _ := v.Get("model")
	name, _ := model.Get("name")
	digest, _ := model.Get("digest")
	n, _ := v.Get("dimensions")
	element, _ := v.Get("element")
	similarity, _ := v.Get("similarity")
	return only(v, "model", "dimensions", "element", "similarity") && only(model, "name", "digest") &&
		IsModelText(name) && IsModelText(digest) && isInt(n) && 1 <= n.Num && n.Num <= MaxDimensions &&
		element.Kind == jsontext.String && element.Str == "int8" && similarity.Kind == jsontext.String && similarity.Str == "dot"
}

// isVectorsPayload checks the media type and the size of the field `vectors` (IDX-VEC-2). It compares the number of
// the descriptor. A conversion of a number that is too large for an int64 can give a negative value.
func isVectorsPayload(desc jsontext.Value) bool {
	vectors, _ := desc.Get("vectors")
	media, _ := vectors.Get("media_type")
	size, _ := vectors.Get("size")
	return media.Str == "application/octet-stream" && size.Num <= MaxVectorsBytes
}

// Vectors reads the records of the field `vectors` of an index (IDX-VEC-3). `units` is the items of the index in
// ascending order: the field `units` of its snapshot, a set (KND-SCH-5). Vectors calls each with the position of
// an item and the bytes of its vector. It returns false if the bytes do not have the form of IDX-VEC-3. It can
// call each before it finds an incorrect key.
func Vectors(data []byte, units []jsontext.Value, dimensions int, each func(n int, vector []byte)) bool {
	step := vectorKey + dimensions
	if int64(len(data)) != int64(len(units))*int64(step) {
		return false
	}
	var digits [2 * vectorKey]byte
	for n, unit := range units {
		record := data[n*step : (n+1)*step]
		hex.Encode(digits[:], record[:vectorKey])
		if digest, _ := strings.CutPrefix(unit.Str, "sha256:"); digest != string(digits[:]) {
			return false
		}
		if each != nil {
			each(n, record[vectorKey:])
		}
	}
	return true
}

// Vectors applies IDX-VEC-4 to a descriptor, a part of step 6 of STS-MAL-3: the form of the bytes of `vectors`.
// With absent bytes, the search makes the check (IDX-VEC-5). Thus the check is not a part of Content, which the
// deferred checks of BUN-IMP-10 and BUN-IMP-12 use.
func (e Env) Vectors(desc jsontext.Value) *Refusal {
	if Kind(desc) != "retrieval-index" {
		return nil
	}
	method, _ := desc.Get("method")
	payload, has := PayloadOf(desc, "vectors")
	if method.Str != kinds.SuppliedVectors || !has {
		return nil
	}
	data, ok := e.Data(payload.Digest)
	if !ok {
		return nil
	}
	if units, dimensions := e.VectorItems(desc); !Vectors(data, units, dimensions, nil) {
		return refuse("payload_form", 1)
	}
	return nil
}

// VectorItems returns the items of an index and the dimensions of its parameters (IDX-MTH-3, IDX-VEC-1).
func (e Env) VectorItems(desc jsontext.Value) (units []jsontext.Value, dimensions int) {
	ref, _ := desc.Get("snapshot")
	snapshot, _ := e.Lookup(ref.Str)
	items, _ := snapshot.Get("units")
	parameters, _ := desc.Get("parameters")
	n, _ := parameters.Get("dimensions")
	return items.Arr, int(n.Num)
}
