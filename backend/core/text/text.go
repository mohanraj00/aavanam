package text

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"sort"
	"sync"
	"unicode/utf8"

	"github.com/mohanraj00/aavanam/backend/core/check"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/internal/budget"
	"github.com/mohanraj00/aavanam/backend/internal/filter"
)

// Word is one word of payload bytes: its start, its end and its folded form (CRD-TXT-3).
type Word struct {
	Start, End int
	Folded     string
}

// isWordByte tells if a byte is a word byte: A to Z, a to z, 0 to 9, or 0x80 to 0xFF (CRD-TXT-3 rule 1).
func isWordByte(b byte) bool {
	return b >= 0x80 || ('0' <= b && b <= '9') || ('A' <= b && b <= 'Z') || ('a' <= b && b <= 'z')
}

// Words returns each word of the bytes: a maximal sequence of word bytes. The folded form changes only A to
// Z into a to z. The rules apply to bytes and do not decode UTF-8 (CRD-TXT-3).
func Words(data []byte) []Word {
	var out []Word
	for i := 0; i < len(data); {
		if !isWordByte(data[i]) {
			i++
			continue
		}
		start := i
		for i < len(data) && isWordByte(data[i]) {
			i++
		}
		folded := make([]byte, i-start)
		for n, b := range data[start:i] {
			if 'A' <= b && b <= 'Z' {
				b += 'a' - 'A'
			}
			folded[n] = b
		}
		out = append(out, Word{start, i, string(folded)})
	}
	return out
}

// Token returns the index token of a folded word: the letter `t` and the first 16 hexadecimal digits of the
// SHA-256 value of the folded form, in lowercase (DEV-FTS-3). Equal words give equal tokens.
func Token(folded string) string {
	sum := sha256.Sum256([]byte(folded))
	return "t" + hex.EncodeToString(sum[:8])
}

// Tokens returns the token of each word, in the word order.
func Tokens(words []Word) []string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = Token(w.Folded)
	}
	return out
}

// tokenCache has the token of each folded word that TokensOf met, up to tokenCacheWords words. A token is
// a function of the word, and a collection repeats its words, so most words of a payload need no digest.
var tokenCache = struct {
	sync.RWMutex
	tokens map[string]string
}{tokens: map[string]string{}}

const (
	tokenCacheWords = 1 << 16 // the largest number of words of the cache
	tokenCacheBytes = 64      // the largest size of a word of the cache
)

// TokensOf returns the token of each word of the bytes, in the word order. The result is the result of
// Tokens(Words(data)).
func TokensOf(data []byte) []string {
	out := []string{}
	var folded []byte
	for i := 0; i < len(data); {
		if !isWordByte(data[i]) {
			i++
			continue
		}
		folded = folded[:0]
		for ; i < len(data) && isWordByte(data[i]); i++ {
			b := data[i]
			if 'A' <= b && b <= 'Z' {
				b += 'a' - 'A'
			}
			folded = append(folded, b)
		}
		if len(folded) > tokenCacheBytes {
			out = append(out, Token(string(folded)))
			continue
		}
		tokenCache.RLock()
		token, ok := tokenCache.tokens[string(folded)]
		tokenCache.RUnlock()
		if !ok {
			token = Token(string(folded))
			tokenCache.Lock()
			if len(tokenCache.tokens) < tokenCacheWords {
				tokenCache.tokens[string(folded)] = token
			}
			tokenCache.Unlock()
		}
		out = append(out, token)
	}
	return out
}

// IsQuery checks a query of CRD-TXT-8: 1 to 1024 Unicode scalar values, with 1 to 32 words.
func IsQuery(v jsontext.Value) bool {
	if v.Kind != jsontext.String || !utf8.ValidString(v.Str) { // no surrogate code point
		return false
	}
	if n := utf8.RuneCountInString(v.Str); n < 1 || n > 1024 {
		return false
	}
	n := len(Words([]byte(v.Str)))
	return 1 <= n && n <= 32
}

