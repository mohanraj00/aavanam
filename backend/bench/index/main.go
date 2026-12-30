// Command index is a trial generator: semantic_search with the two methods of the index profile. The harness
// calculates each score and the order of the items from its own input, not from a read.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/mohanraj00/aavanam/backend/api"
	"github.com/mohanraj00/aavanam/backend/bench/measure"
	"github.com/mohanraj00/aavanam/backend/conformance"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/pg"
)

type manifest struct {
	Seed        uint64  `json:"seed"`
	Calls       int     `json:"calls"`
	ColdCalls   int     `json:"cold_calls"`
	CellSeconds float64 `json:"cell_seconds"`
	TextBytes   int     `json:"text_bytes"`
	Queries     int     `json:"queries"`
	Cells       []cell  `json:"cells"`
}

// A cell searches one index of a context. The context has Indexes index roots for one snapshot of Units
// units, and a second snapshot of Others units in a different collection. Its units are not in the index.
// A cold cell opens a new context before each call. The time has only the call after it.
type cell struct {
	Method     string `json:"method"` // hashed or vector
	Units      int    `json:"units"`
	Dimensions int    `json:"dimensions"`
	Limit      int    `json:"limit"` // 0 is a request with no limit
	Filter     bool   `json:"filter,omitempty"`
	Indexes    int    `json:"indexes"`
	Others     int    `json:"others,omitempty"`
	Clients    int    `json:"clients"`
	Cold       bool   `json:"cold,omitempty"`
}

// place is the part of a cell that makes the context.
type place struct {
	method                             string
	units, dimensions, indexes, others int
}

func (c cell) place() place { return place{c.Method, c.Units, c.Dimensions, c.Indexes, c.Others} }

type result struct {
	cell
	Attempts      int            `json:"attempts"`
	Unexpected    int            `json:"unexpected"`
	Failures      map[string]int `json:"failures,omitempty"`
	Seconds       float64        `json:"seconds"`
	CallsPerSec   float64        `json:"calls_per_s"`
	P50           float64        `json:"p50_ms"`
	P95           float64        `json:"p95_ms"`
	Max           float64        `json:"max_ms"`
	CPUSeconds    float64        `json:"process_cpu_s"`
	AllocBytes    uint64         `json:"alloc_bytes"`
	ResponseBytes int64          `json:"response_bytes"`
	Short         bool           `json:"short"`
	Times         []float64      `json:"times_ms"`
}

type unit struct {
	id, ref, group string
	words          []string
}

type fixture struct {
	units    []unit
	snapshot string
}

// target is one open context with the requests of its cells. The harness makes each expected result one time.
type target struct {
	roots   []string
	context string
	index   string
	vectors [][]int8 // of each unit, for the method vector
}

type bench struct {
	m       manifest
	ctx     context.Context
	store   *ops.Store
	url     string
	client  *http.Client
	sets    map[int]*fixture
	others  map[int]string
	targets map[place]*target
}

