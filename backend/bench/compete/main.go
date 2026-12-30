// Command compete is a trial generator: writers that publish at the same time, in one collection and in
// separate collections, with and without readers of an earlier snapshot. The rules of the publication
// contract and the input of each writer give the expected results. No result of the store does.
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
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/mohanraj00/aavanam/backend/api"
	"github.com/mohanraj00/aavanam/backend/bench/measure"
	"github.com/mohanraj00/aavanam/backend/bench/synth"
	"github.com/mohanraj00/aavanam/backend/conformance"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/pg"
)

type manifest struct {
	Rounds      int     `json:"rounds"`
	CellSeconds float64 `json:"cell_seconds"`
	Cells       []cell  `json:"cells"`
}

// In a race, each writer of a round has a candidate for the same head, and all publish at one time.
// In a loop, each writer reads the head, makes its candidate and publishes, with no wait for the others.
type cell struct {
	Mode    string `json:"mode"` // race or loop
	Shared  bool   `json:"shared"`
	Units   int    `json:"units"`
	Writers int    `json:"writers"`
	Readers int    `json:"readers"`
}

type result struct {
	cell
	Rounds      int                  `json:"rounds"`
	Published   int                  `json:"published"`
	Moved       int                  `json:"head_moved"`
	Reads       int                  `json:"reads"`
	Unexpected  int                  `json:"unexpected"`
	Failures    map[string]int       `json:"failures,omitempty"`
	Seconds     float64              `json:"seconds"`
	CPUSeconds  float64              `json:"process_cpu_s"`
	AllocBytes  uint64               `json:"alloc_bytes"`
	Short       bool                 `json:"short"`
	P50         map[string]float64   `json:"p50_ms"`
	P95         map[string]float64   `json:"p95_ms"`
	Max         map[string]float64   `json:"max_ms"`
	TimesMillis map[string][]float64 `json:"times_ms"`
}

type bench struct {
	m       manifest
	ctx     context.Context
	store   *ops.Store
	url     string
	client  *http.Client
	receipt string
	serial  atomic.Int64
}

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

type item struct {
	Status      string  `json:"status"`
	Ref         string  `json:"ref"`
	LogicalID   string  `json:"logical_id"`
	Candidate   string  `json:"candidate"`
	Receipt     string  `json:"receipt"`
	Head        *string `json:"head"`
	Previous    *string `json:"previous_head"`
	Disposition string  `json:"disposition"`
}

type envelope struct {
	Status  string `json:"status"`
	Reasons []struct {
		Code string `json:"code"`
	} `json:"reasons"`
	Items   []item `json:"items"`
	Context string `json:"context"`
}

func (e envelope) code() string {
	out := e.Status
	for _, r := range e.Reasons {
		out += " " + r.Code
	}
	return out
}

func (b *bench) call(op string, v any) (envelope, time.Duration) {
	body := must(v)
	start := time.Now()
	out := b.store.Call(b.ctx, jsontext.S(op), body).JSON()
	elapsed := time.Since(start)
	var e envelope
	if err := json.Unmarshal(out, &e); err != nil {
		panic(err)
	}
	return e, elapsed
}

func (b *bench) ok(op string, v any) (envelope, error) {
	e, _ := b.call(op, v)
	if e.Status != "ok" {
		return e, errors.New(op + ": " + e.code())
	}
	return e, nil
}

func (b *bench) put(list []map[string]any, payloads map[string]string) ([]string, error) {
	if payloads == nil {
		payloads = map[string]string{}
	}
	texts := make([]string, len(list))
	for i, d := range list {
		d["descriptor_profile"] = "aavanam/base/v1"
		texts[i] = string(must(d))
	}
	e, err := b.ok("put", map[string]any{"descriptors": texts, "payloads": payloads})
	if err != nil {
		return nil, err
	}
	refs := make([]string, len(e.Items))
	for i, x := range e.Items {
		refs[i] = x.Ref
	}
	return refs, nil
}