// IsTextMedia applies CRD-TXT-2 to a media type: the part before the first `;`, without ASCII spaces at its
// ends, with A to Z folded, is `text/` and one or more more characters.
func IsTextMedia(media string) bool {
	part := []byte(media)
	for i, b := range part {
		if b == ';' {
			part = part[:i]
			break
		}
	}
	for len(part) > 0 && part[0] == ' ' {
		part = part[1:]
	}
	for len(part) > 0 && part[len(part)-1] == ' ' {
		part = part[:len(part)-1]
	}
	if len(part) <= len("text/") {
		return false
	}
	for i, want := range []byte("text/") {
		b := part[i]
		if 'A' <= b && b <= 'Z' {
			b += 'a' - 'A'
		}
		if b != want {
			return false
		}
	}
	return true
}

// textPayload returns the payload of an artifact with a text media type (CRD-TXT-2).
func textPayload(desc jsontext.Value) (check.Payload, bool) {
	if check.Kind(desc) != "artifact" {
		return check.Payload{}, false
	}
	payload, ok := check.PayloadOf(desc, "payload")
	return payload, ok && IsTextMedia(payload.MediaType)
}

// Index gives the tokens of the bytes of a text payload to a storage that has a text index (CRD-TXT-3,
// DEV-FTS-3). A storage with no text index needs no tokens.
func Index(tx ops.Tx, desc jsontext.Value, digest string, data []byte) {
	index, ok := tx.(ops.TextIndex)
	if !ok {
		return
	}
	// A second PutTextTokens call for one digest has no effect, so the indexer does not read the index first.
	if payload, ok := textPayload(desc); ok && payload.Digest == digest {
		index.PutTextTokens(digest, TokensOf(data))
	}
}