const model = "sha256:0000000000000000000000000000000000000000000000000000000000000001"

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func must(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

type envelope struct {
	Status  string `json:"status"`
	Reasons []struct {
		Code string `json:"code"`
	} `json:"reasons"`
	Items   []json.RawMessage `json:"items"`
	Context string            `json:"context"`
}

func decode(body []byte) (envelope, error) {
	var e envelope
	err := json.Unmarshal(body, &e)
	return e, err
}

func (e envelope) code() string {
	out := e.Status
	for _, r := range e.Reasons {
		out += " " + r.Code
	}
	return out
}

func (b *bench) direct(op string, v any) (envelope, error) {
	e, err := decode(b.store.Call(b.ctx, jsontext.S(op), must(v)).JSON())
	if err == nil && e.Status != "ok" {
		err = errors.New(op + ": " + e.code())
	}
	return e, err
}

func (b *bench) http(op string, v any) ([]byte, time.Duration, error) {
	body := must(v)
	start := time.Now()
	res, err := b.client.Post(b.url+"/v1/op/"+op, "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, time.Since(start), err
	}
	defer res.Body.Close()
	out, err := io.ReadAll(res.Body)
	elapsed := time.Since(start)
	if err == nil && res.StatusCode != http.StatusOK {
		err = fmt.Errorf("http %d", res.StatusCode)
	}
	return out, elapsed, err
}

// put stores descriptors in batches of 500 and gives their references in order.
func (b *bench) put(list []map[string]any, payloads map[string]string) ([]string, error) {
	var refs []string
	for at := 0; at < len(list); at += 500 {
		part := list[at:min(at+500, len(list))]
		texts, own := make([]string, len(part)), map[string]string{}
		for i, d := range part {
			d["descriptor_profile"] = "aavanam/base/v1"
			if p, ok := d["payload"].(map[string]any); ok {
				own[p["digest"].(string)] = payloads[p["digest"].(string)]
			}
			texts[i] = string(must(d))
		}
		e, err := b.direct("put", map[string]any{"descriptors": texts, "payloads": own})
		if err != nil {
			return nil, err
		}
		for _, raw := range e.Items {
			var item struct{ Ref string }
			if err := json.Unmarshal(raw, &item); err != nil {
				return nil, err
			}
			refs = append(refs, item.Ref)
		}
	}
	if len(refs) != len(list) {
		return nil, fmt.Errorf("put gave %d references for %d descriptors", len(refs), len(list))
	}
	return refs, nil
}

// text makes a payload of the given size and gives its words in the folded form.
func (b *bench) text(rng *rand.Rand, index int) ([]byte, []string) {
	filler := []string{"amber", "Basalt", "copper", "DELTA", "ember", "fjord", "garnet", "harbor"}
	var t strings.Builder
	var words []string
	add := func(word, after string) {
		t.WriteString(word + after)
		words = append(words, strings.ToLower(word))
	}
	add("item", " ")
	add(fmt.Sprint(index), ". ")
	for _, g := range []int{2, 7, 50} {
		if rng.IntN(g) == 0 {
			add(fmt.Sprintf("Group%d", g), ", ")
		}
	}
	skip := rng.IntN(len(filler)) // each text has no use of one word
	for t.Len() < b.m.TextBytes-16 {
		if at := rng.IntN(len(filler)); at != skip {
			add(filler[at], []string{" ", "-", "; "}[rng.IntN(3)])
		}
	}
	return []byte(t.String()), words
}

// build stores one snapshot of n units. Each unit has one text and one overlay with its group.
func (b *bench) build(collection string, n int) (*fixture, error) {
	rng := rand.New(rand.NewPCG(b.m.Seed, uint64(n)+uint64(len(collection))<<32))
	f := &fixture{units: make([]unit, n)}
	list, payloads := make([]map[string]any, n), map[string]string{}
	for i := range f.units {
		data, words := b.text(rng, i)
		data = append(data, []byte(" "+collection)...)
		words = append(words, strings.FieldsFunc(collection, func(r rune) bool { return r == '-' })...)
		f.units[i] = unit{id: fmt.Sprintf("%s/%05d", collection, i), group: fmt.Sprintf("g%d", rng.IntN(10)), words: words}
		d := digest(data)
		payloads[d] = base64.StdEncoding.EncodeToString(data)
		list[i] = map[string]any{"kind": "artifact", "artifact_type": "sample/document/v1",
			"payload": map[string]any{"digest": d, "media_type": "text/plain", "size": len(data)}}
	}
	refs, err := b.put(list, payloads)
	if err != nil {
		return nil, err
	}
	for i := range f.units {
		list[i] = map[string]any{"kind": "binding-set", "bindings": map[string]string{"text": refs[i]}}
	}
	if refs, err = b.put(list, nil); err != nil {
		return nil, err
	}
	for i := range f.units {
		list[i] = map[string]any{"kind": "knowledge-unit", "logical_id": f.units[i].id, "binding_set": refs[i]}
	}
	kus, err := b.put(list, nil)
	if err != nil {
		return nil, err
	}
	for i := range f.units {
		f.units[i].ref = kus[i]
		list[i] = map[string]any{"kind": "overlay", "subject": kus[i], "origin": "sample-producer", "values": map[string]any{"group": f.units[i].group}}
	}
	if refs, err = b.put(list, nil); err != nil {
		return nil, err
	}
	if refs, err = b.put([]map[string]any{{"kind": "overlay-set", "members": refs}}, nil); err != nil {
		return nil, err
	}
	f.snapshot, err = b.snapshot(collection, kus, refs)
	return f, err
}

func (b *bench) snapshot(collection string, units, overlays []string) (string, error) {
	e, err := b.direct("create_snapshot", map[string]any{"collection": collection, "units": units, "overlay_sets": overlays})
	if err != nil {
		return "", err
	}
	var item struct{ Ref string }
	err = json.Unmarshal(e.Items[0], &item)
	return item.Ref, err
}

// raw gives the key of a record of the vectors: the digest bytes of a reference.
func raw(ref string) []byte {
	key, err := hex.DecodeString(ref[strings.LastIndexByte(ref, ':')+1:])
	if err != nil {
		panic(err)
	}
	return key
}

func vectorIndex(snapshot string, dimensions int, data []byte) map[string]any {
	return map[string]any{"kind": "retrieval-index", "snapshot": snapshot, "method": "aavanam/supplied-vectors/v1",
		"parameters": map[string]any{"model": map[string]string{"name": "sample-model", "digest": model}, "dimensions": dimensions,
			"element": "int8", "similarity": "dot"},
		"vectors": map[string]any{"digest": digest(data), "media_type": "application/octet-stream", "size": len(data)}}
}

// index stores index number n of a snapshot. Two numbers give two different indexes.
func (b *bench) index(f *fixture, p place, n int) (string, [][]int8, error) {
	if p.method == "hashed" {
		refs, err := b.put([]map[string]any{{"kind": "retrieval-index", "snapshot": f.snapshot, "method": "aavanam/hashed-terms/v1",
			"parameters": map[string]any{"dimensions": p.dimensions + n}}}, nil)
		if err != nil {
			return "", nil, err
		}
		return refs[0], nil, nil
	}
	rng := rand.New(rand.NewPCG(b.m.Seed+uint64(n), uint64(p.units*10000+p.dimensions)))
	order := make([]int, len(f.units))
	vectors := make([][]int8, len(f.units))
	for i := range vectors {
		order[i], vectors[i] = i, make([]int8, p.dimensions)
		for j := range vectors[i] {
			vectors[i][j] = int8(rng.IntN(256) - 128)
		}
	}
	slices.SortFunc(order, func(i, j int) int { return strings.Compare(f.units[i].ref, f.units[j].ref) })
	var data []byte
	for _, i := range order {
		data = append(data, raw(f.units[i].ref)...)
		for _, x := range vectors[i] {
			data = append(data, byte(x))
		}
	}
	d := vectorIndex(f.snapshot, p.dimensions, data)
	d["descriptor_profile"] = "aavanam/base/v1"
	e, err := b.direct("put", map[string]any{"descriptors": []string{string(must(d))},
		"payloads": map[string]string{digest(data): base64.StdEncoding.EncodeToString(data)}})
	if err != nil {
		return "", nil, err
	}
	var item struct{ Ref string }
	err = json.Unmarshal(e.Items[0], &item)
	return item.Ref, vectors, err
}

// target makes the context of a place one time.
func (b *bench) target(p place) (*target, error) {
	if t, ok := b.targets[p]; ok {
		return t, nil
	}
	var err error
	if b.sets[p.units] == nil {
		if b.sets[p.units], err = b.build(fmt.Sprintf("set-%d", p.units), p.units); err != nil {
			return nil, err
		}
	}
	f := b.sets[p.units]
	t := &target{roots: []string{f.snapshot}}
	for n := range p.indexes {
		ref, vectors, err := b.index(f, p, n)
		if err != nil {
			return nil, err
		}
		t.roots = append(t.roots, ref)
		t.index, t.vectors = ref, vectors // the searches use the last index
	}
	if p.others > 0 {
		if b.others[p.others] == "" {
			other, err := b.build(fmt.Sprintf("other-%d", p.others), p.others)
			if err != nil {
				return nil, err
			}
			b.others[p.others] = other.snapshot
		}
		t.roots = append(t.roots, b.others[p.others])
	}
	if t.context, err = b.open(t.roots); err != nil {
		return nil, err
	}
	b.targets[p] = t
	return t, nil
}

func (b *bench) open(roots []string) (string, error) {
	e, err := b.direct("open_context", map[string]any{"roots": roots})
	if err == nil && e.Context == "" {
		err = errors.New("open_context gave no context")
	}
	return e.Context, err
}

type want struct {
	op      string
	request map[string]any
	code    string
	items   []map[string]any
}

func buckets(words []string, dimensions int) map[uint32]bool {
	out := map[uint32]bool{}
	for _, w := range words {
		sum := sha256.Sum256([]byte(w))
		out[binary.BigEndian.Uint32(sum[:4])%uint32(dimensions)] = true
	}
	return out
}

// wants makes the requests of a cell with their expected items: a score for each unit of the index, the
// filter, the order of IDX-SRC-6 and the window of the request.
func (b *bench) wants(c cell, t *target) []want {
	f := b.sets[c.Units]
	rng := rand.New(rand.NewPCG(b.m.Seed, 7))
	type hit struct {
		unit
		score int
	}
	out := make([]want, b.m.Queries)
	sets := make([]map[uint32]bool, len(f.units))
	dimensions := c.Dimensions + c.Indexes - 1 // of the last hashed index
	if c.Method == "hashed" {
		for i, u := range f.units {
			sets[i] = buckets(u.words, dimensions)
		}
	}
	for q := range out {
		request := map[string]any{"index": t.index}
		scores := make([]int, len(f.units))
		if c.Method == "hashed" {
			number := rng.IntN(len(f.units))
			request["query"] = fmt.Sprintf("GROUP2 group7, group50 zircon amber basalt-%d", number)
			query := buckets([]string{"group2", "group7", "group50", "zircon", "amber", "basalt", strconv.Itoa(number)}, dimensions)
			for i := range f.units {
				for x := range query {
					if sets[i][x] {
						scores[i]++
					}
				}
			}
		} else {
			vector := make([]int, c.Dimensions)
			for j := range vector {
				vector[j] = rng.IntN(256) - 128
			}
			request["vector"], request["model"] = vector, model
			for i := range f.units {
				for j, x := range t.vectors[i] {
					scores[i] += int(x) * vector[j]
				}
			}
		}
		var hits []hit
		for i, u := range f.units {
			if (c.Method == "vector" || scores[i] > 0) && (!c.Filter || u.group == "g3") {
				hits = append(hits, hit{u, scores[i]})
			}
		}
		slices.SortFunc(hits, func(x, y hit) int {
			if x.score != y.score {
				return y.score - x.score
			}
			return strings.Compare(x.id, y.id) // each unit has a different logical ID
		})
		w := want{op: "semantic_search", request: request, code: "ok"}
		if c.Filter {
			request["filter"] = map[string]any{"equals": map[string]any{"group": "g3"}}
		}
		if q%2 == 1 { // each second request starts in the list
			request["offset"] = 5
			hits = hits[min(5, len(hits)):]
		}
		if c.Limit > 0 {
			request["limit"] = c.Limit
			if len(hits) > c.Limit {
				hits, w.code = hits[:c.Limit], "partial bounds_reached"
			}
		}
		for _, x := range hits {
			w.items = append(w.items, map[string]any{"status": "ok", "ref": x.ref, "kind": "knowledge-unit", "logical_id": x.id,
				"snapshot": f.snapshot, "index": t.index, "score": x.score})
		}
		out[q] = w
	}
	return out
}

func (w want) check(body []byte) error {
	e, err := decode(body)
	if err != nil {
		return err
	}
	if e.code() != w.code || len(e.Items) != len(w.items) {
		return fmt.Errorf("want %s with %d items, got %s with %d", w.code, len(w.items), e.code(), len(e.Items))
	}
	for i, raw := range e.Items {
		var got map[string]any
		if err := json.Unmarshal(raw, &got); err != nil {
			return err
		}
		if reasons, ok := got["reasons"].([]any); ok && len(reasons) == 0 {
			delete(got, "reasons")
		}
		if !bytes.Equal(must(got), must(w.items[i])) {
			return fmt.Errorf("item %d: want %s, got %s", i, must(w.items[i]), must(got))
		}
	}
	return nil
}

func cpu() float64 {
	var u syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &u)
	return float64(u.Utime.Sec+u.Stime.Sec) + float64(u.Utime.Usec+u.Stime.Usec)/1e6
}