func artifact(text string, payloads map[string]string) map[string]any {
	d := digest([]byte(text))
	payloads[d] = base64.StdEncoding.EncodeToString([]byte(text))
	return map[string]any{"kind": "artifact", "artifact_type": "sample/document/v1",
		"payload": map[string]any{"digest": d, "media_type": "text/plain", "size": len(text)}}
}

// units stores one knowledge unit for each logical ID, with a new text.
func (b *bench) units(ids []string) ([]string, error) {
	payloads, list := map[string]string{}, []map[string]any{}
	for _, id := range ids {
		list = append(list, artifact(fmt.Sprintf("%s version %d", id, b.serial.Add(1)), payloads))
	}
	refs, err := b.put(list, payloads)
	for _, kind := range []string{"binding-set", "knowledge-unit"} {
		if err != nil {
			return nil, err
		}
		for i, ref := range refs {
			list[i] = map[string]any{"kind": kind, "bindings": map[string]string{"text": ref}}
			if kind == "knowledge-unit" {
				list[i] = map[string]any{"kind": kind, "logical_id": ids[i], "binding_set": ref}
			}
		}
		refs, err = b.put(list, nil)
	}
	return refs, err
}

// change is one snapshot of a writer: the units of a base with one new unit version.
type change struct {
	collection          string
	expected            string
	snapshot, candidate string
	units               []string
}

func (b *bench) stage(collection, expected string, base []string, slot int, id string) (change, string, error) {
	c := change{collection: collection, expected: expected, units: slices.Clone(base)}
	refs, err := b.units([]string{id})
	if err != nil {
		return c, "", err
	}
	c.units[slot] = refs[0]
	e, err := b.ok("create_snapshot", map[string]any{"collection": collection, "units": c.units})
	if err != nil {
		return c, "", err
	}
	c.snapshot = e.Items[0].Ref
	var head any
	if expected != "" {
		head = expected
	}
	e, _ = b.call("create_candidate", map[string]any{"snapshot": c.snapshot, "checks": []string{}, "policy": synth.Policy, "expected_head": head})
	if e.Status == "ok" {
		c.candidate = e.Items[0].Candidate
		if c.candidate == "" {
			err = errors.New("create_candidate gave no candidate")
		}
	}
	return c, e.code(), err
}

func (b *bench) publish(c change) (envelope, time.Duration) {
	return b.call("publish", map[string]any{"candidate": c.candidate, "receipt": b.receipt})
}

const moved = "incompatible head_moved"

// published tells if the result is a publication of the change. Each other result must be head_moved.
func published(e envelope, c change) (bool, error) {
	if e.code() == moved && len(e.Items) == 1 && e.Items[0].Status == "incompatible" {
		return false, nil
	}
	if e.Status != "ok" || len(e.Items) != 1 || e.Items[0].Head == nil {
		return false, errors.New("publish: " + e.code())
	}
	if x := e.Items[0]; *x.Head != c.snapshot || x.Candidate != c.candidate || x.Disposition != "published" {
		return true, fmt.Errorf("publish: disposition %s, or a wrong head or candidate", x.Disposition)
	}
	return true, nil
}

// members compares the units of the context with the expected units.
func (b *bench) members(context string, units []string) (time.Duration, error) {
	body := must(map[string]any{"context": context, "kinds": []string{"knowledge-unit"}})
	start := time.Now()
	res, err := b.client.Post(b.url+"/v1/op/list_items", "application/json", bytes.NewReader(body))
	if err != nil {
		return time.Since(start), err
	}
	defer res.Body.Close()
	out, err := io.ReadAll(res.Body)
	elapsed := time.Since(start)
	if err != nil {
		return elapsed, err
	}
	var e envelope
	if err := json.Unmarshal(out, &e); err != nil {
		return elapsed, err
	}
	got := make([]string, len(e.Items))
	for i, x := range e.Items {
		got[i] = x.Ref
	}
	slices.Sort(got)
	if e.Status != "ok" || !slices.Equal(got, slices.Sorted(slices.Values(units))) {
		return elapsed, fmt.Errorf("list_items: %s, or wrong units", e.code())
	}
	return elapsed, nil
}