// SearchText is the operation `search_text` of document 20.
func SearchText(c *ops.Call) envelope.Envelope {
	c.Strict([]ops.Field{ops.Req("context", ops.IsStr), ops.Req("query", IsQuery), ops.Opt("offset", ops.IsCount(0)),
		ops.Opt("limit", ops.IsCount(1)), ops.Opt("filter", filter.IsFilter)}, nil, nil) // CRD-TXT-8 steps 1 to 3
	rc := c.Context() // steps 4 and 5
	queryValue, _ := c.Request.Get("query")
	query := Words([]byte(queryValue.Str))
	// CRD-TXT-6 rule 2: the snapshot roots of the context, and the closure of each one. The call reads a
	// closure only for an item. The closure of the only root of a context is the content of the context,
	// so each candidate is in it.
	var roots []string
	for _, root := range rc.Roots {
		if c.Kind(root) == "snapshot" && !contains(roots, root) {
			roots = append(roots, root)
		}
	}
	sort.Strings(roots)
	members := rc.Members() // CRD-TXT-2, CRD-ORD-1: ascending ref
	// The store does not keep closures that are larger than its bound, so the call keeps them for its items.
	var closures map[string]map[string]struct{}
	inSnapshots := func(ref string) []string {
		// A member of a layered context that only the layer reaches is in no snapshot (LYR-PRE-4).
		if len(rc.Roots) == 1 && rc.Layer == "" {
			return roots
		}
		if closures == nil {
			closures = rc.Memo("snapshot-closures", func() (any, int) {
				out, cost := map[string]map[string]struct{}{}, 0
				for _, root := range roots {
					out[root] = c.Closure(root)
					cost += len(out[root])
				}
				return out, cost
			}).(map[string]map[string]struct{})
		}
		var in []string
		for _, root := range roots {
			if _, ok := closures[root][ref]; ok {
				in = append(in, root)
			}
		}
		return in
	}
	// The candidates come from the members of the context, not from the index (CRD-TXT-5, DEV-FTS-5).
	found := rc.Memo("text", func() (any, int) {
		out := textMembers{}
		seen := map[string]bool{}
		c.Preload(members)
		for _, ref := range members {
			desc, ok := c.Descriptor(ref)
			if !ok {
				continue
			}
			payload, ok := textPayload(desc)
			if !ok {
				continue
			}
			out.add(candidate{ref: ref, digest: payload.Digest, size: payload.Size}, seen)
		}
		return out, 2 * len(out.candidates)
	}).(textMembers)
	candidates, refs, digests := found.candidates, found.refs, found.digests
	// The index only selects the digests to scan (CRD-TXT-3, DEV-FTS-5). A digest that the index does not
	// have is scanned, as with no index (DEV-OUT-3).
	index, indexed := c.S.(ops.TextIndex)
	possible, unindexed := map[string]bool{}, map[string]bool{}
	if indexed && len(digests) > 0 {
		can, not := index.TextCandidates(Tokens(query), digests)
		for _, digest := range can {
			possible[digest] = true
		}
		for _, digest := range not {
			unindexed[digest] = true
		}
	}
	deferred := c.Deferred(refs)
	// Read bytes when the index gives the digest, when the index does not have the digest, or when the
	// member has a deferred record. The other members have bytes available (BUN-IMP-12) with no match.
	var read []candidate
	for _, x := range candidates {
		if !indexed || unindexed[x.digest] || possible[x.digest] || deferred[x.ref] {
			read = append(read, x)
		}
	}
	filled := map[string]bool{}
	fillIndex := indexed && !c.Store.ReadOnly() // BUN-RO-2: scan unindexed bytes without updating the index
	var matches []textMatch
	for len(read) > 0 {
		// One read gives the bytes of a group of members, up to readBytes of declared payload size.
		n, size := 0, int64(0)
		var group []string
		for n < len(read) {
			x := read[n]
			if len(group) > 0 && size+x.size > readBytes {
				break
			}
			size += x.size
			group = append(group, x.digest)
			n++
		}
		blobs := c.Blobs(group)
		fill := map[string][]string{}
		for _, x := range read[:n] {
			data, ok := blobs[x.digest]
			if ok {
				data, ok = c.Checked(data, x.ref, deferred[x.ref]) // BUN-IMP-12 before the index
			}
			if !ok {
				matches = append(matches, textMatch{ref: x.ref, failed: filter.Failure{Code: "payload_missing", Count: 1}}) // CRD-TXT-5
				continue
			}
			if indexed && !unindexed[x.digest] && !possible[x.digest] {
				continue // a member with a deferred record whose checks pass, and that the index skips
			}
			words := Words(data)
			if fillIndex && unindexed[x.digest] && !filled[x.digest] {
				fill[x.digest], filled[x.digest] = Tokens(words), true
			}
			var in []string
			for m, match := range Matches(words, query) {
				if m == 0 {
					in = inSnapshots(x.ref)
				}
				matches = append(matches, textMatch{ref: x.ref, snapshots: in, start: match[0], end: match[1]})
			}
		}
		if len(fill) > 0 {
			// A store that got its text payloads before it had the index has no tokens for them. The scan
			// of such a digest gives its tokens to the index, so the next search does not read its bytes.
			fillTextTokens(c.S, fill)
		}
		read = read[n:]
	}
	if flt, ok := c.Request.Get("filter"); ok {
		matches = filterTextMatches(c, flt, matches, members)
	}
	offset, limit := int64(0), int64(-1)
	if v, ok := c.Request.Get("offset"); ok {
		offset, _ = v.Int()
	}
	if v, ok := c.Request.Get("limit"); ok {
		limit, _ = v.Int()
	}
	page := matches[min(offset, int64(len(matches))):]
	bounded := limit >= 0 && int64(len(page)) > limit // CRD-ORD-2
	if bounded {
		page = page[:limit]
		if !slices.ContainsFunc(page, func(x textMatch) bool { return x.failed.Code == "" }) {
			return c.Bounded(nil).WithContext(rc.ID) // STS-ENV-3 rule 3
		}
	}
	b := budget.Of(c.Ctx)
	filter.CheckPage(b, len(page), bounded, func(n int) (filter.Failure, string) {
		return page[n].failed, page[n].ref
	})
	var items []envelope.Item
	if b == nil {
		items = make([]envelope.Item, 0, len(page))
	}
	for _, x := range page {
		if x.failed.Code != "" {
			items = append(items, x.failed.Item(x.ref))
			continue
		}
		selector := jsontext.O(jsontext.M("selector_profile", jsontext.S(check.Bytes)),
			jsontext.M("start", jsontext.N(float64(x.start))), jsontext.M("end", jsontext.N(float64(x.end))))
		out := envelope.OK(jsontext.M("ref", jsontext.S(x.ref)), jsontext.M("snapshots", jsontext.Strings(x.snapshots)),
			jsontext.M("selector", selector))
		if b != nil {
			b.Item(out)
		}
		items = append(items, out)
	}
	if bounded {
		return c.Bounded(items).WithContext(rc.ID)
	}
	return c.Result(items).WithContext(rc.ID)
}