// run makes the attempts of one cell in a closed loop. It keeps each failure and does not retry.
func (b *bench) run(c cell) result {
	r := result{cell: c, Failures: map[string]int{}}
	t, err := b.target(c.place())
	if err != nil {
		r.Unexpected, r.Failures[err.Error()] = 1, 1
		return r
	}
	wants := b.wants(c, t)
	calls := b.m.Calls
	if c.Cold {
		calls = b.m.ColdCalls
	}
	var lock sync.Mutex
	var next atomic.Int64
	var group sync.WaitGroup
	var times []time.Duration
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	cpu0, start := cpu(), time.Now()
	stop := start.Add(time.Duration(b.m.CellSeconds * float64(time.Second)))
	for range c.Clients {
		group.Add(1)
		go func() {
			defer group.Done()
			for time.Now().Before(stop) {
				i := int(next.Add(1) - 1)
				if i >= calls {
					return
				}
				w := wants[i%len(wants)]
				id := t.context
				var err error
				if c.Cold {
					id, err = b.open(t.roots)
				}
				var body []byte
				var elapsed time.Duration
				if err == nil {
					request := maps.Clone(w.request)
					request["context"] = id
					if body, elapsed, err = b.http(w.op, request); err == nil {
						err = w.check(body)
					}
				}
				if c.Cold && id != "" {
					b.direct("close_context", map[string]any{"context": id})
				}
				lock.Lock()
				times = append(times, elapsed)
				r.Times = append(r.Times, measure.Ms(elapsed))
				r.Attempts++
				r.ResponseBytes += int64(len(body))
				if err != nil {
					r.Unexpected++
					r.Failures[err.Error()]++
				}
				lock.Unlock()
			}
		}()
	}
	group.Wait()
	r.Seconds, r.CPUSeconds = time.Since(start).Seconds(), cpu()-cpu0
	runtime.ReadMemStats(&after)
	r.AllocBytes = after.TotalAlloc - before.TotalAlloc
	of := measure.Of("", c.Clients, times)
	r.P50, r.P95, r.Max = of.P50, of.P95, of.Max
	r.CallsPerSec, r.Short = float64(r.Attempts)/r.Seconds, r.Attempts < calls
	return r
}