// head opens the current head of a collection and compares its units.
func (b *bench) head(collection string, units []string) error {
	e, err := b.ok("open_context", map[string]any{"heads": []string{collection}})
	if err != nil {
		return err
	}
	_, err = b.members(e.Context, units)
	_, end := b.ok("close_context", map[string]any{"context": e.Context})
	return errors.Join(err, end)
}

// log compares the recorded publications of a collection with the changes that a publish call accepted.
// The records must make one chain: each previous head is the head of the record before it.
func (b *bench) log(collection string, want map[string]change) error {
	e, err := b.ok("publications", map[string]any{"collection": collection})
	if err != nil {
		return err
	}
	if len(e.Items) != len(want) {
		return fmt.Errorf("publications: %d records for %d accepted changes", len(e.Items), len(want))
	}
	last := ""
	for i, x := range e.Items {
		c, ok := want[x.Candidate]
		previous := ""
		if x.Previous != nil {
			previous = *x.Previous
		}
		if !ok || x.Head == nil || *x.Head != c.snapshot || previous != last || c.expected != last || x.Receipt != b.receipt {
			return fmt.Errorf("publications: record %d breaks the chain", i)
		}
		last = c.snapshot
	}
	return nil
}

func cpu() float64 {
	var u syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &u)
	return float64(u.Utime.Sec+u.Stime.Sec) + float64(u.Utime.Usec+u.Stime.Usec)/1e6
}

// lane is the state of one collection. The harness keeps it from its own input and the accepted calls.
type lane struct {
	mu       sync.Mutex
	name     string
	head     string
	units    []string
	ids      []string
	accepted map[string]change
	byHead   map[string]change
}