// textMatch records a match or a failure before the call makes the items of the requested page.
type textMatch struct {
	ref        string
	snapshots  []string
	start, end int
	failed     filter.Failure
}

// filterTextMatches checks the units that have a text match in their closure (CRD-TXT-9, KND-DEP-3,
// BND-UNT-1). The candidates are in artifact reference order.
func filterTextMatches(c *ops.Call, flt jsontext.Value, matches []textMatch, members []string) []textMatch {
	hits := map[string]filter.Outcome{}
	for _, x := range matches {
		if x.failed.Code == "" {
			hits[x.ref] = filter.Outcome{}
		}
	}
	if len(hits) == 0 {
		return matches
	}
	// The filter checks each unit of the context. The walks of the outcomes go forward from the units, through
	// the references only, and share one set of seen objects. Thus each walk visits an object one time, also if
	// many units share one closure, and no walk goes to an object outside the closure of the context.
	var units []string
	unitIDs := map[string]string{}
	for _, ref := range members {
		desc, ok := c.Descriptor(ref)
		if !ok || check.Kind(desc) != "knowledge-unit" {
			continue
		}
		id, _ := desc.Get("logical_id")
		unitIDs[ref] = id.Str
		units = append(units, ref)
	}
	if len(units) > 0 {
		// Members are in reference order. Keep that order within one ID and among units without an ID.
		sort.SliceStable(units, func(i, j int) bool {
			a, b := unitIDs[units[i]], unitIDs[units[j]]
			return a != "" && (b == "" || a < b)
		})
		seen := map[string]struct{}{}
		targets := references(c, units)
		give := func(starts []string, outcome filter.Outcome) {
			for ref := range walk(targets, starts, seen) {
				if _, ok := hits[ref]; ok {
					hits[ref] = outcome
				}
			}
		}
		checked := filter.Filtered(c, flt, units, members)
		var matched, rejected []string
		var match, reject filter.Outcome
		for _, outcome := range checked {
			switch {
			case outcome.Match:
				matched, match = append(matched, outcome.Ref), outcome
			case outcome.Failed.Code == "":
				rejected, reject = append(rejected, outcome.Ref), outcome
			}
		}
		// A match of one unit keeps the item. Else the first failed check gives the item, in the order of the
		// units. Else the item is not kept.
		give(matched, match)
		for _, outcome := range checked {
			if !outcome.Match && outcome.Failed.Code != "" {
				give([]string{outcome.Ref}, outcome)
			}
		}
		give(rejected, reject)
	}
	kept := matches[:0]
	lastRejected := ""
	for _, x := range matches { // CRD-ORD-1: put a failed check in the place of the artifact
		if x.failed.Code != "" {
			kept = append(kept, x) // CRD-TXT-5
			continue
		}
		outcome := hits[x.ref]
		if outcome.Match {
			kept = append(kept, x)
		} else if x.ref != lastRejected {
			lastRejected = x.ref
			switch {
			case outcome.Failed.Code != "":
				kept = append(kept, textMatch{ref: outcome.Ref, failed: outcome.Failed})
			case outcome.Ref == "":
				kept = append(kept, textMatch{ref: x.ref, failed: filter.Failure{Code: "no_metadata", Count: 1}})
			}
		}
	}
	return kept
}

