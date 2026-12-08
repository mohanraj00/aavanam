package check

import (
	"strings"
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
)

// IDX-VEC-2: the size of `vectors` is 64 MiB or less. A number that is too large for an int64 is also refused. The
// conversion of such a number gives a different value on each architecture: on amd64, it is negative.
func TestVectorsSize(t *testing.T) {
	digest := "sha256:" + strings.Repeat("0", 64)
	for size, want := range map[string]string{"0": "", "67108864": "", "67108865": "field_type", "1e19": "field_type", "1e20": "field_type", "1e300": "field_type"} {
		value, err := jsontext.Parse([]byte(`{"descriptor_profile":"aavanam/base/v1","kind":"retrieval-index","snapshot":"`+digest+
			`","method":"aavanam/supplied-vectors/v1","parameters":{"model":{"name":"sample","digest":"m1"},"dimensions":1,"element":"int8","similarity":"dot"},`+
			`"vectors":{"digest":"`+digest+`","media_type":"application/octet-stream","size":`+size+`}}`), jsontext.Strict)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if _, refusal := NormalIn(value, kinds.Profiles{kinds.IndexProfile: true}); refusal != nil {
			got = strings.Join(refusal.Codes, ",")
		}
		if got != want {
			t.Errorf("the size %s: %q, not %q", size, got, want)
		}
	}
}