// boundaries runs each refusal of IDX-SRC-9 and the limits of a window one time.
func (b *bench) boundaries() map[string]string {
	out := map[string]string{}
	problem := func(name string, err error) bool {
		out[name] = "ok"
		if err != nil {
			out[name] = err.Error()
		}
		return err == nil
	}
	hashed, err := b.target(place{"hashed", 100, 256, 1, 0})
	if !problem("the hashed index opens", err) {
		return out
	}
	vector, err := b.target(place{"vector", 100, 64, 1, 0})
	if !problem("the vector index opens", err) {
		return out
	}
	f := b.sets[100]
	expect := func(name, code, context string, request map[string]any) {
		request["context"] = context
		body, _, err := b.http("semantic_search", request)
		if err == nil {
			err = want{code: code}.check(body)
		}
		problem(name, err)
	}
	numbers := make([]int, 64)
	expect("an unknown index", "not_found unknown_ref", hashed.context, map[string]any{"index": digest([]byte("none")), "query": "amber"})
	expect("an index outside the context", "not_found not_in_context", hashed.context, map[string]any{"index": vector.index, "query": "amber"})
	expect("a snapshot is not an index", "unsupported unsupported_target_kind", hashed.context, map[string]any{"index": f.snapshot, "query": "amber"})
	expect("a vector for a hashed index", "incompatible index_query_mismatch", hashed.context,
		map[string]any{"index": hashed.index, "vector": numbers, "model": model})
	expect("a text for a vector index", "incompatible index_query_mismatch", vector.context, map[string]any{"index": vector.index, "query": "amber"})
	expect("a vector that is too short", "incompatible index_query_mismatch", vector.context,
		map[string]any{"index": vector.index, "vector": numbers[:63], "model": model})
	expect("a vector of a different model", "incompatible index_query_mismatch", vector.context,
		map[string]any{"index": vector.index, "vector": numbers, "model": digest([]byte("other"))})
	expect("an element that is too large", "failed field_type", vector.context,
		map[string]any{"index": vector.index, "vector": append(slices.Clone(numbers[:63]), 128), "model": model})
	expect("a window after the end", "ok", hashed.context, map[string]any{"index": hashed.index, "query": "amber", "offset": 100, "limit": 5})
	expect("a query with no word", "failed field_type", hashed.context, map[string]any{"index": hashed.index, "query": "!"})

	refs := make([]string, 50)
	for i := range refs {
		refs[i] = f.units[i].ref
	}
	newer, err := b.snapshot("set-100", refs, []string{})
	if problem("a second snapshot of the collection", err) {
		id, err := b.open([]string{newer, hashed.index})
		if problem("a stale index opens", err) {
			expect("a stale index", "incompatible index_stale", id, map[string]any{"index": hashed.index, "query": "amber"})
		}
	}
	external, err := b.put([]map[string]any{{"kind": "retrieval-index", "snapshot": f.snapshot, "method": "sample/other/v1", "parameters": map[string]any{}}}, nil)
	if problem("an index of an external method", err) {
		id, err := b.open([]string{f.snapshot, external[0]})
		if problem("an external index opens", err) {
			expect("a search with an external method", "unsupported unsupported_profile", id, map[string]any{"index": external[0], "query": "amber"})
		}
	}
	d := vectorIndex(f.snapshot, 64, make([]byte, 100*96)) // the store never gets these bytes
	d["descriptor_profile"] = "aavanam/base/v1"
	text := must(d)
	_, err = b.direct("import", map[string]any{"bundle": map[string]any{"format": "aavanam-bundle/v1", "roots": []string{digest(text)},
		"descriptors": []string{string(text)}, "payloads": map[string]string{}, "withheld": []string{digest(make([]byte, 100*96))}}})
	if problem("an import that withholds the vectors", err) {
		id, err := b.open([]string{f.snapshot, digest(text)})
		if problem("an index with no vectors opens", err) {
			expect("a search with no vectors", "not_found payload_missing", id, map[string]any{"index": digest(text), "vector": numbers, "model": model})
		}
	}
	return out
}

