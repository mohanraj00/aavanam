package read

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"slices"
	"sort"

	"github.com/mohanraj00/aavanam/backend/core/check"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/text"
	"github.com/mohanraj00/aavanam/backend/internal/budget"
	"github.com/mohanraj00/aavanam/backend/internal/filter"
)

// Stale returns the snapshot root of the read context that makes a retrieval index stale, or "" (IDX-STL-1):
// a root of the collection of the snapshot of the index that is a different snapshot. A read context has
// one such root at most (CTX-CMP-1).
func Stale(c *ops.Call, rc *ops.ReadContext, index string) string {
	desc, _ := c.Descriptor(index)
	snapshot := str(desc, "snapshot")
	roots := append([]string(nil), rc.Roots...)
	sort.Strings(roots)
	for _, root := range roots {
		if root != snapshot && c.Kind(root) == "snapshot" && collectionOf(c, root) == collectionOf(c, snapshot) {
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
// buckets of its references. The walk visits each object one time and keeps its buckets, so a part that many closures
// share gives its buckets one time. A reference is a digest of its descriptor, so the references have no cycle.
func unitBuckets(c *ops.Call, units []string, dimensions uint32, isMember func(ref string) bool) map[string]bucketSet {
	// The kept `refs` of the object (KND-DEP-2). The closure of an item keeps the references of a removed
	// object, so the texts of an item do not change after a removal or after a later `put` (REL-RMV-8).
	targets := c.TargetsUnder(units)
	edges := map[string][]string{}
	var order []string // each object after its references
	placed := map[string]bool{}
	for _, unit := range units {
		stack := []string{unit}
		for len(stack) > 0 {
			checkContext(c) // the walk of a part that the storage gave in one list does no storage read
			ref := stack[len(stack)-1]
			if _, walked := edges[ref]; !walked {
				edges[ref] = targets(ref)
				for _, target := range edges[ref] {
					if !placed[target] {
						stack = append(stack, target)
					}
				}
				continue
			}
			stack = stack[:len(stack)-1]
			if !placed[ref] {
				placed[ref] = true
				order = append(order, ref)
			}
		}
	}
	own := textBuckets(c, order, dimensions, isMember)
	sets := make(map[string]bucketSet, len(order))
	for _, ref := range order {
		checkContext(c)
		parts := make([]bucketSet, 0, len(edges[ref])+1)
		for _, target := range edges[ref] {
			parts = append(parts, sets[target])
		}
		if set, isText := own[ref]; isText {
			parts = append(parts, set)
		}
		sets[ref] = union(parts)
	}
	return sets
}

// textBuckets returns the bucket set of each text of a list of objects: the artifacts with a text media type
// that are members of the read context. One read gives the bytes of a group of texts.
func textBuckets(c *ops.Call, refs []string, dimensions uint32, isMember func(ref string) bool) map[string]bucketSet {
	type source struct {
		ref     string
		payload check.Payload
	}
	var texts []source
	var names []string
	for _, ref := range refs {
		checkContext(c)
		desc, _ := c.Descriptor(ref)
		if payload, ok := check.PayloadOf(desc, "payload"); ok && check.Kind(desc) == "artifact" && text.IsTextMedia(payload.MediaType) && isMember(ref) {
			texts, names = append(texts, source{ref, payload}), append(names, ref)
		}
	}
	out := make(map[string]bucketSet, len(texts))
	deferred := c.Deferred(names)
	for len(texts) > 0 {
		var digests []string
		size := int64(0)
		for _, x := range texts {
			if len(digests) > 0 && size+x.payload.Size > ops.ReadBytes {
				break
			}
			size += x.payload.Size
			digests = append(digests, x.payload.Digest)
		}
		blobs := c.Blobs(digests)
		for _, x := range texts[:len(digests)] {
			checkContext(c)
			data, ok := blobs[x.payload.Digest]
			if ok {
				data, ok = c.Checked(data, x.ref, deferred[x.ref])
			}
			if !ok {
				out[x.ref] = bucketSet{}
				continue
			}
			set := map[uint32]struct{}{}
			for _, bucket := range Buckets(data, dimensions) {
				set[bucket] = struct{}{}
			}
			out[x.ref] = bucketSet{set: set, ok: true}
		}
		texts = texts[len(digests):]
	}
	return out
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

// score is the score of one item of an index, and the position of the item in the list of the items.
type score struct{ value, position int32 }

// scored is one candidate that gives an item of the result, and its order key (IDX-SRC-6).
type scored struct {
	score  int64
	noID   bool
	id     string
	ref    string
	failed filter.Failure // a failed check of the filter (IDX-SRC-5)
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

// sortPart is the number of comparisons of a sort between two checks of the context.
const sortPart = 1 << 12

// sortUntil sorts a list. At the end of the context, it stops the call.
func sortUntil[T any](c *ops.Call, list []T, order func(a, b T) int) {
	compared := 0
	slices.SortFunc(list, func(a, b T) int {
		if compared++; compared%sortPart == 0 {
			checkContext(c)
		}
		return order(a, b)
	})
}

// search is one call of `semantic_search` after the checks of IDX-SRC-9 steps 1 to 5.
type search struct {
	c               *ops.Call
	rc              *ops.ReadContext
	index, snapshot string
	units           []jsontext.Value // the items of the index, in ascending order (IDX-MTH-3, KND-SCH-5)
	dimensions      int
	filter          *filter.Prepared // nil for a request with no filter
}

// The search reads the candidates from the storage in blocks of these numbers of items. The first block is small,
// because most searches need only a few items.
const (
	firstBlock = 64
	maxBlock   = 1024
)

// eligible returns the candidates of one block that give an item of the result, with their logical IDs. They stay in
// the order of the block. A unit that is not a member of the read context, for example a removed or a replaced unit,
// is not a candidate (IDX-SRC-10). A candidate that does not match the filter gives no item (IDX-SRC-5).
func (s *search) eligible(block []score) []scored {
	checkContext(s.c)
	refs := make([]string, len(block))
	for n, x := range block {
		refs[n] = s.units[x.position].Str
	}
	members := s.rc.HasEach(refs)
	s.c.Preload(slices.DeleteFunc(refs, func(ref string) bool { return !members[ref] }))
	out := make([]scored, 0, len(block))
	for _, x := range block {
		checkContext(s.c) // the descriptors can come from the cache
		ref := s.units[x.position].Str
		if !members[ref] {
			continue
		}
		desc, ok := s.c.Descriptor(ref)
		if !ok {
			continue // a removed unit (REL-RMV-8)
		}
		id, has := desc.Get("logical_id")
		out = append(out, scored{score: int64(x.value), noID: !has, id: id.Str, ref: ref})
	}
	if s.filter == nil {
		return out
	}
	refs = make([]string, len(out))
	for n, x := range out {
		refs[n] = x.ref
	}
	matched := out[:0]
	for n, o := range s.filter.Applied(s.c, refs, filter.OverlaysOf(s.c, s.rc, refs)) {
		if o.Failed.Code != "" || o.Match {
			x := out[n]
			x.failed = o.Failed
			matched = append(matched, x)
		}
	}
	return matched
}

// top returns the start of the list of IDX-SRC-6 from the position `offset`: `limit` candidates and one more, or
// fewer if the list ends. The one more shows that the bound stopped the operation. `skip` is the part of `offset`
// after the end of the list.
//
// The candidates of one score have the order of their logical IDs, so the search must read each of them. It keeps
// only the candidates that can be in the result. A candidate is final when the search read each item of its score.
// The search drops a final candidate before `offset`. Of the score that it reads, it keeps the candidates that the
// request still needs, the same number again or one block, and the block that it reads. With no `limit`, it keeps each
// candidate that gives an item.
func (s *search) top(scores []score) (found []scored, skip int64) {
	sortUntil(s.c, scores, func(a, b score) int { return cmp.Compare(b.value, a.value) })
	skip, limit := window(s.c)
	need := int64(math.MaxInt64) // the candidates that the request needs, with the part that it skips
	if limit >= 0 && limit < need-skip {
		need = skip + limit + 1
	}
	final := 0 // the number of the final candidates: the start of `found`, in the order of IDX-SRC-6
	size := int(min(max(need, firstBlock), maxBlock))
	for len(scores) > 0 && int64(final) < need {
		end := min(size, len(scores))
		found = append(found, s.eligible(scores[:end])...)
		scores = scores[end:]
		size = min(4*size, maxBlock)

		last := len(found)
		if len(scores) > 0 { // `found` has descending scores
			last = final + sort.Search(len(found)-final, func(n int) bool { return found[final+n].score <= int64(scores[0].value) })
		}
		sortUntil(s.c, found[final:last], order)
		dropped := min(skip, int64(last))
		found = slices.Delete(found, 0, int(dropped))
		final, skip, need = last-int(dropped), skip-dropped, need-dropped

		open, needed := found[final:], need-int64(final)
		if needed > 0 && int64(len(open))-needed >= max(needed, maxBlock) {
			sortUntil(s.c, open, order)
			found = slices.Delete(found, final+int(needed), len(found))
		}
	}
	return found, skip
}

// page returns the items of the window of the request, and tells if a declared bound stopped the operation
// (IDX-SRC-6). `found` and `skip` are the result of top. `absent` has the items with no score, in their order
// (IDX-SRC-4).
func (s *search) page(found []scored, skip int64, absent []string) ([]envelope.Item, bool) {
	absent = absent[min(skip, int64(len(absent))):]
	count := len(found) + len(absent)
	_, limit := window(s.c)
	bounded := limit >= 0 && limit < int64(count)
	if bounded {
		count = int(limit)
	}
	if bounded && !slices.ContainsFunc(found[:min(count, len(found))], func(x scored) bool { return x.failed.Code == "" }) {
		for range count {
			checkContext(s.c)
		}
		return nil, true // STS-ENV-3 rule 3
	}
	filter.CheckPage(budget.Of(s.c.Ctx), count, bounded, func(n int) (filter.Failure, string) {
		checkContext(s.c)
		if n >= len(found) {
			return filter.Failure{Code: "payload_missing", Count: 1}, absent[n-len(found)]
		}
		return found[n].failed, found[n].ref
	})
	items := make([]envelope.Item, 0, count)
	for n := range count {
		checkContext(s.c)
		switch {
		case n >= len(found):
			items = append(items, envelope.Refused([]string{"payload_missing"}, absent[n-len(found)]))
		case found[n].failed.Code != "":
			items = append(items, found[n].failed.Item(found[n].ref))
		default:
			x := found[n]
			items = append(items, item(m("ref", jsontext.S(x.ref)), m("kind", jsontext.S("knowledge-unit")), m("logical_id", nullableID(x)),
				m("snapshot", jsontext.S(s.snapshot)), m("index", jsontext.S(s.index)), m("score", num(x.score))))
		}
	}
	return items, bounded
}

// terms returns the items of a search with the method `aavanam/hashed-terms/v1`. The store can keep a list of the
// items of each bucket in memory. The result does not depend on it (IDX-DEF-5).
func (s *search) terms() ([]envelope.Item, bool) {
	wanted := Buckets([]byte(str(s.c.Request, "query")), uint32(s.dimensions))
	list := s.termList()
	values := make([]int32, len(s.units))
	for _, bucket := range wanted {
		checkContext(s.c)
		for _, position := range list.itemsOf(bucket) {
			values[position]++
		}
	}
	for _, item := range list.sets {
		checkContext(s.c)
		for _, bucket := range wanted {
			if _, has := item.set[bucket]; has {
				values[item.position]++
			}
		}
	}
	var scores []score
	for n, value := range values {
		if value > 0 { // IDX-MTH-5: an item with the score 0 does not match
			scores = append(scores, score{value, int32(n)})
		}
	}
	found, skip := s.top(scores)
	return s.page(found, skip, list.absent)
}

// termList has the items of an index for each bucket. The items of `buckets[n]` are `items[ends[n-1]:ends[n]]`, as
// positions in the list of the items of the index.
type termList struct {
	buckets []uint32 // in ascending order
	ends    []int
	items   []int32
	absent  []string  // the items with no score (IDX-SRC-4), in ascending order
	sets    []itemSet // the set of each item, in place of the lists, if the store cannot keep the lists
}

// itemSet is the position and the bucket set of an item. Items with the same text can share one set.
type itemSet struct {
	position int32
	set      map[uint32]struct{}
}

// listCost returns the cost of a list for ReadContext.Memo: a number of references, each with a string header of
// 16 bytes.
func listCost(items, buckets int) int {
	return (4*items + 12*buckets) / 16
}

func (l *termList) itemsOf(bucket uint32) []int32 {
	n, found := slices.BinarySearch(l.buckets, bucket)
	if !found {
		return nil
	}
	start := 0
	if n > 0 {
		start = l.ends[n-1]
	}
	return l.items[start:l.ends[n]]
}

// termList returns the list for the members of the read context. The list is a function of the content of the
// context if the store has the bytes of each text. Only then does the store keep it: an import can add absent bytes
// while the context is open (BUN-IMP-12). A removal drops it, as for each other value of Memo.
func (s *search) termList() *termList {
	name := fmt.Sprintf("terms %d %s", s.dimensions, s.snapshot)
	return s.rc.Memo(name, func() (any, int) {
		list := s.makeTermList()
		if len(list.absent) > 0 || len(list.sets) > 0 {
			return list, -1 // the store does not keep it
		}
		return list, listCost(len(list.items), len(list.buckets))
	}).(*termList)
}

func (s *search) makeTermList() *termList {
	s.c.Preload(ops.Sorted(s.c.Closure(s.snapshot)))
	members := s.rc.Members()
	isMember := func(ref string) bool {
		_, found := slices.BinarySearch(members, ref)
		return found
	}
	units := make([]string, 0, len(s.units))
	positions := make([]int32, 0, len(s.units))
	for n, unit := range s.units {
		checkContext(s.c)
		if isMember(unit.Str) { // IDX-SRC-10
			units = append(units, unit.Str)
			positions = append(positions, int32(n))
		}
	}
	list := &termList{}
	sets := unitBuckets(s.c, units, uint32(s.dimensions), isMember)
	total := 0
	for _, unit := range units {
		checkContext(s.c)
		if !sets[unit].ok {
			list.absent = append(list.absent, unit) // IDX-SRC-4: no score from a part of the texts
			continue
		}
		total += len(sets[unit].set)
	}
	if len(list.absent) > 0 || listCost(total, min(total, s.dimensions)) > ops.MemoLimit {
		// The store cannot keep the lists, so this search does not make them. Items can share one set, and then the
		// lists are much larger than the sets.
		for n, unit := range units {
			if sets[unit].ok {
				list.sets = append(list.sets, itemSet{positions[n], sets[unit].set})
			}
		}
		return list
	}
	next := make([]int, s.dimensions) // the number of the items of each bucket, then the next free place
	for _, unit := range units {
		checkContext(s.c)
		for bucket := range sets[unit].set {
			next[bucket]++
		}
	}
	end := 0
	for bucket, count := range next {
		next[bucket] = end
		if count > 0 {
			end += count
			list.buckets, list.ends = append(list.buckets, uint32(bucket)), append(list.ends, end)
		}
	}
	list.items = make([]int32, total)
	for n, unit := range units {
		checkContext(s.c)
		for bucket := range sets[unit].set {
			list.items[next[bucket]] = positions[n]
			next[bucket]++
		}
	}
	return list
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

// scan gives the vector and the position of each item to each. It returns false if the bytes do not have the form of
// IDX-VEC-3. At the end of the context, it stops the call: the cache releases the bytes and keeps them.
func (s *search) scan(data []byte, each func(position int, vector []byte)) bool {
	part := scanPart / (sha256.Size + s.dimensions)
	return check.Vectors(data, s.units, s.dimensions, func(n int, vector []byte) {
		if n%part == 0 {
			checkContext(s.c)
		}
		each(n, vector)
	})
}

// vectors returns the items of a search with the method `aavanam/supplied-vectors/v1`, after the checks of the
// bytes (IDX-SRC-9 steps 6 and 7).
//
// The scores need only the bytes of `vectors`. The order in one score, the membership and the filter need the
// storage. Thus the search reads the items with the highest scores first (top). The result is the start of the list
// of a full scan, with the same items in the window and the same envelope status.
func (s *search) vectors(payload check.Payload) ([]envelope.Item, bool) {
	query := make([]int32, s.dimensions)
	for n, x := range field(s.c.Request, "vector").Arr {
		query[n] = int32(x.Num)
	}
	var scores []score
	each := func(n int, vector []byte) {
		if n == 0 { // the store has the bytes, and their size agrees with the number of the items
			scores = make([]score, 0, len(s.units))
		}
		scores = append(scores, score{dot(query, vector), int32(n)})
	}
	if offset, _ := window(s.c); offset >= int64(len(s.units)) {
		each = func(int, []byte) {} // no item is in the window, so the search checks only the form
	}
	form := false
	if !s.c.Vectors(payload, func(data []byte) { form = s.scan(data, each) }) {
		panic(envelope.FailRefs([]string{s.index}, "payload_missing"))
	}
	if !form {
		panic(envelope.FailRefs([]string{s.index}, "payload_form"))
	}
	checkContext(s.c) // an index with no items has no other check
	found, skip := s.top(scores)
	return s.page(found, skip, nil)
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
	if supplied != (method == kinds.SuppliedVectors) || (supplied && (len(field(c.Request, "vector").Arr) != int(field(parameters, "dimensions").Num) ||
		str(c.Request, "model") != str(field(parameters, "model"), "digest"))) {
		stop("index_query_mismatch", index)
	}
	s := &search{c: c, rc: rc, index: index, snapshot: str(desc, "snapshot")}
	s.units, s.dimensions = c.Env().VectorItems(desc) // the first read of the items of the snapshot
	if flt, has := c.Request.Get("filter"); has {
		s.filter = filter.Prepare(flt)
	}
	var items []envelope.Item
	var bounded bool
	if supplied {
		payload, _ := check.PayloadOf(desc, "vectors")
		items, bounded = s.vectors(payload)
	} else {
		items, bounded = s.terms()
	}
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