// textFillDigests is the largest number of digests in one token fill transaction.
const textFillDigests = 512

func fillTextTokens(session ops.Session, fill map[string][]string) {
	limit := textFillDigests
	// A test session can use a smaller limit.
	if test, ok := session.(interface{ TextFillDigestLimit() int }); ok {
		limit = min(limit, max(1, test.TextFillDigestLimit()))
	}
	digests := make([]string, 0, len(fill))
	for digest := range fill {
		digests = append(digests, digest)
	}
	sort.Strings(digests)
	// Commit each chunk so a later search can continue a fill that stops (CRD-TXT-3).
	for chunk := range slices.Chunk(digests, limit) {
		session.Update(func(tx ops.Tx) {
			if w, ok := tx.(ops.TextIndex); ok {
				// Take the same digest locks as a write before the first token write.
				tx.LockDigests(chunk)
				for _, digest := range chunk {
					w.PutTextTokens(digest, fill[digest])
				}
			}
		})
	}
}

// candidate is one member of a read context that is an artifact with a text media type (CRD-TXT-2).
type candidate struct {
	ref, digest string
	size        int64 // the declared size of the payload
}

// readBytes is the largest sum of declared payload sizes of one read of a group of members.
const readBytes = 8 << 20

// textMembers has candidates in ascending reference order, their references and their unique digests.
type textMembers struct {
	candidates    []candidate
	refs, digests []string
}

func (m *textMembers) add(x candidate, seen map[string]bool) {
	m.candidates = append(m.candidates, x)
	m.refs = append(m.refs, x.ref)
	if !seen[x.digest] {
		seen[x.digest] = true
		m.digests = append(m.digests, x.digest)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// Matches returns the start and the end of each match of the query words in the words: each word start
// where the folded words agree with the query, so matches can overlap (CRD-TXT-4).
func Matches(words, query []Word) [][2]int {
	var out [][2]int
	n := len(query)
	for i := 0; i+n <= len(words); i++ {
		match := true
		for k := 0; k < n && match; k++ {
			match = words[i+k].Folded == query[k].Folded
		}
		if match {
			out = append(out, [2]int{words[i].Start, words[i+n-1].End})
		}
	}
	return out
}

// walk adds to seen the starts and each object that their references reach, and returns the objects that it
// adds. It does not go past an object of seen, so walks that share seen visit each object one time. The walk
// follows the kept `refs` of a removed object (KND-DEP-2, REL-RMV-8).
func walk(targets func(string) []string, starts []string, seen map[string]struct{}) map[string]struct{} {
	out := map[string]struct{}{}
	var todo []string
	take := func(ref string) {
		if _, done := seen[ref]; !done {
			seen[ref], out[ref] = struct{}{}, struct{}{}
			todo = append(todo, ref)
		}
	}
	for _, ref := range starts {
		take(ref)
	}
	for len(todo) > 0 {
		ref := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		for _, target := range targets(ref) {
			take(target)
		}
	}
	return out
}

// referencePart is the largest number of objects whose references one read gives.
const referencePart = 1000

// references returns a function that gives the `refs` of each object that the starts reach. A storage with
// TargetReader gives them for one level of the references at a time, in parts of a fixed size, so the number of
// reads does not grow with the number of the objects of a part. Another storage gives them for one object at a
// time.
func references(c *ops.Call, starts []string) func(string) []string {
	batch, ok := c.S.(ops.TargetReader)
	if !ok {
		return c.S.Targets
	}
	found := map[string][]string{}
	seen := make(map[string]struct{}, len(starts))
	var level []string
	take := func(refs []string) {
		for _, ref := range refs {
			if _, done := seen[ref]; !done {
				seen[ref] = struct{}{}
				level = append(level, ref)
			}
		}
	}
	take(starts)
	for len(level) > 0 {
		todo := level
		level = nil
		for part := range slices.Chunk(todo, referencePart) {
			for ref, targets := range batch.TargetsOf(part) {
				found[ref] = targets
				take(targets)
			}
		}
	}
	return func(ref string) []string { return found[ref] }
}
