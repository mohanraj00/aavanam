package write

import (
	"strings"
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/check"
)

// The checks of a batch read stored bytes one time if the bytes fit in the limit, and they always get the bytes of the
// digest that they ask for.
func TestKeptBlobs(t *testing.T) {
	half := make([]byte, check.MaxVectorsBytes/2)
	stored := map[string][]byte{"a": half, "b": half, "c": {1}}
	var reads []string
	read := keptBlobs(func(digest string) ([]byte, bool) {
		reads = append(reads, digest)
		data, ok := stored[digest]
		return data, ok
	})
	for _, digest := range []string{"a", "a", "b", "a", "b", "c", "c", "a", "absent", "absent"} {
		data, ok := read(digest)
		if want, has := stored[digest]; ok != has || len(data) != len(want) {
			t.Fatalf("%s: %d bytes, %v", digest, len(data), ok)
		}
	}
	// `c` does not fit with the two halves, so the store drops them. Absent bytes can arrive, so each check reads them.
	if got := strings.Join(reads, " "); got != "a b c a absent absent" {
		t.Errorf("the reads: %s", got)
	}
}
