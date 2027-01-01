package user

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/internal/doctable"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
)

// The operations are the operation table of document 28 (USR-PRF-3).
func TestOperations(t *testing.T) {
	rows, err := doctable.Rows("28", "The operation table of the profile:")
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, row := range rows {
		want = append(want, strings.Trim(row[0], "`"))
	}
	slices.Sort(want)
	have := slices.Sorted(maps.Keys(forms))
	handled := slices.Sorted(maps.Keys(reads))
	handled = append(handled, slices.Collect(maps.Keys(writes))...)
	slices.Sort(handled)
	if !slices.Equal(have, want) || !slices.Equal(handled, want) {
		t.Errorf("forms %v\nhandlers %v\ndocument %v", have, handled, want)
	}
}

// USR-PRF-7: the order of the checks, and the canonical base64 text.
func TestForm(t *testing.T) {
	for _, c := range []struct{ operation, request, want string }{
		{"user_ack", `{"grant":"g","request":"r"}`, ""},
		{"user_ack", `{"grant":7,"other":1}`, "unknown_field"},
		{"user_ack", `{"grant":7}`, "field_count"},
		{"user_ack", `{"grant":"g","request":""}`, "field_type"},
		{"user_ack", `{"grant":"g","request":"\ud800"}`, "field_type"},
		{"user_ack", `{"grant":"g","request":"\uffff"}`, "field_type"},
		{"user_acquire", `{"life":1.0}`, ""},
		{"user_acquire", `{"life":true}`, "field_type"},
		{"user_acquire", `{"life":9007199254740993}`, "field_type"},
		{"user_get", `{"reads":[{"key":"k"},7]}`, "field_type"},
		{"user_get", `{"reads":[{"key":7},{"other":1}]}`, "field_type"}, // the first object has the first fault
		{"user_intent", `{"request":"r","type":"t","input":"QQ==","affects":[],"sources":[]}`, ""},
		{"user_intent", `{"request":"r","type":"t","input":"QR==","affects":[],"sources":[]}`, "field_type"},
		{"user_intent", `{"request":"r","type":"t","input":"QQ","affects":[],"sources":[]}`, "field_type"},
		{"user_intent", `{"request":"r","type":"t","input":"QQ=\n=","affects":[],"sources":[]}`, "field_type"},
		{"user_intent", `{"request":"r","type":"t","input":"","affects":["a","a"],"sources":[]}`, "field_type"},
		{"user_intent", `{"request":"r","type":"t","input":"","affects":[],"sources":[{"key":"k","revision":1},{"revision":1.0,"key":"k"}]}`, "field_type"},
		{"user_intent", `{"request":"r","type":"t","input":"","affects":[],"sources":[{"request":"q","key":"k"}]}`, "unknown_field"},
		{"user_intent", `{"request":"r","type":"t","input":"","affects":[],"sources":[{"key":"k"}]}`, "field_count"},
	} {
		v, err := jsontext.Parse([]byte(c.request), jsontext.Lenient)
		if err != nil {
			t.Fatalf("%s: %v", c.request, err)
		}
		if got := check(v, forms[c.operation]); got != c.want {
			t.Errorf("%s %s: got %q, want %q", c.operation, c.request, got, c.want)
		}
	}
}
