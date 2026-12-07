package read

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"slices"
	"sort"

	"github.com/mohanraj00/aavanam/backend/core/check"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/text"
	"github.com/mohanraj00/aavanam/backend/internal/filter"
)

// Stale returns the snapshot root of the read context that makes a retrieval index stale, or "" (IDX-STL-1):
// a root of the collection of the snapshot of the index that is a different snapshot. A read context has
// one such root at most (CTX-CMP-1).
func Stale(c *ops.Call, rc *ops.ReadContext, index string) string {
	desc, _ := c.Descriptor(index)
	snapshot := str(desc, "snapshot")
	collection := collectionOf(c, snapshot)
	roots := append([]string(nil), rc.Roots...)
	sort.Strings(roots)
	for _, root := range roots {
		if root != snapshot && c.Kind(root) == "snapshot" && collectionOf(c, root) == collection {
			return root
		}
	}
	return ""
}

// Buckets returns the bucket set of the terms of the bytes under the method `aavanam/hashed-terms/v1`, in
// ascending order (IDX-MTH-4). A term is the folded form of a word (CRD-TXT-3). Its bucket is the first
// four bytes of its SHA-256 digest as an unsigned integer, most significant byte first, modulo `dimensions`.
func Buckets(data []byte, dimensions uint32) []uint32 {
	seen := map[uint32]struct{}{}
	terms := map[string]struct{}{}
	for _, word := range text.Words(data) {
		if _, done := terms[word.Folded]; done {
			continue
		}
		terms[word.Folded] = struct{}{}
		sum := sha256.Sum256([]byte(word.Folded))
		seen[binary.BigEndian.Uint32(sum[:4])%dimensions] = struct{}{}
	}
	out := make([]uint32, 0, len(seen))
	for bucket := range seen {
		out = append(out, bucket)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// unitBuckets returns the bucket set of each item of an index: the buckets of each text of the item
// (IDX-MTH-3, IDX-MTH-4). The texts are the payloads of each artifact with a text media type in the closure
// of the item that are members of the read context (IDX-SRC-10). If the bytes of a text are not available, the item
// has no bucket set, and its value is false (IDX-SRC-4, BUN-IMP-12). The buckets of an object are its own and the
// buckets of its references. One walk keeps them in a memo, so a part that many closures share gives its buckets one
// time. A reference is a digest of its descriptor, so the references have no cycle.
func unitBuckets(c *ops.Call, units []string, dimensions uint32, isMember func(ref string) bool) map[string]bucketSet {
	memo := map[string]bucketSet{}
	edges := map[string][]string{}
	for _, unit := range units {
		stack := []string{unit}
		for len(stack) > 0 {
			checkContext(c) // the union of the sets of shared texts does no storage read
			ref := stack[len(stack)-1]
			if _, done := memo[ref]; done {
				stack = stack[:len(stack)-1]
				continue
			}
			if _, walked := edges[ref]; !walked {
				// The kept `refs` of the object (KND-DEP-2). The closure of an item keeps the references of a
				// removed object, so the texts of an item do not change after a removal or after a later `put`
				// (REL-RMV-8).
				edges[ref] = append([]string{}, c.S.Targets(ref)...)
				for _, target := range edges[ref] {
					if _, done := memo[target]; !done {
						stack = append(stack, target)
					}
				}
				continue
			}
			stack = stack[:len(stack)-1]
			parts := make([]bucketSet, 0, len(edges[ref])+1)
			for _, target := range edges[ref] {
				parts = append(parts, memo[target])
			}
			desc, _ := c.Descriptor(ref)
			if payload, ok := check.PayloadOf(desc, "payload"); ok && check.Kind(desc) == "artifact" && text.IsTextMedia(payload.MediaType) && isMember(ref) {
				own := bucketSet{ok: true}
				if data, ok := c.Blob(payload.Digest, ref); ok {
					own.set = map[uint32]struct{}{}
					for _, bucket := range Buckets(data, dimensions) {
						own.set[bucket] = struct{}{}
					}
				} else {
					own.ok = false
				}
				parts = append(parts, own)
			}
			memo[ref] = union(parts)
		}
	}
	return memo
}

// bucketSet is the bucket set of the closure of an object. It is not ok if the bytes of a text of the closure
// are not available.
type bucketSet struct {
	set map[uint32]struct{}
	ok  bool
}

// union returns the union of the sets. A set in the memo does not change, so the union of one set that is not
// empty is that set.
func union(parts []bucketSet) bucketSet {
	out := bucketSet{ok: true}
	owned := false
	for _, part := range parts {
		if !part.ok {
			return bucketSet{}
		}
		switch {
		case len(part.set) == 0:
		case out.set == nil:
			out.set = part.set
		default:
			if !owned {
				merged := make(map[uint32]struct{}, len(out.set)+len(part.set))
				for bucket := range out.set {
					merged[bucket] = struct{}{}
				}
				out.set, owned = merged, true
			}
			for bucket := range part.set {
				out.set[bucket] = struct{}{}
			}
		}
	}
	return out
}

// scored is one candidate of a search and its order key (IDX-SRC-6).
type scored struct {
	score int64
	noID  bool
	id    string
	ref   string
}

// order compares two candidates in the order of IDX-SRC-6.
func order(a, b scored) int {
	switch {
	case a.score != b.score:
		return cmp.Compare(b.score, a.score)
	case a.noID != b.noID:
		if a.noID {
			return 1
		}
		return -1
	case a.id != b.id:
		return cmp.Compare(a.id, b.id)
	}
	return cmp.Compare(a.ref, b.ref)
}

// search is one call of `semantic_search` after the checks of IDX-SRC-9 steps 1 to 5.
type search struct {
	c               *ops.Call
	rc              *ops.ReadContext
	index, snapshot string
	units           []jsontext.Value // the items of the index, in ascending order (IDX-MTH-3, KND-SCH-5)
	dimensions      int
}

// candidates returns the candidates of a list of units in the order of IDX-SRC-6, with their logical IDs. A unit
// that is not a member of the read context, for example a removed or a replaced unit, is not a candidate
// (IDX-SRC-10).
func (s *search) candidates(list []scored) []scored {
	checkContext(s.c)
	refs := make([]string, len(list))
	for n, x := range list {
		refs[n] = x.ref
	}
	members := s.rc.HasEach(refs)
	s.c.Preload(slices.DeleteFunc(refs, func(ref string) bool { return !members[ref] }))
	out := make([]scored, 0, len(list))
	for _, x := range list {
		checkContext(s.c) // the descriptors can come from the cache
		if !members[x.ref] {
			continue
		}
		desc, ok := s.c.Descriptor(x.ref)
		if !ok {
			continue // a removed unit (REL-RMV-8)
		}
		id, has := desc.Get("logical_id")
		x.noID, x.id = !has, id.Str
		out = append(out, x)
	}
	s.sort(out)
	return out
}

// sort puts candidates in the order of IDX-SRC-6. Many items can have one score, and then the sort compares their
// logical IDs. Thus it checks the context one time for each 65536 comparisons.
func (s *search) sort(list []scored) {
	compared := 0
	slices.SortFunc(list, func(a, b scored) int {
		if compared++; compared%(1<<16) == 0 {
			checkContext(s.c)
		}
		return order(a, b)
	})
}

// entries returns the items of the candidates, in their order (IDX-SRC-10, IDX-SRC-5).
func (s *search) entries(found []scored) []envelope.Item {
	checkContext(s.c)
	item := func(x scored) envelope.Item {
		return item(m("ref", jsontext.S(x.ref)), m("kind", jsontext.S("knowledge-unit")), m("logical_id", nullableID(x)),
			m("snapshot", jsontext.S(s.snapshot)), m("index", jsontext.S(s.index)), m("score", num(x.score)))
	}
	out := make([]envelope.Item, 0, len(found))
	flt, has := s.c.Request.Get("filter")
	if !has {
		for _, x := range found {
			out = append(out, item(x))
		}
		return out
	}
	refs := make([]string, len(found))
	for n, x := range found {
		refs[n] = x.ref
	}
	for n, o := range filter.Applied(flt, refs, filter.OverlaysOf(s.c, s.rc, refs)) {
		switch {
		case o.Failed != nil:
			out = append(out, *o.Failed)
		case o.Match:
			out = append(out, item(found[n]))
		}
	}
	return out
}

// terms returns the items of a search with the method `aavanam/hashed-terms/v1`. The store keeps no derived data
// for the method, so each search makes the bucket sets again from the snapshot (IDX-DEF-5).
func (s *search) terms() []envelope.Item {
	dimensions := uint32(s.dimensions)
	wanted := Buckets([]byte(str(s.c.Request, "query")), dimensions)
	s.c.Preload(ops.Sorted(s.c.Closure(s.snapshot)))
	members := s.rc.Members()
	isMember := func(ref string) bool {
		_, found := slices.BinarySearch(members, ref)
		return found
	}
	units := make([]string, 0, len(s.units))
	for _, unit := range s.units {
		checkContext(s.c)
		if isMember(unit.Str) { // IDX-SRC-10
			units = append(units, unit.Str)
		}
	}
	var found []scored
	var absent []string
	sets := unitBuckets(s.c, units, dimensions, isMember)
	for _, unit := range units {
		checkContext(s.c)
		if !sets[unit].ok {
			absent = append(absent, unit) // IDX-SRC-4: no score from a part of the texts
			continue
		}
		score := int64(0)
		for _, bucket := range wanted {
			if _, has := sets[unit].set[bucket]; has {
				score++
			}
		}
		if score > 0 { // IDX-MTH-5: an item with the score 0 does not match
			found = append(found, scored{score: score, ref: unit})
		}
	}
	out := s.entries(s.candidates(found))
	sort.Strings(absent)
	for _, unit := range absent {
		out = append(out, envelope.Refused([]string{"payload_missing"}, unit))
	}
	return out
}

// dot returns the score of an item: the dot product of the query vector and the vector of the item (IDX-VEC-6).
// The two have the same length. A score is in the range of an int32.
func dot(query []int32, vector []byte) int32 {
	sum := int32(0)
	vector = vector[:len(query)]
	for n, x := range query {
		sum += x * int32(int8(vector[n]))
	}
	return sum
}

// scanPart is the number of bytes of `vectors` that a search scans between two checks of its context. It is larger
// than one record of the largest dimensions (IDX-VEC-1, IDX-VEC-3).
const scanPart = 1 << 20

// scan gives the score and the position of each item to each. It returns false if the bytes do not have the form of
// IDX-VEC-3. At the end of the context, it stops the call: the cache releases the bytes and keeps them.
func (s *search) scan(data []byte, query []int32, each func(score, position int32)) bool {
	part := scanPart / (sha256.Size + s.dimensions)
	return check.Vectors(data, s.units, s.dimensions, func(n int, vector []byte) {
		if n%part == 0 {
			checkContext(s.c)
		}
		each(dot(query, vector), int32(n))
	})
}

// firstBatch is the least number of items that the search reads from the storage in its first step.
const firstBatch = 64

// vectors returns the items of a search with the method `aavanam/supplied-vectors/v1`, after the checks of the
// bytes (IDX-SRC-9 steps 6 and 7).
//
// The scores need only the bytes of `vectors`. The order in one score, the membership and the filter need the
// storage. Thus the search reads the items with the highest scores first. It stops when it has one item more than
// `offset` and `limit` need: that item shows that the bound stopped the operation (IDX-SRC-6). Each step reads each
// item of its lowest score, so a later step has only lower scores. The result is the start of the list of a full
// scan, with the same items in the window and the same envelope status.
func (s *search) vectors(payload check.Payload) []envelope.Item {
	query := make([]int32, s.dimensions)
	for n, x := range field(s.c.Request, "vector").Arr {
		query[n] = int32(x.Num)
	}
	type score struct{ value, position int32 }
	scores := make([]score, 0, len(s.units))
	form := false
	if !s.c.Vectors(payload, func(data []byte) {
		form = s.scan(data, query, func(value, position int32) { scores = append(scores, score{value, position}) })
	}) {
		panic(envelope.FailRefs([]string{s.index}, "payload_missing"))
	}
	if !form {
		panic(envelope.FailRefs([]string{s.index}, "payload_form"))
	}
	checkContext(s.c)
	slices.SortFunc(scores, func(a, b score) int { return cmp.Compare(b.value, a.value) })
	checkContext(s.c)
	needed := int64(len(scores))
	if offset, limit := window(s.c); offset >= needed {
		needed = 0 // no item is in the window
	} else if limit >= 0 && limit < needed-offset {
		needed = offset + limit + 1
	}
	var out []envelope.Item
	for size := max(int(needed), firstBatch); len(scores) > 0 && int64(len(out)) < needed; size *= 4 {
		end := min(size, len(scores))
		for end < len(scores) && scores[end].value == scores[end-1].value {
			end++
		}
		list := make([]scored, end)
		for n, x := range scores[:end] {
			list[n] = scored{score: int64(x.value), ref: s.units[x.position].Str}
		}
		out = append(out, s.entries(s.candidates(list))...)
		scores = scores[end:]
	}
	return out
}

// SemanticSearch is the operation `semantic_search` of the retrieval index profile (IDX-SRC-4 to IDX-SRC-6, IDX-SRC-8
// to IDX-SRC-11). The index is a projection of its snapshot. The store does not load or run a method: the two methods
// of IDX-MTH-6 are code of this module, and each other method gives `unsupported_profile` (IDX-MTH-2).
func SemanticSearch(c *ops.Call) envelope.Envelope {
	// IDX-SRC-8 steps 1 to 3: the request has `query` alone, or `vector` and `model` together.
	fields := []ops.Field{ops.Req("context", ops.IsStr), ops.Req("index", ops.IsRef), ops.Opt("offset", ops.IsCount(0)),
		ops.Opt("limit", ops.IsCount(1)), ops.Opt("filter", filter.IsFilter)}
	supplied := c.Request.Has("vector") || c.Request.Has("model")
	if supplied {
		fields = append(fields, ops.Req("vector", isVector), ops.Req("model", check.IsModelText))
	}
	if !supplied || c.Request.Has("query") {
		fields = append(fields, ops.Req("query", text.IsQuery))
	}
	if supplied && c.Request.Has("query") && !slices.ContainsFunc(c.Request.Keys(), func(key string) bool { // step 1 comes first
		return !slices.ContainsFunc(fields, func(f ops.Field) bool { return f.Name == key })
	}) {
		ops.Fail("field_count")
	}
	c.Strict(fields, nil, nil)
	rc := c.Context() // steps 4 and 5
	index := str(c.Request, "index")
	stop := func(code string, refs ...string) { panic(envelope.FailRefs(refs, code)) }
	if code := rc.Locate(index); code != "" { // IDX-SRC-9
		stop(code, index)
	}
	desc, _ := c.Descriptor(index)
	if check.Kind(desc) != "retrieval-index" {
		stop("unsupported_target_kind", index)
	}
	if root := Stale(c, rc, index); root != "" {
		stop("index_stale", index, root) // IDX-STL-1
	}
	method, parameters := str(desc, "method"), field(desc, "parameters")
	if method != kinds.HashedTerms && method != kinds.SuppliedVectors {
		ops.FailWith("unsupported", envelope.Reason{Code: "unsupported_profile", Refs: []string{index}, Capabilities: []string{method}})
	}
	s := &search{c: c, rc: rc, index: index, snapshot: str(desc, "snapshot")}
	s.units, s.dimensions = c.Env().VectorItems(desc)
	if supplied != (method == kinds.SuppliedVectors) || (supplied && (len(field(c.Request, "vector").Arr) != s.dimensions ||
		str(c.Request, "model") != str(field(parameters, "model"), "digest"))) {
		stop("index_query_mismatch", index)
	}
	var entries []envelope.Item
	if supplied {
		payload, _ := check.PayloadOf(desc, "vectors")
		entries = s.vectors(payload)
	} else {
		entries = s.terms()
	}
	items, bounded := Page(c, entries)
	return result(c, rc, items, bounded)
}

// isVector checks a query vector: a list of 1 to 4096 integers from -128 to 127 (IDX-SRC-8).
func isVector(v jsontext.Value) bool {
	return len(v.Arr) <= check.MaxDimensions && ops.ListOf(func(x jsontext.Value) bool {
		n, ok := x.Int()
		return ok && -128 <= n && n <= 127
	}, false)(v)
}

// nullableID returns the logical ID of a candidate, or null.
func nullableID(x scored) jsontext.Value {
	if x.noID {
		return jsontext.Value{}
	}
	return jsontext.S(x.id)
}
