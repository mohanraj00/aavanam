// Command find is a trial generator: list_items and search_text in contexts of different sizes, on one
// storage. It plants each match, and it derives each expected item from its own input, not from a read.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/mohanraj00/aavanam/backend/api"
	"github.com/mohanraj00/aavanam/backend/bench/measure"
	"github.com/mohanraj00/aavanam/backend/conformance"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/pg"
)

const kind = "artifact"

type manifest struct {
	Seed        uint64  `json:"seed"`
	Calls       int     `json:"calls"`
	ColdCalls   int     `json:"cold_calls"`
	CellSeconds float64 `json:"cell_seconds"`
	TextBytes   int     `json:"text_bytes"`
	Cells       []cell  `json:"cells"`
}

// A cell of mode page lists a window of Hits artifacts. The other modes find Hits planted units.
// A cold cell opens a new context before each call. The time has only the call after it.
type cell struct {
	Units   int    `json:"units"`
	Mode    string `json:"mode"` // page, ids, filter, search, search_filter
	Hits    int    `json:"hits"`
	Clients int    `json:"clients"`
	Cold    bool   `json:"cold,omitempty"`
}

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
	id, artifact, ku string
	group            int
	start            int // offset of the planted word in the text
}

type fixture struct {
	units    []unit
	sorted   []string // artifact references, ascending
	snapshot string
	context  string
	seconds  float64
}

type bench struct {
	m      manifest
	ctx    context.Context
	store  *ops.Store
	url    string
	client *http.Client
	sets   map[int]*fixture
}

var groups = []int{1000, 100, 10} // the size of each planted group

func word(group int) string { return fmt.Sprintf("needle%d", group) }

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

// text makes a payload of the given size. A unit of a group has the planted word one time, with mixed
// case. Each text also has longer words with the planted word in them, which must not match.
func (b *bench) text(rng *rand.Rand, index, group int) ([]byte, int) {
	filler := []string{"amber", "basalt", "copper", "delta", "ember", "fjord", "garnet", "harbor"}
	start := -1
	var t strings.Builder
	fmt.Fprintf(&t, "item %d. ", index)
	plant := b.m.TextBytes/4 + rng.IntN(b.m.TextBytes/2)
	for t.Len() < b.m.TextBytes-24 {
		if group > 0 && start < 0 && t.Len() >= plant {
			start = t.Len()
			t.WriteString([]string{"needle", "Needle", "NEEDLE"}[rng.IntN(3)] + fmt.Sprint(group) + ", ")
			continue
		}
		if rng.IntN(20) == 0 {
			t.WriteString([]string{"needle10x ", "xneedle100 ", "needle1000needle ", "needle "}[rng.IntN(4)])
			continue
		}
		t.WriteString(filler[rng.IntN(len(filler))] + " ")
	}
	return []byte(t.String()), start
}

