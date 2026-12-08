package synth

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"

	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// The fixed values of the index.
const (
	Dimensions  = 384 // the elements of each vector
	IndexModel  = "sample-model-1"
	IndexLimit  = 10 // the `limit` of each search
	queryCount  = 50 // the different query vectors
	vectorsSeed = 1 << 61
	queriesSeed = 1<<61 | 1<<60
)

// Index is a retrieval index of the method `aavanam/supplied-vectors/v1` that BuildIndex made, with the result that
// each search must give.
type Index struct {
	Items        int    `json:"items"`
	Dimensions   int    `json:"dimensions"`
	VectorsBytes int    `json:"vectors_bytes"`
	Descriptors  int    `json:"descriptors"`
	Digest       string `json:"request_digest"` // the SHA-256 digest of the requests of BuildIndex, in order

	Ref     string        `json:"-"`
	Queries []VectorQuery `json:"-"`
}

// VectorQuery is one query vector, and the units of its result in their order, without and with the filter
// `region` = Region. The generator calculates them from the vectors, not from a search of the store.
type VectorQuery struct {
	Vector   []int
	Top      []string
	Filtered []string
}

// elements returns the elements of a vector: Dimensions integers from -127 to 127.
func elements(rng *rand.Rand) []int {
	out := make([]int, Dimensions)
	for i := range out {
		out[i] = rng.IntN(255) - 127
	}
	return out
}

// BuildIndex writes a snapshot of the main collection with one small unit for each of the first Shape.VectorUnits text
// artifacts, and an index with one vector for each unit. It does not publish the snapshot, so no head changes. The
// store must declare the retrieval index profile (IDX-PRF-1). Update changes artifacts, so a caller that needs the
// same index on each storage calls BuildIndex before Update.
func BuildIndex(ctx context.Context, store *ops.Store, s *Store) (*Index, error) {
	// The requests have their own digest and counts. Thus they do not change the record of the store.
	own := &Store{Shape: s.Shape, Seed: s.Seed, digest: sha256.New()}
	w := &writer{ctx: ctx, store: store, s: own}
	var sets []desc
	for _, x := range s.units[0] {
		for i, a := range x.artifacts {
			if a < s.Shape.VectorUnits {
				sets = append(sets, desc{value: map[string]any{"kind": "binding-set", "bindings": map[string]any{"text": x.refs[i]}}})
			}
		}
	}
	if len(sets) != s.Shape.VectorUnits {
		return nil, fmt.Errorf("the main collection has %d text artifacts for the index, not %d", len(sets), s.Shape.VectorUnits)
	}
	var list, overlays []desc
	for n, set := range w.put(sets) {
		list = append(list, desc{value: map[string]any{"kind": "knowledge-unit", "logical_id": fmt.Sprintf("%s-v%04d", s.Main(), n), "binding_set": set}})
	}
	units := w.put(list)
	for n, unit := range units {
		overlays = append(overlays, desc{value: map[string]any{"kind": "overlay", "subject": unit, "origin": "sample-producer",
			"values": map[string]any{"region": "r" + strconv.Itoa(n%regions)}}})
	}
	overlaySet := w.put([]desc{{value: map[string]any{"kind": "overlay-set", "members": w.put(overlays)}}})
	snapshot := w.call("create_snapshot", map[string]any{"collection": s.Main(), "units": units, "overlay_sets": overlaySet})
	if w.err != nil {
		return nil, w.err
	}
	own.Descriptors++

	vectors := make([][]int, len(units))
	records := make([][]byte, len(units))
	for n, unit := range units {
		vectors[n] = elements(rand.New(rand.NewPCG(s.Seed, vectorsSeed|uint64(n))))
		record, err := hex.DecodeString(strings.TrimPrefix(unit, "sha256:"))
		if err != nil {
			return nil, err
		}
		for _, x := range vectors[n] {
			record = append(record, byte(int8(x)))
		}
		records[n] = record
	}
	slices.SortFunc(records, bytes.Compare) // the key is the start of a record (IDX-VEC-3)
	data := slices.Concat(records...)
	index := w.put([]desc{{value: map[string]any{"kind": "retrieval-index", "snapshot": snapshot[0]["ref"], "method": kinds.SuppliedVectors,
		"parameters": map[string]any{"model": map[string]any{"name": "sample-model", "digest": IndexModel},
			"dimensions": Dimensions, "element": "int8", "similarity": "dot"}}, payload: data, media: "application/octet-stream", field: "vectors"}})
	if w.err != nil {
		return nil, w.err
	}
	out := &Index{Items: len(units), Dimensions: Dimensions, VectorsBytes: len(data), Descriptors: own.Descriptors,
		Digest: hex.EncodeToString(own.digest.Sum(nil)), Ref: index[0]}
	for q := range queryCount {
		out.Queries = append(out.Queries, expected(elements(rand.New(rand.NewPCG(s.Seed, queriesSeed|uint64(q)))), units, vectors))
	}
	return out, nil
}

// expected returns the result of a query from the rule of IDX-SRC-6: the highest score first, then the logical ID. The
// units are in ascending order of their logical IDs.
func expected(query []int, units []string, vectors [][]int) VectorQuery {
	scores, order := make([]int, len(units)), make([]int, len(units))
	for n, vector := range vectors {
		order[n] = n
		for i, x := range vector {
			scores[n] += x * query[i]
		}
	}
	slices.SortFunc(order, func(a, b int) int { return cmp.Or(cmp.Compare(scores[b], scores[a]), cmp.Compare(a, b)) })
	out := VectorQuery{Vector: query}
	for _, n := range order {
		if len(out.Top) < IndexLimit {
			out.Top = append(out.Top, units[n])
		}
		if n%regions == 0 && len(out.Filtered) < IndexLimit { // the units with the value Region
			out.Filtered = append(out.Filtered, units[n])
		}
	}
	return out
}