func main() {
	storage := flag.String("storage", "mem", "mem or pg")
	path := flag.String("manifest", "", "the workload file")
	out := flag.String("out", "", "the result file")
	flag.Parse()
	bad, err := run(*storage, *path, *out)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if bad > 0 {
		fmt.Fprintln(os.Stderr, bad, "unexpected results")
		os.Exit(1)
	}
}

func run(storage, path, out string) (int, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	b := &bench{ctx: context.Background(), sets: map[int]*fixture{}, others: map[int]string{}, targets: map[place]*target{}, client: &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 64}}}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&b.m); err != nil {
		return 0, err
	}
	switch storage {
	case "mem":
		b.store = ops.New(ops.Writer, memstore.New(), conformance.Registry())
	case "pg":
		db, err := pg.Open(b.ctx, os.Getenv("AAVANAM_PG_DSN"))
		if err != nil {
			return 0, err
		}
		defer db.Close()
		if err := db.Truncate(b.ctx); err != nil {
			return 0, err
		}
		b.store = ops.New(ops.Writer, db, conformance.Registry())
	default:
		return 0, errors.New("unknown storage")
	}
	b.store.Profiles, _ = kinds.DeclaredProfiles(kinds.IndexProfile)
	report := struct {
		Storage    string            `json:"storage"`
		Manifest   string            `json:"manifest_sha256"`
		Go         string            `json:"go"`
		MaxProcs   int               `json:"gomaxprocs"`
		Boundaries map[string]string `json:"boundaries"`
		Cells      []result          `json:"cells"`
	}{Storage: storage, Manifest: digest(raw), Go: runtime.Version(), MaxProcs: runtime.GOMAXPROCS(0)}
	server := httptest.NewServer(api.Read(api.Config{Store: func() *ops.Store { return b.store }}))
	defer server.Close()
	b.url = server.URL
	bad := 0
	report.Boundaries = b.boundaries()
	for _, v := range report.Boundaries {
		if v != "ok" {
			bad++
		}
	}
	for _, c := range b.m.Cells {
		r := b.run(c)
		bad += r.Unexpected
		report.Cells = append(report.Cells, r)
		fmt.Printf("%-6s units=%-5d dim=%-4d limit=%-3d filter=%-5t indexes=%-2d others=%-5d clients=%-2d cold=%-5t n=%-3d unexpected=%d p50=%.2f p95=%.2f\n",
			c.Method, c.Units, c.Dimensions, c.Limit, c.Filter, c.Indexes, c.Others, c.Clients, c.Cold, r.Attempts, r.Unexpected, r.P50, r.P95)
		for text, n := range r.Failures {
			fmt.Println("  ", n, text)
		}
		if err := os.WriteFile(out, must(report), 0o600); err != nil {
			return bad, err
		}
	}
	fmt.Println("boundaries:", string(must(report.Boundaries)))
	return bad, os.WriteFile(out, must(report), 0o600)
}