func (b *bench) run(number int, c cell) (result, error) {
	r := result{cell: c, Failures: map[string]int{}, P50: map[string]float64{}, P95: map[string]float64{},
		Max: map[string]float64{}, TimesMillis: map[string][]float64{}}
	var mu sync.Mutex
	times := map[string][]time.Duration{}
	note := func(kind string, d time.Duration, err error) {
		mu.Lock()
		defer mu.Unlock()
		if kind != "" {
			times[kind] = append(times[kind], d)
		}
		if err != nil {
			r.Unexpected++
			r.Failures[err.Error()]++
		}
	}
	count := 1
	if !c.Shared {
		count = c.Writers
	}
	lanes := make([]*lane, count)
	for i := range lanes {
		l := &lane{name: fmt.Sprintf("compete-%d-%d", number, i), accepted: map[string]change{}, byHead: map[string]change{}}
		for u := range c.Units {
			l.ids = append(l.ids, fmt.Sprintf("compete/%d/%d/%05d", number, i, u))
		}
		for at := 0; at < len(l.ids); at += 500 {
			refs, err := b.units(l.ids[at:min(at+500, len(l.ids))])
			if err != nil {
				return r, err
			}
			l.units = append(l.units, refs...)
		}
		first, code, err := b.stage(l.name, "", l.units, 0, l.ids[0])
		if err != nil || code != "ok" {
			return r, fmt.Errorf("the first candidate: %s: %w", code, err)
		}
		e, _ := b.publish(first)
		if ok, err := published(e, first); !ok || err != nil {
			return r, fmt.Errorf("the first publication: %s: %w", e.code(), err)
		}
		l.accept(first)
		lanes[i] = l
	}
	initial := slices.Clone(lanes[0].units)
	old, err := b.ok("open_context", map[string]any{"heads": []string{lanes[0].name}})
	if err != nil {
		return r, err
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	cpu0, start := cpu(), time.Now()
	stop := start.Add(time.Duration(b.m.CellSeconds * float64(time.Second)))
	done := make(chan struct{})
	var readers, writers sync.WaitGroup
	for range c.Readers {
		readers.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
				}
				d, err := b.members(old.Context, initial) // an open context must not change (its roots are fixed)
				note("read", d, err)
			}
		})
	}
	if c.Mode == "race" {
		for r.Rounds < b.m.Rounds && time.Now().Before(stop) {
			r.Rounds++
			staged, codes := make([]change, c.Writers), make([]string, c.Writers)
			for w := range c.Writers {
				writers.Go(func() {
					l, slot := lanes[w%count], (r.Rounds*c.Writers+w)%c.Units
					var err error
					staged[w], codes[w], err = b.stage(l.name, l.head, l.units, slot, l.ids[slot])
					if err == nil && codes[w] != "ok" {
						err = errors.New("create_candidate: " + codes[w])
					}
					note("", 0, err)
				})
			}
			writers.Wait()
			gate := make(chan struct{})
			won := make([]bool, c.Writers)
			heads := make([]*string, c.Writers)
			for w := range c.Writers {
				writers.Go(func() {
					<-gate
					e, d := b.publish(staged[w])
					var err error
					if won[w], err = published(e, staged[w]); err == nil {
						heads[w] = e.Items[0].Head
					}
					kind := "refused"
					if won[w] {
						kind = "publish"
					}
					note(kind, d, err)
				})
			}
			close(gate)
			writers.Wait()
			for i, l := range lanes {
				var winners []change
				for w := i; w < c.Writers; w += count {
					if won[w] {
						winners = append(winners, staged[w])
					}
				}
				if len(winners) != 1 {
					note("", 0, fmt.Errorf("%d winners for one head", len(winners)))
					return r, errors.New("the state of the collection is not known, so the cell stops")
				}
				l.accept(winners[0])
				for w := i; w < c.Writers; w += count {
					if heads[w] == nil || *heads[w] != l.head {
						note("", 0, errors.New("publish: the head of a result is not the head of the winner"))
					}
				}
				note("", 0, b.head(l.name, l.units))
			}
			// A refused candidate stays refused, and a published candidate gives no second publication.
			for w := range c.Writers {
				e, _ := b.publish(staged[w])
				if !won[w] && e.code() != moved {
					note("", 0, errors.New("a repeat of a refused candidate: "+e.code()))
				}
				if won[w] && (e.Status != "ok" || e.Items[0].Disposition == "published" || e.Items[0].Head == nil || *e.Items[0].Head != staged[w].snapshot) {
					note("", 0, errors.New("a repeat of a published candidate: "+e.code()))
				}
			}
		}
	} else {
		var rounds atomic.Int64
		for w := range c.Writers {
			writers.Go(func() {
				l := lanes[w%count]
				for time.Now().Before(stop) {
					n := int(rounds.Add(1) - 1)
					if n >= b.m.Rounds {
						return
					}
					l.mu.Lock()
					head, base := l.head, slices.Clone(l.units)
					l.mu.Unlock()
					slot := n % c.Units
					x, code, err := b.stage(l.name, head, base, slot, l.ids[slot])
					if err != nil || code != "ok" {
						if err == nil && code != moved {
							err = errors.New("create_candidate: " + code)
						}
						note("", 0, err)
						mu.Lock()
						if err == nil {
							r.Moved++ // the head moved before the candidate
						}
						mu.Unlock()
						continue
					}
					e, d := b.publish(x)
					won, err := published(e, x)
					kind := "refused"
					if won {
						kind = "publish"
						l.accept(x)
					}
					note(kind, d, err)
				}
			})
		}
		writers.Wait()
		r.Rounds = min(int(rounds.Load()), b.m.Rounds)
	}
	r.Seconds, r.CPUSeconds = time.Since(start).Seconds(), cpu()-cpu0
	close(done)
	readers.Wait()
	runtime.ReadMemStats(&after)
	r.AllocBytes = after.TotalAlloc - before.TotalAlloc
	r.Short = r.Rounds < b.m.Rounds
	for _, l := range lanes {
		note("", 0, b.log(l.name, l.accepted))
		note("", 0, b.head(l.name, l.units))
	}
	_, err = b.members(old.Context, initial)
	note("", 0, err)
	_, err = b.ok("close_context", map[string]any{"context": old.Context})
	note("", 0, err)
	r.Published, r.Reads = len(times["publish"]), len(times["read"])
	r.Moved += len(times["refused"])
	for kind, list := range times {
		of := measure.Of("", 1, list)
		r.P50[kind], r.P95[kind], r.Max[kind] = of.P50, of.P95, of.Max
		for _, d := range list {
			r.TimesMillis[kind] = append(r.TimesMillis[kind], measure.Ms(d))
		}
	}
	return r, nil
}