// build stores one snapshot of n units. Each unit has one text and one overlay with its group.
func (b *bench) build(n int) (*fixture, error) {
	began := time.Now()
	rng := rand.New(rand.NewPCG(b.m.Seed, uint64(n)))
	f := &fixture{units: make([]unit, n)}
	order, at := rng.Perm(n), 0
	for _, g := range groups {
		if 5*g > n {
			continue // Most units must have no planted word.
		}
		for range g {
			f.units[order[at]].group = g
			at++
		}
	}
	list, payloads := make([]map[string]any, n), map[string]string{}
	for i := range f.units {
		data, start := b.text(rng, n*100000+i, f.units[i].group)
		if (start >= 0) != (f.units[i].group > 0) {
			return nil, errors.New("a planted word is absent")
		}
		f.units[i].id, f.units[i].start = fmt.Sprintf("find/%d/%05d", n, i), start
		d := digest(data)
		payloads[d] = base64.StdEncoding.EncodeToString(data)
		list[i] = map[string]any{"kind": kind, "artifact_type": "sample/document/v1",
			"payload": map[string]any{"digest": d, "media_type": "text/plain", "size": len(data)}}
	}
	refs, err := b.put(list, payloads)
	if err != nil {
		return nil, err
	}
	for i := range f.units {
		f.units[i].artifact = refs[i]
		list[i] = map[string]any{"kind": "binding-set", "bindings": map[string]string{"text": refs[i]}}
	}
	f.sorted = slices.Sorted(slices.Values(refs))
	if refs, err = b.put(list, nil); err != nil {
		return nil, err
	}
	for i := range f.units {
		list[i] = map[string]any{"kind": "knowledge-unit", "logical_id": f.units[i].id, "binding_set": refs[i]}
	}
	if refs, err = b.put(list, nil); err != nil {
		return nil, err
	}
	for i := range f.units {
		f.units[i].ku = refs[i]
		list[i] = map[string]any{"kind": "overlay", "subject": refs[i], "origin": "sample-producer",
			"values": map[string]any{"group": fmt.Sprintf("g%d", f.units[i].group), "rank": i}}
	}
	kus := refs
	if refs, err = b.put(list, nil); err != nil {
		return nil, err
	}
	if refs, err = b.put([]map[string]any{{"kind": "overlay-set", "members": refs}}, nil); err != nil {
		return nil, err
	}
	e, err := b.direct("create_snapshot", map[string]any{"collection": fmt.Sprintf("find-%d", n), "units": kus, "overlay_sets": refs})
	if err != nil {
		return nil, err
	}
	var item struct{ Ref string }
	if err := json.Unmarshal(e.Items[0], &item); err != nil {
		return nil, err
	}
	f.snapshot = item.Ref
	f.context, err = b.open(f)
	f.seconds = time.Since(began).Seconds()
	return f, err
}

func (b *bench) open(f *fixture) (string, error) {
	e, err := b.direct("open_context", map[string]any{"roots": []string{f.snapshot}})
	if err == nil && e.Context == "" {
		err = errors.New("open_context gave no context")
	}
	return e.Context, err
}

type want struct {
	op      string
	request map[string]any
	code    string
	items   []map[string]any // the exact items, in order
}

func location(ref, kind string, id any) map[string]any {
	return map[string]any{"status": "ok", "ref": ref, "kind": kind, "logical_id": id}
}

// want gives the request of attempt i and its exact result.
func (b *bench) want(c cell, i int) want {
	f := b.sets[c.Units]
	w := want{op: "list_items", request: map[string]any{}, code: "ok"}
	switch c.Mode {
	case "page":
		offset := i * 37 % (len(f.sorted) - c.Hits + 1)
		w.request = map[string]any{"kinds": []string{kind}, "offset": offset, "limit": c.Hits}
		for _, ref := range f.sorted[offset : offset+c.Hits] {
			w.items = append(w.items, location(ref, kind, nil))
		}
		if offset+c.Hits < len(f.sorted) {
			w.code = "partial bounds_reached"
		}
	case "ids":
		var ids []string
		for j := range c.Hits {
			u := f.units[(i*37+j*7)%len(f.units)]
			ids = append(ids, u.id)
			w.items = append(w.items, location(u.ku, "knowledge-unit", u.id))
		}
		slices.SortFunc(w.items, func(x, y map[string]any) int {
			return strings.Compare(x["logical_id"].(string), y["logical_id"].(string))
		})
		w.request = map[string]any{"logical_ids": ids}
	case "filter":
		w.request = map[string]any{"kinds": []string{"knowledge-unit"}, "filter": map[string]any{"equals": map[string]any{"group": fmt.Sprintf("g%d", c.Hits)}}}
		for _, u := range f.units { // The units are in the order of their logical IDs.
			if u.group == c.Hits {
				w.items = append(w.items, location(u.ku, "knowledge-unit", u.id))
			}
		}
	case "search", "search_filter":
		w.op = "search_text"
		w.request = map[string]any{"query": word(c.Hits)}
		if c.Mode == "search_filter" {
			w.request["filter"] = map[string]any{"equals": map[string]any{"group": fmt.Sprintf("g%d", c.Hits)}}
		}
		for _, u := range f.units {
			if u.group == c.Hits && c.Hits > 0 {
				w.items = append(w.items, map[string]any{"status": "ok", "ref": u.artifact, "snapshots": []any{f.snapshot},
					"selector": map[string]any{"selector_profile": "aavanam/bytes/v1", "start": float64(u.start), "end": float64(u.start + len(word(c.Hits)))}})
			}
		}
		slices.SortFunc(w.items, func(x, y map[string]any) int { return strings.Compare(x["ref"].(string), y["ref"].(string)) })
	default:
		panic("unknown mode " + c.Mode)
	}
	if len(w.items) != c.Hits {
		panic(fmt.Sprintf("cell %+v expects %d items", c, len(w.items)))
	}
	return w
}

