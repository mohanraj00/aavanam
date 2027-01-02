package text_test

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/check"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/text"
	"github.com/mohanraj00/aavanam/backend/internal/read"
	"github.com/mohanraj00/aavanam/backend/internal/write"
)

// The word rule and the case rule apply to bytes (CRD-TXT-3).
func TestWords(t *testing.T) {
	data := []byte("Ab\x00c-D9 \xc3\xa9t\xc3\x89 x")
	var got []string
	for _, w := range text.Words(data) {
		got = append(got, string(data[w.Start:w.End])+"="+w.Folded)
	}
	want := []string{"Ab=ab", "c=c", "D9=d9", "\xc3\xa9t\xc3\x89=\xc3\xa9t\xc3\x89", "x=x"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if text.Words(nil) != nil || text.Words([]byte(" ;\x00")) != nil {
		t.Fatal("bytes with no word byte give no word")
	}
}

// A token has 17 ASCII letters and digits, and equal folded forms give equal tokens (DEV-FTS-3).
func TestToken(t *testing.T) {
	a, b := text.Token("alpha"), text.Token(text.Words([]byte("ALPHA"))[0].Folded)
	if a != b || len(a) != 17 || a[0] != 't' || strings.Trim(a[1:], "0123456789abcdef") != "" {
		t.Fatalf("tokens %q and %q", a, b)
	}
	if text.Token("alpha") == text.Token("beta") {
		t.Fatal("two words with one token")
	}
}

// TokensOf gives the tokens of Tokens(Words(data)), also for a word that is too large for its cache and
// for a second call (DEV-FTS-3).
func TestTokensOf(t *testing.T) {
	long := strings.Repeat("Z", 100)
	for _, data := range []string{"", " ;", "Alpha beta ALPHA\x00b\xc3\x89 9", long + " a " + long, "alpha"} {
		for range 2 {
			if got, want := text.TokensOf([]byte(data)), text.Tokens(text.Words([]byte(data))); !reflect.DeepEqual(got, want) {
				t.Errorf("%q: %v, want %v", data, got, want)
			}
		}
	}
}

func TestIsTextMedia(t *testing.T) {
	for media, want := range map[string]bool{
		"text/plain": true, " TEXT/markdown ; charset=utf-8": true, "Text/x": true,
		"text/": false, "text": false, "application/json": false, "\ttext/plain": false, "": false,
	} {
		if got := text.IsTextMedia(media); got != want {
			t.Errorf("%q: got %v", media, got)
		}
	}
}

// A query has 1 to 1024 scalar values and 1 to 32 words, and no surrogate (CRD-TXT-8).
func TestIsQuery(t *testing.T) {
	cases := map[string]bool{
		"a": true, "￿ a": true, strings.Repeat("a ", 32): true, strings.Repeat("a ", 33): false,
		"": false, " ; ": false, strings.Repeat("a", 1025): false, "a\xed\xa0\x80": false,
	}
	for query, want := range cases {
		if got := text.IsQuery(jsontext.S(query)); got != want {
			t.Errorf("%q: got %v", query, got)
		}
	}
	if text.IsQuery(jsontext.N(1)) {
		t.Error("a number is not a query")
	}
}

// Each word start can start a match, so matches can overlap (CRD-TXT-4).
func TestMatchesOverlap(t *testing.T) {
	got := text.Matches(text.Words([]byte("a a a")), text.Words([]byte("A a")))
	if want := [][2]int{{0, 3}, {2, 5}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// index is a text index in memory. If `none` is true, it gives no candidate.
type index struct {
	mu     sync.Mutex
	tokens map[string][]string
	words  map[string][]string // the tokens for aavanam/text/v2, with no entry shared with `tokens`
	none   bool
	asked  []string   // each digest of each TextCandidates call
	writes [][]string // the digests of each update that put tokens
}

func (x *index) PutTextTokens(digest string, tokens []string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if n := len(x.writes); n > 0 {
		x.writes[n-1] = append(x.writes[n-1], digest)
	}
	if _, ok := x.tokens[digest]; !ok {
		x.tokens[digest] = tokens
	}
}

func (x *index) TextIndexed(digest string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	_, ok := x.tokens[digest]
	return ok
}

func (x *index) PutWordTokens(digest string, tokens []string, same bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if _, ok := x.words[digest]; ok {
		return
	}
	if same {
		tokens = x.tokens[digest]
	}
	x.words[digest] = tokens
}

func (x *index) WordIndexed(digest string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	_, ok := x.words[digest]
	return ok
}

func (x *index) TextCandidates(tokens, digests []string) (candidates, unindexed []string) {
	return x.candidatesIn(x.tokens, tokens, digests)
}

func (x *index) WordCandidates(tokens, digests []string) (candidates, unindexed []string) {
	return x.candidatesIn(x.words, tokens, digests)
}

func (x *index) candidatesIn(entries map[string][]string, tokens, digests []string) (candidates, unindexed []string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.asked = append(x.asked, digests...)
	for _, digest := range digests {
		list, ok := entries[digest]
		switch {
		case !ok:
			unindexed = append(unindexed, digest)
		case !x.none && strings.Contains(" "+strings.Join(list, " ")+" ", " "+strings.Join(tokens, " ")+" "):
			candidates = append(candidates, digest)
		}
	}
	return candidates, unindexed
}

// indexed is a storage in memory with a text index.
type indexed struct {
	mem *memstore.Store
	*index
	reads []string
}

// scan is the same storage with no text index: each search scans each text member.
type scan struct{ mem *memstore.Store }

func (s scan) Session(ctx context.Context) ops.Session {
	return struct{ ops.Session }{s.mem.Session(ctx)}
}

type session struct {
	ops.Session
	*index
	reads *[]string // each digest of each Blob call
}

func (s session) Blob(digest string) ([]byte, bool) {
	*s.reads = append(*s.reads, digest)
	return s.Session.Blob(digest)
}

type tx struct {
	ops.Tx
	*index
}

func (s *indexed) Session(ctx context.Context) ops.Session {
	return session{s.mem.Session(ctx), s.index, &s.reads}
}

func (s session) Update(fn func(t ops.Tx)) {
	s.index.mu.Lock()
	s.index.writes = append(s.index.writes, nil)
	s.index.mu.Unlock()
	s.Session.Update(func(t ops.Tx) { fn(tx{t, s.index}) })
}

// object returns the stored form of a descriptor for a write below the operations.
func object(t *testing.T, desc string, targets ...string) ops.Object {
	t.Helper()
	value, err := jsontext.Parse([]byte(desc), jsontext.Strict)
	if err != nil {
		t.Fatal(err)
	}
	normal, refusal := check.Normal(value)
	if refusal != nil {
		t.Fatal(refusal)
	}
	return ops.Object{Ref: canon.Revision(normal), Kind: check.Kind(normal), Text: canon.Canonical(normal), Targets: targets}
}

func artifactOf(digest string, size int, kind string) string {
	return `{` + profile + `,"kind":"artifact","artifact_type":"` + kind + `","payload":{"digest":"` + digest +
		`","media_type":"text/plain","size":` + strconv.Itoa(size) + `}}`
}

const profile = `"descriptor_profile":"aavanam/base/v1"`

func ref(t *testing.T, desc string) string {
	t.Helper()
	value, err := jsontext.Parse([]byte(desc), jsontext.Strict)
	if err != nil {
		t.Fatal(err)
	}
	normal, refusal := check.Normal(value)
	if refusal != nil {
		t.Fatal(refusal)
	}
	return canon.Revision(normal)
}

func call(t *testing.T, store *ops.Store, operation, request string) envelope.Envelope {
	t.Helper()
	return store.Call(context.Background(), jsontext.S(operation), []byte(request))
}

// The index gets the tokens of each text payload in the update. A search scans only the indexed digests
// that the index gives, and the matches come from the bytes (CRD-TXT-3, DEV-FTS-5).
func TestSearchUsesIndex(t *testing.T) {
	r := ops.NewRegistry()
	read.Register(r)
	text.Register(r)
	write.Register(r)
	storage := &indexed{mem: memstore.New(), index: &index{tokens: map[string][]string{}, words: map[string][]string{}}}
	store := ops.New(ops.Writer, storage, r)
	data := "Alpha beta Gamma"
	digest := jsontext.Digest([]byte(data))
	artifact := `{` + profile + `,"kind":"artifact","artifact_type":"note","payload":{"digest":"` + digest +
		`","media_type":"text/plain","size":16}}`
	bindings := `{` + profile + `,"kind":"binding-set"}`
	unit := `{` + profile + `,"kind":"knowledge-unit","binding_set":"` + ref(t, bindings) + `","narratives":["` + ref(t, artifact) + `"]}`
	snapshot := `{` + profile + `,"kind":"snapshot","collection":"c","units":["` + ref(t, unit) + `"]}`
	var texts []string
	for _, d := range []string{artifact, bindings, unit, snapshot} {
		texts = append(texts, string(canon.AppendString(nil, d)))
	}
	put := `{"descriptors":[` + strings.Join(texts, ",") + `],"payloads":{"` + digest + `":"` + ops.B64([]byte(data)) + `"}}`
	if e := call(t, store, "put", put); e.Status != "ok" {
		t.Fatalf("put: %s", e.JSON())
	}
	if got, want := storage.tokens[digest], text.Tokens(text.Words([]byte(data))); !reflect.DeepEqual(got, want) {
		t.Fatalf("tokens %v, want %v", got, want)
	}
	opened := call(t, store, "open_context", `{"roots":["`+ref(t, snapshot)+`"]}`)
	if opened.Status != "ok" {
		t.Fatalf("open_context: %s", opened.JSON())
	}
	search := `{"context":"` + opened.Context.Str + `","query":"BETA gamma"}`
	e := call(t, store, "search_text", search)
	want := `"selector":{"end":16,"selector_profile":"aavanam/bytes/v1","start":6}`
	if e.Status != "ok" || len(e.Items) != 1 || !strings.Contains(string(e.JSON()), want) {
		t.Fatalf("search_text: %s", e.JSON())
	}
	storage.none = true
	if e := call(t, store, "search_text", search); e.Status != "ok" || len(e.Items) != 0 {
		t.Fatalf("an indexed digest that the index does not give is not scanned: %s", e.JSON())
	}
}

// A search with the index gives the same items as a full scan, also for a member with no usable bytes
// (CRD-TXT-5, BUN-IMP-12): a member whose bytes are not in the store, and a member whose bytes are in the
// store and whose deferred check fails. The index never reads the bytes of a member that it can skip.
func TestSearchWithIndexIsAFullScan(t *testing.T) {
	r := ops.NewRegistry()
	read.Register(r)
	text.Register(r)
	mem := memstore.New()
	storage := &indexed{mem: mem, index: &index{tokens: map[string][]string{}, words: map[string][]string{}}}
	store, plain := ops.New(ops.Writer, storage, r), ops.New(ops.Writer, scan{mem}, r)

	hit, miss, absent := []byte("alpha beta gamma"), []byte("delta epsilon"), []byte("alpha beta not here")
	hitDigest, missDigest, absentDigest := jsontext.Digest(hit), jsontext.Digest(miss), jsontext.Digest(absent)
	good := object(t, artifactOf(hitDigest, len(hit), "good"))
	other := object(t, artifactOf(missDigest, len(miss), "other"))
	// The bytes of this member are in the store, but its declared size is wrong: its deferred check fails.
	wrong := object(t, artifactOf(hitDigest, len(hit)+1, "wrong-size"))
	wrongNoMatch := object(t, artifactOf(missDigest, len(miss)+1, "wrong-size"))
	// This member has a deferred record, and its check passes.
	late := object(t, artifactOf(missDigest, len(miss), "late"))
	gone := object(t, artifactOf(absentDigest, len(absent), "gone"))
	artifacts := []ops.Object{good, other, wrong, wrongNoMatch, late, gone}
	bindings := object(t, `{`+profile+`,"kind":"binding-set"}`)
	narratives, targets := "", []string{bindings.Ref}
	for i, a := range artifacts {
		if i > 0 {
			narratives += ","
		}
		narratives += `"` + a.Ref + `"`
		targets = append(targets, a.Ref)
	}
	unit := object(t, `{`+profile+`,"kind":"knowledge-unit","binding_set":"`+bindings.Ref+`","narratives":[`+narratives+`]}`, targets...)
	snapshot := object(t, `{`+profile+`,"kind":"snapshot","collection":"c","units":["`+unit.Ref+`"]}`, unit.Ref)
	storage.Session(context.Background()).Update(func(tx ops.Tx) {
		for _, o := range append(artifacts, bindings, unit, snapshot) {
			tx.PutObject(o)
		}
		tx.PutBlob(hitDigest, hit)
		tx.PutBlob(missDigest, miss)
		tx.PutDeferred(hitDigest, wrong.Ref)
		tx.PutDeferred(missDigest, wrongNoMatch.Ref)
		tx.PutDeferred(missDigest, late.Ref)
		tx.(ops.TextIndex).PutTextTokens(hitDigest, text.Tokens(text.Words(hit)))
		tx.(ops.TextIndex).PutTextTokens(missDigest, text.Tokens(text.Words(miss)))
	})
	opened := call(t, store, "open_context", `{"roots":["`+snapshot.Ref+`"]}`)
	if opened.Status != "ok" {
		t.Fatalf("open_context: %s", opened.JSON())
	}
	for query, items := range map[string]int{"Alpha BETA": 4, "epsilon": 5, "no such word": 3} {
		request := `{"context":"` + opened.Context.Str + `","query":"` + query + `"}`
		storage.reads, storage.asked = nil, nil
		got, want := call(t, store, "search_text", request), call(t, plain, "search_text", request)
		if string(got.JSON()) != string(want.JSON()) || len(got.Items) != items {
			t.Errorf("%q with the index: %s\nwith a full scan: %s", query, got.JSON(), want.JSON())
		}
		for _, refused := range []string{wrong.Ref, wrongNoMatch.Ref, gone.Ref} {
			if !strings.Contains(string(got.JSON()), `"refs":["`+refused+`"]`) {
				t.Errorf("%q: the member %s has no `payload_missing` item: %s", query, refused, got.JSON())
			}
		}
		if len(storage.asked) != 3 {
			t.Errorf("%q: the index got %d digests, not the 3 digests of the members", query, len(storage.asked))
		}
		// The search reads the bytes of `good` and `other` only if they are candidates: the index has
		// their digests, and they have no deferred record. Each member with a deferred record gives two
		// reads (the bytes, and the deferred check), and `gone` gives one.
		if query == "no such word" && len(storage.reads) != 7 {
			t.Errorf("the search read the bytes of a member that the index skips: %d reads", len(storage.reads))
		}
	}
}

// A store that got its text payloads before it had the index has no tokens for them (a store of version
// 0.4.0). A search scans each such digest, gives the same items, and gives the tokens to the index.
func TestSearchFillsTheIndex(t *testing.T) {
	r := ops.NewRegistry()
	read.Register(r)
	text.Register(r)
	mem := memstore.New()
	storage := &indexed{mem: mem, index: &index{tokens: map[string][]string{}, words: map[string][]string{}}}
	store := ops.New(ops.Writer, storage, r)
	one, two := []byte("alpha beta"), []byte("gamma alpha")
	first := object(t, artifactOf(jsontext.Digest(one), len(one), "a"))
	second := object(t, artifactOf(jsontext.Digest(two), len(two), "b"))
	bindings := object(t, `{`+profile+`,"kind":"binding-set"}`)
	unit := object(t, `{`+profile+`,"kind":"knowledge-unit","binding_set":"`+bindings.Ref+`","narratives":["`+first.Ref+`","`+
		second.Ref+`"]}`, bindings.Ref, first.Ref, second.Ref)
	storage.Session(context.Background()).Update(func(tx ops.Tx) { // no call of the indexer, as in the old store
		for _, o := range []ops.Object{first, second, bindings, unit} {
			tx.PutObject(o)
		}
		tx.PutBlob(jsontext.Digest(one), one)
		tx.PutBlob(jsontext.Digest(two), two)
	})
	opened := call(t, store, "open_context", `{"roots":["`+unit.Ref+`"]}`)
	request := `{"context":"` + opened.Context.Str + `","query":"alpha"}`
	before := call(t, store, "search_text", request)
	if before.Status != "ok" || len(before.Items) != 2 {
		t.Fatalf("search_text with no tokens: %s", before.JSON())
	}
	for _, data := range [][]byte{one, two} {
		if got, want := storage.tokens[jsontext.Digest(data)], text.Tokens(text.Words(data)); !reflect.DeepEqual(got, want) {
			t.Errorf("the tokens of %q after the search: %v, want %v", data, got, want)
		}
	}
	storage.reads = nil
	after := call(t, store, "search_text", `{"context":"`+opened.Context.Str+`","query":"beta"}`)
	if after.Status != "ok" || len(after.Items) != 1 || len(storage.reads) != 1 {
		t.Errorf("the second search read %d payloads: %s", len(storage.reads), after.JSON())
	}
	if again := call(t, store, "search_text", request); string(again.JSON()) != string(before.JSON()) {
		t.Errorf("the search with the index: %s\nbefore: %s", again.JSON(), before.JSON())
	}
}

// A store that an earlier release wrote has tokens for `aavanam/text/v1` only. A search with `aavanam/text/v2` does
// not use them: it scans the bytes, and then the index has the digest for the two rules (CRD-TXT-13).
func TestSearchWithRuleTwoFillsItsIndex(t *testing.T) {
	r := ops.NewRegistry()
	read.Register(r)
	text.Register(r)
	storage := &indexed{mem: memstore.New(), index: &index{tokens: map[string][]string{}, words: map[string][]string{}}}
	store := ops.New(ops.Writer, storage, r)
	quoted, plain := []byte("a \u201cboat\u201d"), []byte("a ship")
	first := object(t, artifactOf(jsontext.Digest(quoted), len(quoted), "a"))
	second := object(t, artifactOf(jsontext.Digest(plain), len(plain), "b"))
	bindings := object(t, `{`+profile+`,"kind":"binding-set"}`)
	unit := object(t, `{`+profile+`,"kind":"knowledge-unit","binding_set":"`+bindings.Ref+`","narratives":["`+first.Ref+`","`+
		second.Ref+`"]}`, bindings.Ref, first.Ref, second.Ref)
	storage.Session(context.Background()).Update(func(tx ops.Tx) {
		for _, o := range []ops.Object{first, second, bindings, unit} {
			tx.PutObject(o)
		}
		for _, data := range [][]byte{quoted, plain} {
			tx.PutBlob(jsontext.Digest(data), data)
			tx.(ops.TextIndex).PutTextTokens(jsontext.Digest(data), text.TokensOf(data))
		}
	})
	opened := call(t, store, "open_context", `{"roots":["`+unit.Ref+`"]}`)
	request := `{"context":"` + opened.Context.Str + `","query":"boat","word_rule":"aavanam/text/v2"}`
	for round, want := range []int{2, 1} { // the payloads that the search reads
		storage.reads = nil
		if e := call(t, store, "search_text", request); e.Status != "ok" || len(e.Items) != 1 || len(storage.reads) != want {
			t.Errorf("round %d: %d payloads read, want %d: %s", round, len(storage.reads), want, e.JSON())
		}
	}
	for _, data := range [][]byte{quoted, plain} {
		if want := text.Tokens(text.WordsOf(ops.TextV2, data)); !reflect.DeepEqual(storage.words[jsontext.Digest(data)], want) {
			t.Errorf("the word tokens of %q: %v, want %v", data, storage.words[jsontext.Digest(data)], want)
		}
	}
	old := strings.Replace(request, `,"word_rule":"aavanam/text/v2"`, "", 1)
	if e := call(t, store, "search_text", old); e.Status != "ok" || len(e.Items) != 0 {
		t.Errorf("the same search with no word rule: %s", e.JSON())
	}
}

// TestSearchFillsTheIndexInGroups checks that a search with no tokens writes the tokens of each group of
// payloads before it reads the next group. Thus the search does not keep the tokens of all payloads.
func TestSearchFillsTheIndexInGroups(t *testing.T) {
	r := ops.NewRegistry()
	read.Register(r)
	text.Register(r)
	mem := memstore.New()
	storage := &indexed{mem: mem, index: &index{tokens: map[string][]string{}, words: map[string][]string{}}}
	store := ops.New(ops.Writer, storage, r)
	// Three payloads of 5 MiB: two of them are more than one group of 8 MiB.
	word := strings.Repeat("w", 1023)
	var payloads [][]byte
	var objects []ops.Object
	narratives := ""
	for _, name := range []string{"alpha", "beta", "gamma"} {
		data := []byte(name + " " + strings.Repeat(word+" ", 5*1024))
		payloads = append(payloads, data)
		o := object(t, artifactOf(jsontext.Digest(data), len(data), name))
		objects = append(objects, o)
		narratives += `,"` + o.Ref + `"`
	}
	bindings := object(t, `{`+profile+`,"kind":"binding-set"}`)
	refs := []string{bindings.Ref}
	for _, o := range objects {
		refs = append(refs, o.Ref)
	}
	unit := object(t, `{`+profile+`,"kind":"knowledge-unit","binding_set":"`+bindings.Ref+`","narratives":[`+narratives[1:]+`]}`, refs...)
	storage.Session(context.Background()).Update(func(tx ops.Tx) { // no call of the indexer, as in the old store
		for _, o := range append(objects, bindings, unit) {
			tx.PutObject(o)
		}
		for _, data := range payloads {
			tx.PutBlob(jsontext.Digest(data), data)
		}
	})
	opened := call(t, store, "open_context", `{"roots":["`+unit.Ref+`"]}`)
	storage.writes = nil
	found := call(t, store, "search_text", `{"context":"`+opened.Context.Str+`","query":"beta"}`)
	if found.Status != "ok" || len(found.Items) != 1 {
		t.Fatalf("search_text with no tokens: %d items, status %s", len(found.Items), found.Status)
	}
	if len(storage.writes) != 3 {
		t.Fatalf("the search wrote the tokens in %d updates, want one for each of the 3 groups", len(storage.writes))
	}
	for n, digests := range storage.writes {
		if len(digests) != 1 {
			t.Errorf("update %d put the tokens of %d payloads, want 1", n, len(digests))
		}
	}
	if len(storage.tokens) != 3 {
		t.Errorf("the index has the tokens of %d payloads, want 3", len(storage.tokens))
	}
}

// wide is a storage whose closure of each root has more references than the store keeps for a context.
type wide struct {
	mem   *memstore.Store
	pad   []string
	reads int // the number of Closure calls
	lists int // the number of Members calls
}

type wideSession struct {
	ops.Session
	storage *wide
}

func (w *wide) Session(ctx context.Context) ops.Session { return wideSession{w.mem.Session(ctx), w} }

func (s wideSession) Members(context string) []string {
	s.storage.lists++
	return s.Session.Members(context)
}

func (s wideSession) Closure(root string) []string {
	s.storage.reads++
	var members []string
	for member := range ops.ClosureIn(s.Session, []string{root}) {
		members = append(members, member)
	}
	sort.Strings(members)
	return append(members, s.storage.pad...) // each pad sorts after each reference
}

// A search reads the closure of each snapshot root one time, also if the store does not keep the closures
// for the next call (CRD-TXT-6 rule 2). A value that the store does not keep does not remove the values
// that it keeps: the next search does not read the member list again.
func TestSearchReadsLargeClosuresOneTime(t *testing.T) {
	r := ops.NewRegistry()
	read.Register(r)
	text.Register(r)
	storage := &wide{mem: memstore.New()}
	for n := 0; n <= 1<<18; n++ { // two closures of this size are more than the bound of the store
		storage.pad = append(storage.pad, fmt.Sprintf("z%06d", n))
	}
	store := ops.New(ops.Writer, storage, r)
	bindings := object(t, `{`+profile+`,"kind":"binding-set"}`)
	objects := []ops.Object{bindings}
	var payloads [][]byte
	var snapshots []string
	for _, name := range []string{"alpha", "beta"} {
		data := []byte("common " + name)
		payloads = append(payloads, data)
		artifact := object(t, artifactOf(jsontext.Digest(data), len(data), name))
		unit := object(t, `{`+profile+`,"kind":"knowledge-unit","binding_set":"`+bindings.Ref+`","narratives":["`+artifact.Ref+`"]}`,
			bindings.Ref, artifact.Ref)
		snapshot := object(t, `{`+profile+`,"kind":"snapshot","collection":"`+name+`","units":["`+unit.Ref+`"]}`, unit.Ref)
		objects = append(objects, artifact, unit, snapshot)
		snapshots = append(snapshots, snapshot.Ref)
	}
	storage.Session(context.Background()).Update(func(tx ops.Tx) {
		for _, o := range objects {
			tx.PutObject(o)
		}
		for _, data := range payloads {
			tx.PutBlob(jsontext.Digest(data), data)
		}
	})
	opened := call(t, store, "open_context", `{"roots":["`+snapshots[0]+`","`+snapshots[1]+`"]}`)
	if opened.Status != "ok" {
		t.Fatalf("open_context: %s", opened.JSON())
	}
	storage.reads = 0
	found := call(t, store, "search_text", `{"context":"`+opened.Context.Str+`","query":"common"}`)
	if found.Status != "ok" || len(found.Items) != 2 {
		t.Fatalf("search_text: %d items, status %s", len(found.Items), found.Status)
	}
	if storage.reads != 2 {
		t.Errorf("the search of 2 items read %d closures, want one for each of the 2 snapshot roots", storage.reads)
	}
	storage.lists = 0
	if again := call(t, store, "search_text", `{"context":"`+opened.Context.Str+`","query":"common"}`); len(again.Items) != 2 {
		t.Fatalf("the second search_text: %d items, status %s", len(again.Items), again.Status)
	}
	if storage.lists != 0 {
		t.Errorf("the second search read the member list %d times, want 0", storage.lists)
	}
}

// counted is a storage in memory that counts the reads of the edges and the references that they give.
type counted struct {
	mem   *memstore.Store
	edges int
	reads int
	batch bool // the sessions are of batchSession
}

type countedSession struct {
	ops.Session
	storage *counted
}

func (c *counted) Session(ctx context.Context) ops.Session {
	session := countedSession{c.mem.Session(ctx), c}
	if c.batch {
		return batchSession{session}
	}
	return session
}

// batchSession has ops.TargetReader and ops.ClosureIndex, as the storage on PostgreSQL has. One list is one read.
type batchSession struct{ countedSession }

func (s batchSession) Closure(root string) []string {
	s.storage.reads++
	return slices.Sorted(maps.Keys(ops.ClosureIn(s.Session, []string{root})))
}

func (s batchSession) TargetsOf(refs []string) map[string][]string {
	out := map[string][]string{}
	for _, ref := range refs {
		if targets := s.Session.Targets(ref); len(targets) > 0 {
			out[ref] = targets
		}
		s.storage.edges += 1 + len(out[ref])
	}
	s.storage.reads++
	return out
}

func (s countedSession) Targets(ref string) []string {
	out := s.Session.Targets(ref)
	s.storage.edges += 1 + len(out)
	s.storage.reads++
	return out
}

func (s countedSession) Sources(ref string) []string {
	out := s.Session.Sources(ref)
	s.storage.edges += 1 + len(out)
	s.storage.reads++
	return out
}

// sharedClosure puts n units that share one relation set of n evidence records, so the closure of each unit
// has more than 2n objects. The store also has `outside` units that are not in the snapshot and refer to the
// note that the queries match. It returns the edges that a filtered search_text and a semantic_search read,
// and the number of reads of the edges of the filtered search_text.
func sharedClosure(t *testing.T, n, outside int) (int, int, int) {
	t.Helper()
	return sharedClosureIn(t, &counted{mem: memstore.New()}, n, outside)
}

func sharedClosureIn(t *testing.T, storage *counted, n, outside int) (int, int, int) {
	t.Helper()
	r := ops.NewRegistry()
	read.Register(r)
	write.Register(r)
	text.Register(r)
	store := ops.New(ops.Writer, storage, r)
	store.Profiles = kinds.Profiles{kinds.IndexProfile: true} // IDX-PRF-1
	var descs []string
	payloads := map[string][]byte{}
	add := func(desc string) string {
		descs = append(descs, string(canon.AppendString(nil, desc)))
		value, err := jsontext.Parse([]byte(desc), jsontext.Strict)
		if err != nil {
			t.Fatal(err)
		}
		normal, refusal := check.NormalIn(value, store.Profiles)
		if refusal != nil {
			t.Fatal(refusal)
		}
		return canon.Revision(normal)
	}
	put := func(data string) string {
		digest := jsontext.Digest([]byte(data))
		payloads[digest] = []byte(data)
		return `{"digest":"` + digest + `","media_type":"text/plain","size":` + strconv.Itoa(len(data)) + `}`
	}
	source := add(`{` + profile + `,"kind":"source","payload":` + put("Source text.") + `}`)
	reading := add(`{` + profile + `,"kind":"reading","source":"` + source + `","producer":"sample/reader/v1",` +
		`"coverage_profile":"sample/coverage/v1","payload":` + put("Source text.") + `}`)
	var notes, records []string
	for k := 0; k < n; k++ {
		note := add(`{` + profile + `,"kind":"artifact","artifact_type":"sample/note/v1","payload":` +
			put(fmt.Sprintf("Shared note word%04d.", k)) + `}`)
		notes = append(notes, note)
		records = append(records, add(`{`+profile+`,"kind":"evidence","subject":"`+note+`","supports":"`+reading+
			`","origin":"sample/editor/v1"}`))
	}
	for k := 0; k < outside; k++ {
		bindings := add(fmt.Sprintf(`{%s,"kind":"binding-set","parameters":{"outside":%d}}`, profile, k))
		add(fmt.Sprintf(`{%s,"kind":"knowledge-unit","binding_set":"%s","narratives":["%s"]}`, profile, bindings, notes[3]))
	}
	sort.Strings(records)
	shared := add(`{` + profile + `,"kind":"relation-set","members":["` + strings.Join(records, `","`) + `"]}`)
	var units []string
	for k := 0; k < n; k++ {
		bindings := add(fmt.Sprintf(`{%s,"kind":"binding-set","parameters":{"k":%d}}`, profile, k))
		units = append(units, add(fmt.Sprintf(`{%s,"kind":"knowledge-unit","binding_set":"%s","narratives":["%s"],`+
			`"relation_sets":["%s"],"logical_id":"unit-%04d"}`, profile, bindings, notes[k], shared, k)))
	}
	sort.Strings(units)
	snapshot := add(`{` + profile + `,"kind":"snapshot","collection":"c","units":["` + strings.Join(units, `","`) + `"]}`)
	index := add(`{` + profile + `,"kind":"retrieval-index","snapshot":"` + snapshot +
		`","method":"aavanam/hashed-terms/v1","parameters":{"dimensions":65536}}`)
	var blobs []string
	for digest, data := range payloads {
		blobs = append(blobs, `"`+digest+`":"`+ops.B64(data)+`"`)
	}
	if out := call(t, store, "put", `{"descriptors":[`+strings.Join(descs, ",")+`],"payloads":{`+strings.Join(blobs, ",")+`}}`); out.Status != "ok" {
		t.Fatalf("put: %s", out.JSON())
	}
	opened := call(t, store, "open_context", `{"roots":["`+snapshot+`","`+index+`"]}`)
	if opened.Status != "ok" {
		t.Fatalf("open_context: %s", opened.JSON())
	}
	storage.edges, storage.reads = 0, 0
	// No overlay gives a value, so the one item of the filtered search is no_metadata (DSC-FLT-9).
	found := call(t, store, "search_text", `{"context":"`+opened.Context.Str+`","query":"word0003","filter":{"equals":{"part":"seal"}}}`)
	if len(found.Items) != 1 || found.Items[0].Status != "unresolved" || found.Items[0].Reasons[0].Code != "no_metadata" {
		t.Fatalf("search_text: %s", found.JSON())
	}
	textEdges, textReads := storage.edges, storage.reads
	storage.edges = 0
	// Each unit closure has each note, so each item has a score of 1 (IDX-SRC-6).
	scored := call(t, store, "semantic_search", `{"context":"`+opened.Context.Str+`","index":"`+index+`","query":"word0003"}`)
	if scored.Status != "ok" || len(scored.Items) != n {
		t.Fatalf("semantic_search: %s", scored.JSON())
	}
	return textEdges, storage.edges, textReads
}

// The filter step of search_text and the unit step of semantic_search do not walk the closure of each unit:
// a walk of each closure reads about 4n squared edges (CRD-TXT-9, IDX-MTH-3).
func TestSharedClosureWorkIsNotSquare(t *testing.T) {
	text20, semantic20, _ := sharedClosure(t, 20, 0)
	text40, semantic40, _ := sharedClosure(t, 40, 0)
	if 10*text40 > 22*text20 {
		t.Errorf("search_text read %d edges for 20 units and %d for 40", text20, text40)
	}
	if 10*semantic40 > 22*semantic20 {
		t.Errorf("semantic_search read %d edges for 20 units and %d for 40", semantic20, semantic40)
	}
	t.Logf("search_text %d, %d; semantic_search %d, %d", text20, text40, semantic20, semantic40)
}

// With ops.TargetReader, the number of reads of a filtered search_text does not grow with the number of units.
func TestFilterReadsTheReferencesInLists(t *testing.T) {
	edges20, _, reads20 := sharedClosureIn(t, &counted{mem: memstore.New(), batch: true}, 20, 0)
	edges80, _, reads80 := sharedClosureIn(t, &counted{mem: memstore.New(), batch: true}, 80, 0)
	if reads20 != reads80 || reads80 > 10 {
		t.Errorf("search_text made %d reads for 20 units and %d for 80, want the same small number", reads20, reads80)
	}
	if want, _, _ := sharedClosure(t, 20, 0); edges20 > want {
		t.Errorf("search_text read %d edges in lists and %d one at a time", edges20, want)
	}
	if 10*edges80 > 44*edges20 {
		t.Errorf("search_text read %d edges for 20 units and %d for 80", edges20, edges80)
	}
	outsideEdges, _, _ := sharedClosureIn(t, &counted{mem: memstore.New(), batch: true}, 20, 40)
	if outsideEdges != edges20 {
		t.Errorf("search_text read %d edges with 40 units outside the context, want %d", outsideEdges, edges20)
	}
}

// A filtered search_text does not read the edges of a unit outside the read context, and no read gives a
// reference to such a unit (CRD-TXT-9, CTX-OPN-4).
func TestFilterWalkStaysInTheContext(t *testing.T) {
	edges, _, reads := sharedClosure(t, 20, 0)
	outsideEdges, _, outsideReads := sharedClosure(t, 20, 40)
	if outsideReads != reads || outsideEdges != edges {
		t.Errorf("search_text read the edges %d times and got %d references with 40 units outside the context, want %d and %d",
			outsideReads, outsideEdges, reads, edges)
	}
}

// The evidence record in the relation set of a unit is removed. The closure of the unit keeps the subject of
// the record, a note, so the overlay of the unit keeps the note in a filtered search_text. A later `put` that
// adds the record again does not change the context (CRD-TXT-9, REL-RMV-8, REL-RMV-13).
func TestFilterWalkGoesThroughARemovedObject(t *testing.T) {
	r := ops.NewRegistry()
	read.Register(r)
	write.Register(r)
	text.Register(r)
	store := ops.New(ops.Writer, memstore.New(), r)
	payloads := map[string]string{}
	put := func(descs ...string) {
		t.Helper()
		var texts, blobs []string
		for _, d := range descs {
			texts = append(texts, string(canon.AppendString(nil, d)))
		}
		for digest, data := range payloads {
			blobs = append(blobs, `"`+digest+`":"`+ops.B64([]byte(data))+`"`)
		}
		if out := call(t, store, "put", `{"descriptors":[`+strings.Join(texts, ",")+`],"payloads":{`+strings.Join(blobs, ",")+`}}`); out.Status != "ok" {
			t.Fatalf("put: %s", out.JSON())
		}
	}
	payload := func(data string) string {
		digest := jsontext.Digest([]byte(data))
		payloads[digest] = data
		return `{"digest":"` + digest + `","media_type":"text/plain","size":` + strconv.Itoa(len(data)) + `}`
	}
	source := `{` + profile + `,"kind":"source","payload":` + payload("Source text.") + `}`
	reading := `{` + profile + `,"kind":"reading","source":"` + ref(t, source) + `","producer":"sample/reader/v1",` +
		`"coverage_profile":"sample/coverage/v1","payload":` + payload("Source text.") + `}`
	note := `{` + profile + `,"kind":"artifact","artifact_type":"sample/note/v1","payload":` + payload("Removed path word9999.") + `}`
	record := `{` + profile + `,"kind":"evidence","subject":"` + ref(t, note) + `","supports":"` + ref(t, reading) +
		`","origin":"sample/editor/v1"}`
	relations := `{` + profile + `,"kind":"relation-set","members":["` + ref(t, record) + `"]}`
	bindings := `{` + profile + `,"kind":"binding-set"}`
	unit := `{` + profile + `,"kind":"knowledge-unit","binding_set":"` + ref(t, bindings) + `","relation_sets":["` + ref(t, relations) + `"]}`
	overlay := `{` + profile + `,"kind":"overlay","subject":"` + ref(t, unit) + `","origin":"sample/editor/v1","values":{"part":"seal"}}`
	overlays := `{` + profile + `,"kind":"overlay-set","members":["` + ref(t, overlay) + `"]}`
	snapshot := `{` + profile + `,"kind":"snapshot","collection":"c","units":["` + ref(t, unit) + `"],"overlay_sets":["` + ref(t, overlays) + `"]}`
	put(source, reading, note, record, relations, bindings, unit, overlay, overlays, snapshot)
	if out := call(t, store, "remove", `{"ref":"`+ref(t, record)+`","reason":"sample request"}`); out.Status != "ok" {
		t.Fatalf("remove: %s", out.JSON())
	}
	opened := call(t, store, "open_context", `{"roots":["`+ref(t, snapshot)+`"]}`)
	if opened.Status != "ok" {
		t.Fatalf("open_context: %s", opened.JSON())
	}
	for _, again := range []bool{false, true} {
		if again {
			put(record)
		}
		for value, want := range map[string]int{"seal": 1, "gasket": 0} {
			found := call(t, store, "search_text", `{"context":"`+opened.Context.Str+`","query":"word9999","filter":{"equals":{"part":"`+value+`"}}}`)
			if found.Status != "ok" || len(found.Items) != want || (want == 1 && found.Items[0].Fields[0].Val.Str != ref(t, note)) {
				t.Errorf("again %v, part %s: search_text gives %s", again, value, found.JSON())
			}
		}
	}
}
