package suite

import (
	"fmt"
	"slices"
	"time"

	"github.com/mohanraj00/aavanam/backend/bench/measure"
	"github.com/mohanraj00/aavanam/backend/bench/synth"
)

// firstSearches is the largest number of calls of the measure `semantic_search_first`.
const firstSearches = measure.MinCalls

// Searches runs the measures of `semantic_search` with the method `aavanam/supplied-vectors/v1`, with one client. The
// design gives no target for them. `fresh` puts a new store with empty caches, on the same storage, in place of the
// store that `call` uses.
//
//   - `semantic_search_first` is the first search of a new store. The store reads the vectors and the descriptors from
//     the storage. The time includes `fresh`, which reads nothing.
//   - `semantic_search` and `semantic_search_filter` come after one search that has no time. Thus the vectors cache
//     serves each call.
func Searches(call Caller, fresh func(), index *synth.Index, calls int, limit time.Duration) ([]measure.Result, error) {
	opened, err := Do(call, "open_context", map[string]any{"roots": []string{index.Ref}})
	if err != nil {
		return nil, fmt.Errorf("open_context with the index: %w", err)
	}
	plain, filtered := make([][]byte, len(index.Queries)), make([][]byte, len(index.Queries))
	for n, q := range index.Queries {
		request := map[string]any{"context": opened.Context, "index": index.Ref, "vector": q.Vector, "model": synth.IndexModel, "limit": synth.IndexLimit}
		plain[n] = marshal(request)
		request["filter"] = map[string]any{"equals": map[string]any{"region": synth.Region}}
		filtered[n] = marshal(request)
	}
	search := func(bodies [][]byte) measure.Call {
		return func(i int) ([]byte, error) { return call("semantic_search", bodies[i%len(bodies)]) }
	}
	top := func(i int, body []byte) error { return searched(body, index.Queries[i%len(index.Queries)].Top) }
	var out []measure.Result
	for _, r := range []struct {
		name  string
		calls int
		call  measure.Call
		check func(i int, body []byte) error
	}{
		{"semantic_search_first", min(calls, firstSearches), func(i int) ([]byte, error) { fresh(); return search(plain)(i) }, top},
		{"semantic_search", calls, search(plain), top},
		{"semantic_search_filter", calls, search(filtered), func(i int, body []byte) error {
			return searched(body, index.Queries[i%len(index.Queries)].Filtered)
		}},
	} {
		if _, err := search(plain)(0); err != nil { // the search that has no time
			return out, err
		}
		result, err := measure.RunEach(r.name, r.calls, limit, r.call, r.check)
		if err != nil {
			return out, err
		}
		out = append(out, result)
	}
	return out, nil
}

// searched checks the units of a search with a `limit` that stopped it (IDX-SRC-6, STS-ENV-3).
func searched(body []byte, want []string) error {
	e, err := Decode(body)
	if err == nil {
		return fmt.Errorf("semantic_search did not report the bound")
	}
	if status, ok := err.(*measure.StatusError); !ok || status.Status != "partial" || status.Code != "bounds_reached" {
		return err
	}
	got := make([]string, len(e.Items))
	for n, item := range e.Items {
		got[n], _ = item["ref"].(string)
		if item["status"] != "ok" {
			return fmt.Errorf("the item %d of semantic_search is not ok: %v", n, item)
		}
	}
	if !slices.Equal(got, want) {
		return fmt.Errorf("semantic_search gave %v, not %v", got, want)
	}
	return nil
}
