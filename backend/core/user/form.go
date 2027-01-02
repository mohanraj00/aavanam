package user

import (
	"encoding/base64"
	"strings"

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
)

const maxInteger = 1<<53 - 1 // USR-PRF-7

// test tells if a value has the form that its clause gives.
type test func(v jsontext.Value) bool

// field is one field of a form. A list of objects has `entries` in place of `test`.
type field struct {
	name     string
	optional bool
	test     test
	entries  *entries
}

// entries is the form of a list of objects. `form` gives the fields of one entry.
type entries struct {
	form  func(entry jsontext.Value) []field
	least int
	set   bool
}

func req(name string, t test) field { return field{name: name, test: t} }
func opt(name string, t test) field { return field{name: name, optional: true, test: t} }

func list(name string, least int, set bool, form func(jsontext.Value) []field) field {
	return field{name: name, entries: &entries{form: form, least: least, set: set}}
}

func one(fields ...field) func(jsontext.Value) []field {
	return func(jsontext.Value) []field { return fields }
}

func isText(v jsontext.Value) bool { return isAny(v) && v.Str != "" }

func isAny(v jsontext.Value) bool { return v.Kind == jsontext.String && jsontext.ValidString(v.Str) }

func isBytes(v jsontext.Value) bool {
	if v.Kind != jsontext.String {
		return false
	}
	// The decoder ignores a line break and, if it is not strict, the bits after the last byte.
	data, err := base64.StdEncoding.DecodeString(v.Str)
	return err == nil && base64.StdEncoding.EncodeToString(data) == v.Str
}

// sized tests for an exact number of bytes.
func sized(size int) test {
	return func(v jsontext.Value) bool {
		return isBytes(v) && base64.StdEncoding.DecodedLen(len(v.Str))-strings.Count(v.Str, "=") == size
	}
}

func atLeast(least int64) test {
	return func(v jsontext.Value) bool {
		n, ok := v.Int()
		return ok && n >= least && n <= maxInteger
	}
}

func oneOf(values ...string) test {
	return func(v jsontext.Value) bool {
		for _, s := range values {
			if v.Kind == jsontext.String && v.Str == s {
				return true
			}
		}
		return false
	}
}

// textSet is a set of strings with `least` entries or more.
func textSet(least int, entry test) test {
	return func(v jsontext.Value) bool {
		if v.Kind != jsontext.Array || len(v.Arr) < least {
			return false
		}
		seen := make(map[string]bool, len(v.Arr))
		for _, x := range v.Arr {
			if !entry(x) || seen[x.Str] {
				return false
			}
			seen[x.Str] = true
		}
		return true
	}
}

// sources is the field of the declared sources. An entry with the field `request` has the second form (USR-REC-6).
var sources = list("sources", 0, true, func(entry jsontext.Value) []field {
	if entry.Has("request") {
		return []field{req("request", isText)}
	}
	return []field{req("key", isText), req("revision", atLeast(1))}
})

var limit = opt("limit", atLeast(1))

// forms has the form of the request of each operation, in the order of the fields in document 28.
var forms = map[string][]field{
	"user_info":    {},
	"user_acquire": {req("life", atLeast(1)), opt("grant", isText)},
	"user_release": {req("grant", isText)},
	"user_intent": {req("request", isText), req("type", isText), req("input", isBytes), req("affects", textSet(0, isText)),
		sources, opt("number", atLeast(1)), opt("grant", isText)},
	"user_commit": {req("grant", isText), req("request", isText), req("intent", oneOf("stored", "none")), req("type", isText),
		req("decision", isBytes), sources,
		list("writes", 0, false, one(req("key", isText), req("expected", atLeast(0)), req("type", isText), req("value", isBytes), sources)),
		list("erases", 0, false, one(req("key", isText), req("expected", atLeast(0))))},
	"user_ack":       {req("grant", isText), req("request", isText)},
	"user_get":       {list("reads", 1, false, one(req("key", isText), opt("revision", atLeast(1))))},
	"user_list":      {opt("prefix", isAny), opt("after", isAny), limit},
	"user_request":   {opt("request", isText), opt("number", atLeast(1))},
	"user_requests":  {opt("states", textSet(1, oneOf(States...))), opt("after", atLeast(0)), limit},
	"user_erases":    {opt("after", atLeast(0)), limit},
	"user_export":    {req("key", sized(keySize)), opt("file_id", sized(fileIDSize))},
	"user_restore":   restoreForm,
	"user_supersede": {req("store_id", isText), generationForm},
}

// check checks the form of one object, and then the form of each object in it. It returns the first fault, or an
// empty string (USR-PRF-7).
func check(object jsontext.Value, fields []field) string {
	named := make(map[string]bool, len(fields))
	for _, f := range fields {
		named[f.name] = true
	}
	for _, m := range object.Obj {
		if !named[m.Key] {
			return "unknown_field"
		}
	}
	for _, f := range fields {
		if !f.optional && !object.Has(f.name) {
			return "field_count"
		}
	}
	for _, f := range fields {
		if value, has := object.Get(f.name); has && !f.fits(value) {
			return "field_type"
		}
	}
	for _, f := range fields {
		value, has := object.Get(f.name)
		if !has || f.entries == nil {
			continue
		}
		seen := make(map[string]bool, len(value.Arr))
		for _, entry := range value.Arr {
			if code := check(entry, f.entries.form(entry)); code != "" {
				return code
			}
			seen[string(canon.Canonical(entry))] = true
		}
		if f.entries.set && len(seen) < len(value.Arr) {
			return "field_type"
		}
	}
	return ""
}

func (f field) fits(v jsontext.Value) bool {
	if f.entries == nil {
		return f.test(v)
	}
	if v.Kind != jsontext.Array || len(v.Arr) < f.entries.least {
		return false
	}
	for _, entry := range v.Arr {
		if entry.Kind != jsontext.Object {
			return false
		}
	}
	return true
}