// check compares the whole result. A field that the contract does not name is a wrong result.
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
				w := b.want(c, i)
				id := b.sets[c.Units].context
				var err error
				if c.Cold {
					id, err = b.open(b.sets[c.Units])
				}
				var body []byte
				var elapsed time.Duration
				if err == nil {
					w.request["context"] = id
					if body, elapsed, err = b.http(w.op, w.request); err == nil {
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

// boundaries runs each correctness case one time on the smallest fixture and on three small contexts.
func (b *bench) boundaries() map[string]string {
	out := map[string]string{}
	f := b.sets[100]
	expect := func(name string, w want, context string) {
		w.request["context"] = context
		body, _, err := b.http(w.op, w.request)
		if err == nil {
			err = w.check(body)
		}
		out[name] = "ok"
		if err != nil {
			out[name] = err.Error()
		}
	}
	list := func(code string, items []map[string]any, request map[string]any) want {
		return want{op: "list_items", request: request, code: code, items: items}
	}
	search := func(code string, items []map[string]any, request map[string]any) want {
		return want{op: "search_text", request: request, code: code, items: items}
	}
	last := f.sorted[len(f.sorted)-1]
	expect("the last page is complete", list("ok", []map[string]any{location(last, kind, nil)},
		map[string]any{"kinds": []string{kind}, "offset": len(f.sorted) - 1, "limit": 1}), f.context)
	expect("a page after the end is empty", list("ok", nil, map[string]any{"kinds": []string{kind}, "offset": len(f.sorted), "limit": 5}), f.context)
	expect("an unknown kind is refused", list("unsupported unknown_kind", nil, map[string]any{"kinds": []string{"no-such-kind"}}), f.context)
	expect("an unknown logical ID gives no item", list("ok", nil, map[string]any{"logical_ids": []string{"find/none"}}), f.context)
	expect("a repeated kind is refused", list("failed field_count", nil, map[string]any{"kinds": []string{kind, kind}}), f.context)
	expect("a limit of zero is refused", list("failed field_type", nil, map[string]any{"limit": 0}), f.context)
	expect("a query with no word is refused", search("failed field_type", nil, map[string]any{"query": " . , "}), f.context)
	expect("a word in a longer word is no match", search("ok", nil, map[string]any{"query": "needle1000"}), f.context)
	expect("a filter with no matching unit removes the matches", search("ok", nil,
		map[string]any{"query": word(10), "filter": map[string]any{"equals": map[string]any{"group": "none"}}}), f.context)
	expect("an unknown context is refused", list("failed context_expired", nil, map[string]any{}), "no-such-context")

	// Three units: one with no overlay, one with two overlays that disagree, one that is correct.
	err := func() error {
		payloads, list := map[string]string{}, []map[string]any{}
		for i := range 3 {
			data := []byte(fmt.Sprintf("case %d alpha beta alpha beta", i))
			payloads[digest(data)] = base64.StdEncoding.EncodeToString(data)
			list = append(list, map[string]any{"kind": kind, "artifact_type": "sample/document/v1",
				"payload": map[string]any{"digest": digest(data), "media_type": "text/plain", "size": len(data)}})
		}
		arts, err := b.put(list, payloads)
		if err != nil {
			return err
		}
		for i := range list {
			list[i] = map[string]any{"kind": "binding-set", "bindings": map[string]string{"text": arts[i]}}
		}
		sets, err := b.put(list, nil)
		if err != nil {
			return err
		}
		for i := range list {
			list[i] = map[string]any{"kind": "knowledge-unit", "logical_id": fmt.Sprintf("case/%d", i), "binding_set": sets[i]}
		}
		kus, err := b.put(list, nil)
		if err != nil {
			return err
		}
		overlay := func(ku, v string) map[string]any {
			return map[string]any{"kind": "overlay", "subject": ku, "origin": "sample-producer", "values": map[string]any{"group": v}}
		}
		overlays, err := b.put([]map[string]any{overlay(kus[1], "x"), overlay(kus[1], "y"), overlay(kus[2], "x")}, nil)
		if err != nil {
			return err
		}
		set, err := b.put([]map[string]any{{"kind": "overlay-set", "members": overlays}}, nil)
		if err != nil {
			return err
		}
		e, err := b.direct("create_snapshot", map[string]any{"collection": "find-cases", "units": kus, "overlay_sets": set})
		if err != nil {
			return err
		}
		var item struct{ Ref string }
		json.Unmarshal(e.Items[0], &item)
		id, err := b.open(&fixture{snapshot: item.Ref})
		if err != nil {
			return err
		}
		body, _, err := b.http("list_items", map[string]any{"context": id, "kinds": []string{"knowledge-unit"},
			"filter": map[string]any{"equals": map[string]any{"group": "x"}}})
		if err != nil {
			return err
		}
		if e, err = decode(body); err != nil {
			return err
		}
		got := []string{e.code()}
		for _, raw := range e.Items {
			one, _ := decode(raw)
			got = append(got, one.code())
		}
		if s := strings.Join(got, "; "); s != "partial items_not_ok; unresolved no_metadata; ambiguous overlay_conflict; ok" {
			return errors.New(s)
		}
		// Two matches in one text, in the order of their offsets.
		w := search("ok", nil, map[string]any{"query": "Alpha-BETA"})
		for _, ref := range slices.Sorted(slices.Values(arts)) {
			for _, start := range []float64{7, 18} {
				w.items = append(w.items, map[string]any{"status": "ok", "ref": ref, "snapshots": []any{item.Ref},
					"selector": map[string]any{"selector_profile": "aavanam/bytes/v1", "start": start, "end": start + 10}})
			}
		}
		expect("two matches of a phrase in one text", w, id)
		return nil
	}()
	out["absent and conflicting metadata are not a non-match"] = "ok"
	if err != nil {
		out["absent and conflicting metadata are not a non-match"] = err.Error()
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
	b := &bench{ctx: context.Background(), sets: map[int]*fixture{}, client: &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 64}}}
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
	report := struct {
		Storage    string             `json:"storage"`
		Manifest   string             `json:"manifest_sha256"`
		Go         string             `json:"go"`
		MaxProcs   int                `json:"gomaxprocs"`
		Build      map[string]float64 `json:"build_seconds"`
		Boundaries map[string]string  `json:"boundaries"`
		Cells      []result           `json:"cells"`
	}{Storage: storage, Manifest: digest(raw), Go: runtime.Version(), MaxProcs: runtime.GOMAXPROCS(0), Build: map[string]float64{}}
	server := httptest.NewServer(api.Read(api.Config{Store: func() *ops.Store { return b.store }}))
	defer server.Close()
	b.url = server.URL
	bad := 0
	for _, n := range []int{100, 1000, 10000} {
		if !slices.ContainsFunc(b.m.Cells, func(c cell) bool { return c.Units == n }) && n != 100 {
			continue
		}
		if b.sets[n], err = b.build(n); err != nil {
			return 0, fmt.Errorf("fixture of %d units: %w", n, err)
		}
		report.Build[fmt.Sprint(n)] = b.sets[n].seconds
	}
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
		fmt.Printf("%-13s units=%-5d hits=%-4d clients=%-2d cold=%-5t n=%-4d unexpected=%d p50=%.2f p95=%.2f\n",
			c.Mode, c.Units, c.Hits, c.Clients, c.Cold, r.Attempts, r.Unexpected, r.P50, r.P95)
		for text, n := range r.Failures {
			fmt.Println("  ", n, text)
		}
		if err := os.WriteFile(out, must(report), 0o600); err != nil {
			return bad, err
		}
	}
	fmt.Println("boundaries:", string(must(report.Boundaries)))
	fmt.Println("build seconds:", string(must(report.Build)))
	return bad, os.WriteFile(out, must(report), 0o600)
}
