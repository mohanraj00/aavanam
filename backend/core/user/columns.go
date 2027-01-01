package user

import (
	"fmt"

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// The JSON texts of the links, for a storage that keeps them in columns. Each Decode function takes an empty text for a
// column with no value. A text that is not valid is a storage fault.

func encode(v jsontext.Value) string { return string(canon.Canonical(v)) }

func decode(text string) jsontext.Value {
	if text == "" {
		return jsontext.Value{}
	}
	v, err := jsontext.Parse([]byte(text), jsontext.Strict)
	if err != nil {
		ops.Raise(fmt.Errorf("a JSON column of the user store: %w", err))
	}
	return v
}

// EncodeTexts returns the text of a list of strings.
func EncodeTexts(list []string) string { return encode(jsontext.Strings(list)) }

// DecodeTexts reads a text of EncodeTexts.
func DecodeTexts(text string) []string { return ops.Strings(decode(text)) }

// EncodeSources returns the text of a list of sources, in the forms of USR-REC-6.
func EncodeSources(list []Source) string { return encode(sourceValues(list)) }

// DecodeSources reads a text of EncodeSources.
func DecodeSources(text string) []Source { return sourcesIn(decode(text)) }

// EncodeChanges returns the text of a list of changes. Each entry has the key and the expected revision: the new revision
// minus 1.
func EncodeChanges(list []Change) string {
	out := make([]jsontext.Value, len(list))
	for i, c := range list {
		out[i] = jsontext.A([]jsontext.Value{jsontext.S(c.Key), integer(c.Revision - 1)})
	}
	return encode(jsontext.A(out))
}

// DecodeChanges reads a text of EncodeChanges.
func DecodeChanges(text string) []Change {
	list := decode(text).Arr
	out := make([]Change, len(list))
	for i, v := range list {
		if len(v.Arr) != 2 {
			ops.Raise(fmt.Errorf("a list of changes of the user store has an entry with %d values", len(v.Arr)))
		}
		expected, _ := v.Arr[1].Int()
		out[i] = Change{Key: v.Arr[0].Str, Revision: expected + 1}
	}
	return out
}

// EncodeGeneration returns the text of a generation (USR-ID-2).
func EncodeGeneration(g Generation) string { return encode(generationValue(g)) }

// DecodeGeneration reads a text of EncodeGeneration.
func DecodeGeneration(text string) Generation {
	v := decode(text)
	return Generation{Number: integerOf(v, "number", 0), ID: textOf(v, "id")}
}