// accept keeps an accepted change. Two calls can return in a different order than their publications, so
// the head is the end of the chain of the accepted changes.
func (l *lane) accept(c change) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.accepted[c.candidate], l.byHead[c.expected] = c, c
	for next, ok := l.byHead[l.head]; ok; next, ok = l.byHead[l.head] {
		l.head, l.units = next.snapshot, next.units
	}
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
	b := &bench{ctx: context.Background(), client: &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 64}}}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&b.m); err != nil {
		return 0, err
	}
	registry := conformance.Registry()
	switch storage {
	case "mem":
		b.store = ops.New(ops.Writer, memstore.New(), registry)
	case "pg":
		db, err := pg.Open(b.ctx, os.Getenv("AAVANAM_PG_DSN"))
		if err != nil {
			return 0, err
		}
		defer db.Close()
		if err := db.Truncate(b.ctx); err != nil {
			return 0, err
		}
		b.store = ops.New(ops.Writer, db, registry)
	default:
		return 0, errors.New("unknown storage")
	}
	b.store.Accept(synth.Policy, func(context.Context, string, string, string) ops.Decision { return ops.Accepted })
	payloads := map[string]string{}
	text := []byte("accepted by the sample policy")
	payloads[digest(text)] = base64.StdEncoding.EncodeToString(text)
	refs, err := b.put([]map[string]any{{"kind": "receipt", "producer": "sample-producer",
		"payload": map[string]any{"digest": digest(text), "media_type": "text/plain", "size": len(text)}}}, payloads)
	if err != nil {
		return 0, err
	}
	b.receipt = refs[0]
	server := httptest.NewServer(api.Read(api.Config{Store: func() *ops.Store { return b.store }}))
	defer server.Close()
	b.url = server.URL
	report := struct {
		Storage  string   `json:"storage"`
		Manifest string   `json:"manifest_sha256"`
		Go       string   `json:"go"`
		MaxProcs int      `json:"gomaxprocs"`
		Cells    []result `json:"cells"`
	}{Storage: storage, Manifest: digest(raw), Go: runtime.Version(), MaxProcs: runtime.GOMAXPROCS(0)}
	bad := 0
	for i, c := range b.m.Cells {
		r, err := b.run(i, c)
		if err != nil {
			r.Unexpected++
			r.Failures[err.Error()]++
		}
		bad += r.Unexpected
		report.Cells = append(report.Cells, r)
		fmt.Printf("%-4s shared=%-5t units=%-4d writers=%-2d readers=%d rounds=%-3d published=%-4d moved=%-4d reads=%-5d unexpected=%d publish p50=%.2f p95=%.2f read p50=%.2f p95=%.2f\n",
			c.Mode, c.Shared, c.Units, c.Writers, c.Readers, r.Rounds, r.Published, r.Moved, r.Reads, r.Unexpected,
			r.P50["publish"], r.P95["publish"], r.P50["read"], r.P95["read"])
		for text, n := range r.Failures {
			fmt.Println("  ", n, text)
		}
		if err := os.WriteFile(out, must(report), 0o600); err != nil {
			return bad, err
		}
	}
	return bad, nil
}
