// Command bulk is a trial generator: read_many against single reads, and bulk put, on one storage.
// It builds its own members and derives each expected result from the input bytes, not from the store.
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
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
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

const (
	limitBytes = 16 << 20 // CRD-MANY-4, limits 2 and 3
	limitRefs  = 1000     // CRD-MANY-4, limit 1
	absent     = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
)

type manifest struct {
	Seed        uint64  `json:"seed"`
	Calls       int     `json:"calls"`
	CellSeconds float64 `json:"cell_seconds"`
	PutBytes    int64   `json:"put_bytes_per_cell"`
	Reads       []cell  `json:"reads"`
	Puts        []cell  `json:"puts"`
}

type cell struct {
	Mode    string `json:"mode"` // many, descriptors, single, put
	Items   int    `json:"items"`
	Bytes   int    `json:"payload_bytes"`
	Clients int    `json:"clients"`
}

type result struct {
	cell
	Expected      string         `json:"expected"`
	Attempts      int            `json:"attempts"`
	Requests      int            `json:"requests"`
	Unexpected    int            `json:"unexpected"`
	Failures      map[string]int `json:"failures,omitempty"`
	Seconds       float64        `json:"seconds"`
	CallsPerSec   float64        `json:"calls_per_s"`
	ItemsPerSec   float64        `json:"items_per_s"`
	P50           float64        `json:"p50_ms"`
	P95           float64        `json:"p95_ms"`
	Max           float64        `json:"max_ms"`
	CPUSeconds    float64        `json:"process_cpu_s"`
	AllocBytes    uint64         `json:"alloc_bytes"`
	RequestBytes  int64          `json:"request_bytes"`
	ResponseBytes int64          `json:"response_bytes"`
	Short         bool           `json:"short"` // the time or byte limit stopped the cell before `calls`
	Times         []float64      `json:"times_ms"`
}

type member struct {
	ref    string
	digest string
	size   int
	data   string // base64
}

type bench struct {
	m       manifest
	ctx     context.Context
	store   *ops.Store
	fresh   func() error
	url     string
	client  *http.Client
	members map[int][]member
	context string
	next    atomic.Uint64
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func payload(seed, id uint64, size int) []byte {
	var key [32]byte
	binary.LittleEndian.PutUint64(key[:], seed)
	binary.LittleEndian.PutUint64(key[8:], id)
	b := make([]byte, size)
	rand.NewChaCha8(key).Read(b)
	return b
}

type envelope struct {
	Status  string `json:"status"`
	Reasons []struct {
		Code string   `json:"code"`
		Refs []string `json:"refs"`
	} `json:"reasons"`
	Items   []json.RawMessage `json:"items"`
	Context string            `json:"context"`
}

func (e envelope) code() string {
	if len(e.Reasons) == 0 {
		return e.Status
	}
	return e.Status + " " + e.Reasons[0].Code
}

func decode(body []byte) (envelope, error) {
	var e envelope
	err := json.Unmarshal(body, &e)
	return e, err
}

func must(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func (b *bench) direct(op string, body []byte) []byte {
	return b.store.Call(b.ctx, jsontext.S(op), body).JSON()
}

func (b *bench) http(op string, body []byte) ([]byte, error) {
	res, err := b.client.Post(b.url+"/v1/op/"+op, "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	out, err := io.ReadAll(res.Body)
	if err == nil && res.StatusCode != http.StatusOK {
		err = fmt.Errorf("http %d", res.StatusCode)
	}
	return out, err
}

// batch gives a put request of n new artifacts and their expected values.
func (b *bench) batch(n, size int) ([]byte, []member) {
	texts, payloads, list := make([]string, n), map[string]string{}, make([]member, n)
	for i := range n {
		data := payload(b.m.Seed, b.next.Add(1), size)
		m := member{digest: digest(data), size: size, data: base64.StdEncoding.EncodeToString(data)}
		texts[i] = string(must(map[string]any{"descriptor_profile": "aavanam/base/v1", "kind": "artifact",
			"artifact_type": "sample/document/v1",
			"payload":       map[string]any{"digest": m.digest, "media_type": "application/octet-stream", "size": size}}))
		payloads[m.digest], list[i] = m.data, m
	}
	return must(map[string]any{"descriptors": texts, "payloads": payloads}), list
}

// accept checks an ok put: one item with a new reference for each descriptor, in order.
func accept(body []byte, list []member) error {
	e, err := decode(body)
	if err != nil {
		return err
	}
	if e.Status != "ok" || len(e.Items) != len(list) {
		return fmt.Errorf("put: %s, %d items", e.code(), len(e.Items))
	}
	seen := map[string]bool{}
	for i, raw := range e.Items {
		var item struct{ Ref string }
		if err := json.Unmarshal(raw, &item); err != nil {
			return err
		}
		if item.Ref == "" || seen[item.Ref] {
			return errors.New("put: a missing or repeated reference")
		}
		seen[item.Ref], list[i].ref = true, item.Ref
	}
	return nil
}

// wrap stores one knowledge unit whose binding set names the given artifacts.
func (b *bench) wrap(refs []string) (string, error) {
	bindings := map[string]string{}
	for i, ref := range refs {
		bindings[fmt.Sprintf("a%04d", i)] = ref
	}
	ref := ""
	for _, value := range []func() map[string]any{
		func() map[string]any { return map[string]any{"kind": "binding-set", "bindings": bindings} },
		func() map[string]any {
			return map[string]any{"kind": "knowledge-unit", "logical_id": fmt.Sprintf("bulk/%d", b.next.Add(1)), "binding_set": ref}
		},
	} {
		v := value()
		v["descriptor_profile"] = "aavanam/base/v1"
		list := make([]member, 1)
		body := b.direct("put", must(map[string]any{"descriptors": []string{string(must(v))}, "payloads": map[string]string{}}))
		if err := accept(body, list); err != nil {
			return "", err
		}
		ref = list[0].ref
	}
	return ref, nil
}

func (b *bench) open(refs []string) (string, error) {
	root, err := b.wrap(refs)
	if err != nil {
		return "", err
	}
	e, err := decode(b.direct("open_context", must(map[string]any{"roots": []string{root}})))
	if err == nil && (e.Status != "ok" || e.Context == "") {
		err = errors.New("open_context: " + e.code())
	}
	return e.Context, err
}

// checkItem compares one item with the input bytes. The descriptor names the digest of the payload, and
// the data field has the exact bytes.
func checkItem(raw json.RawMessage, m member, descriptors bool) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	var item struct {
		Status, Ref, Kind string
		Data              *string
		Descriptor        struct {
			Payload struct {
				Digest string
				Size   int
			}
		}
	}
	if err := json.Unmarshal(raw, &item); err != nil {
		return err
	}
	if item.Status != "ok" || item.Ref != m.ref || item.Kind != "artifact" || item.Descriptor.Payload.Digest != m.digest ||
		item.Descriptor.Payload.Size != m.size {
		return fmt.Errorf("wrong item %s %s", item.Status, item.Ref)
	}
	_, has := fields["data"]
	if descriptors {
		if has {
			return errors.New("data in a descriptor item")
		}
	} else if item.Data == nil || *item.Data != m.data {
		return errors.New("wrong payload bytes")
	}
	return nil
}

func checkItems(body []byte, list []member, descriptors bool) error {
	e, err := decode(body)
	if err != nil {
		return err
	}
	if e.Status != "ok" || len(e.Items) != len(list) {
		return fmt.Errorf("%s, %d items", e.code(), len(e.Items))
	}
	for i, raw := range e.Items {
		if err := checkItem(raw, list[i], descriptors); err != nil {
			return fmt.Errorf("item %d: %w", i, err)
		}
	}
	return nil
}

func refuse(body []byte, code string) error {
	e, err := decode(body)
	if err == nil && (e.code() != code || len(e.Items) != 0) {
		err = fmt.Errorf("want %s with no items, got %s with %d", code, e.code(), len(e.Items))
	}
	return err
}

// expected applies CRD-MANY-4 to the input sizes.
func expected(c cell) string {
	if c.Mode == "many" && int64(c.Items)*int64(c.Bytes) > limitBytes || (c.Mode == "many" || c.Mode == "descriptors") && c.Items > limitRefs {
		return "failed incomplete_result"
	}
	return "ok"
}

// window gives the members of attempt i: a different start for each attempt, and a repeat when the
// request has more entries than the fixture.
func (b *bench) window(c cell, i int) []member {
	all := b.members[c.Bytes]
	out := make([]member, c.Items)
	for j := range out {
		out[j] = all[(i*97+j)%len(all)]
	}
	return out
}

func (b *bench) read(c cell, i int) (reqs int, in, out int64, elapsed time.Duration, err error) {
	list := b.window(c, i)
	if c.Mode == "single" {
		bodies := make([][]byte, len(list))
		requests := make([][]byte, len(list))
		for j, m := range list {
			requests[j] = must(map[string]any{"context": b.context, "ref": m.ref})
		}
		start := time.Now()
		for j := range list {
			if bodies[j], err = b.http("read", requests[j]); err != nil {
				return j + 1, in, out, time.Since(start), err
			}
		}
		elapsed = time.Since(start)
		for j := range list {
			in, out = in+int64(len(requests[j])), out+int64(len(bodies[j]))
			if e := checkItems(bodies[j], list[j:j+1], false); e != nil && err == nil {
				err = e
			}
		}
		return len(list), in, out, elapsed, err
	}
	refs := make([]string, len(list))
	for j, m := range list {
		refs[j] = m.ref
	}
	request := map[string]any{"context": b.context, "refs": refs}
	if c.Mode == "descriptors" {
		request["descriptors_only"] = true
	}
	data := must(request)
	start := time.Now()
	body, err := b.http("read_many", data)
	elapsed = time.Since(start)
	if err == nil {
		if want := expected(c); want != "ok" {
			err = refuse(body, want)
		} else {
			err = checkItems(body, list, c.Mode == "descriptors")
		}
	}
	return 1, int64(len(data)), int64(len(body)), elapsed, err
}

func cpu() float64 {
	var u syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &u)
	return float64(u.Utime.Sec+u.Stime.Sec) + float64(u.Utime.Usec+u.Stime.Usec)/1e6
}

// run makes the attempts of one cell in a closed loop. It keeps each failure and does not retry.
func (b *bench) run(c cell, calls int, attempt func(i int) (int, int64, int64, time.Duration, error)) result {
	r := result{cell: c, Expected: expected(c), Failures: map[string]int{}}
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
				n, in, out, elapsed, err := attempt(i)
				lock.Lock()
				times = append(times, elapsed)
				r.Times = append(r.Times, measure.Ms(elapsed))
				r.Attempts, r.Requests = r.Attempts+1, r.Requests+n
				r.RequestBytes, r.ResponseBytes = r.RequestBytes+in, r.ResponseBytes+out
				if err != nil {
					r.Unexpected++
					r.Failures[err.Error()]++
				}
				lock.Unlock()
			}
		}()
	}
	group.Wait()
	r.Seconds = time.Since(start).Seconds()
	r.CPUSeconds = cpu() - cpu0
	runtime.ReadMemStats(&after)
	r.AllocBytes = after.TotalAlloc - before.TotalAlloc
	of := measure.Of("", c.Clients, times)
	r.P50, r.P95, r.Max = of.P50, of.P95, of.Max
	r.CallsPerSec = float64(r.Attempts) / r.Seconds
	if r.Expected == "ok" {
		r.ItemsPerSec = r.CallsPerSec * float64(c.Items)
	}
	r.Short = r.Attempts < b.m.Calls
	return r
}

// put runs one put cell on a new store. After the clock stops, each stored member is read and compared.
func (b *bench) put(c cell) (result, error) {
	if err := b.fresh(); err != nil {
		return result{}, err
	}
	calls := b.m.Calls
	if per := int64(c.Items) * int64(c.Bytes); int64(calls)*per > b.m.PutBytes {
		calls = max(1, int(b.m.PutBytes/per))
	}
	var lock sync.Mutex
	var stored []member
	r := b.run(c, calls, func(int) (int, int64, int64, time.Duration, error) {
		request, list := b.batch(c.Items, c.Bytes)
		start := time.Now()
		body := b.direct("put", request)
		elapsed := time.Since(start)
		err := accept(body, list)
		if err == nil {
			lock.Lock()
			stored = append(stored, list...)
			lock.Unlock()
		}
		return 1, int64(len(request)), int64(len(body)), elapsed, err
	})
	step := max(1, min(limitRefs, limitBytes/c.Bytes))
	for at := 0; at < len(stored); at += step {
		part := stored[at:min(at+step, len(stored))]
		refs := make([]string, len(part))
		for i, m := range part {
			refs[i] = m.ref
		}
		id, err := b.open(refs)
		if err != nil {
			return r, err
		}
		if err := checkItems(b.direct("read_many", must(map[string]any{"context": id, "refs": refs})), part, false); err != nil {
			return r, fmt.Errorf("read back: %w", err)
		}
		b.direct("close_context", must(map[string]any{"context": id}))
	}
	return r, nil
}

// boundaries runs each correctness case one time. An error is a wrong result.
func (b *bench) boundaries() map[string]string {
	out := map[string]string{}
	note := func(name string, err error) {
		out[name] = "ok"
		if err != nil {
			out[name] = err.Error()
		}
	}
	many := func(list []member, descriptors bool) []byte {
		refs := make([]string, len(list))
		for i, m := range list {
			refs[i] = m.ref
		}
		body, err := b.http("read_many", must(map[string]any{"context": b.context, "refs": refs, "descriptors_only": descriptors}))
		if err != nil {
			return []byte(err.Error())
		}
		return body
	}
	mib, kib := b.members[1<<20], b.members[1<<10]
	exact := append([]member{}, mib[:16]...)
	note("payload sum at the limit", checkItems(many(exact, false), exact, false))
	over := append(exact, kib[0])
	note("payload sum above the limit", refuse(many(over, false), "failed incomplete_result"))
	note("descriptors have no payload limit", checkItems(many(over, true), over, true))
	repeat := []member{kib[0], kib[1], kib[0], kib[0]}
	note("duplicates keep their order", checkItems(many(repeat, false), repeat, false))
	thousand := b.window(cell{Items: limitRefs, Bytes: 1 << 10}, 0)
	note("1000 references", checkItems(many(thousand, false), thousand, false))
	note("1001 references", refuse(many(append(thousand, kib[0]), true), "failed incomplete_result"))

	mixed := []member{kib[0], {ref: absent}, kib[1]}
	e, err := decode(many(mixed, false))
	if err == nil && (e.code() != "partial items_not_ok" || len(e.Items) != 3) {
		err = fmt.Errorf("mixed: %s, %d items", e.code(), len(e.Items))
	}
	if err == nil {
		err = errors.Join(checkItem(e.Items[0], mixed[0], false), checkItem(e.Items[2], mixed[2], false))
		single, _ := decode(b.direct("read", must(map[string]any{"context": b.context, "ref": absent})))
		if len(single.Items) != 1 || !bytes.Equal(single.Items[0], e.Items[1]) {
			err = errors.Join(err, errors.New("the missing item differs from read"))
		}
	}
	note("a missing reference gives a partial result", err)

	// A wrong payload in one of ten descriptors must stop the whole put.
	request, list := b.batch(10, 1<<10)
	var fields map[string]any
	json.Unmarshal(request, &fields)
	fields["payloads"].(map[string]any)[list[9].digest] = kib[0].data
	e, err = decode(b.direct("put", must(fields)))
	if err == nil && (e.code() != "failed digest_mismatch" || len(e.Items) != 10) {
		err = fmt.Errorf("wrong bytes: %s, %d items", e.code(), len(e.Items))
	}
	for i := 0; err == nil && i < len(e.Items); i++ {
		want := "failed batch_aborted" // STS-ENV-5
		if i == 9 {
			want = "failed digest_mismatch"
		}
		item, bad := decode(e.Items[i])
		if err = bad; err == nil && item.code() != want {
			err = fmt.Errorf("item %d of a refused put: %s", i, item.code())
		}
	}
	if err == nil {
		// The references of the ten objects come from a separate store with the correct request.
		other := ops.New(ops.Writer, memstore.New(), conformance.Registry())
		err = accept(other.Call(b.ctx, jsontext.S("put"), request).JSON(), list)
		for _, m := range list {
			// KND-REF-2: a store without the object refuses a reference to it.
			if _, e := b.wrap([]string{m.ref}); e == nil || e.Error() != "put: not_found missing_target, 1 items" {
				err = errors.Join(err, fmt.Errorf("an object of a refused put: %v", e))
			}
		}
	}
	note("a refused put stores nothing", err)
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
	b := &bench{ctx: context.Background(), members: map[int][]member{}, client: &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 64}}}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&b.m); err != nil {
		return 0, err
	}
	switch storage {
	case "mem":
		b.fresh = func() error { b.store = ops.New(ops.Writer, memstore.New(), conformance.Registry()); return nil }
	case "pg":
		db, err := pg.Open(b.ctx, os.Getenv("AAVANAM_PG_DSN"))
		if err != nil {
			return 0, err
		}
		defer db.Close()
		b.fresh = func() error {
			b.store = ops.New(ops.Writer, db, conformance.Registry())
			return db.Truncate(b.ctx)
		}
	default:
		return 0, errors.New("unknown storage")
	}
	if err := b.fresh(); err != nil {
		return 0, err
	}
	var roots []string
	for _, f := range []struct{ size, count, each int }{{1 << 10, 1000, 500}, {64 << 10, 250, 100}, {1 << 20, 32, 8}} {
		for len(b.members[f.size]) < f.count {
			request, list := b.batch(min(f.each, f.count-len(b.members[f.size])), f.size)
			if err := accept(b.direct("put", request), list); err != nil {
				return 0, err
			}
			b.members[f.size] = append(b.members[f.size], list...)
			for _, m := range list {
				roots = append(roots, m.ref)
			}
		}
	}
	if b.context, err = b.open(roots); err != nil {
		return 0, err
	}
	server := httptest.NewServer(api.Read(api.Config{Store: func() *ops.Store { return b.store }}))
	defer server.Close()
	b.url = server.URL
	report := struct {
		Storage    string            `json:"storage"`
		Manifest   string            `json:"manifest_sha256"`
		Go         string            `json:"go"`
		MaxProcs   int               `json:"gomaxprocs"`
		Boundaries map[string]string `json:"boundaries"`
		Cells      []result          `json:"cells"`
		Error      string            `json:"error,omitempty"`
	}{Storage: storage, Manifest: digest(raw), Go: runtime.Version(), MaxProcs: runtime.GOMAXPROCS(0), Boundaries: b.boundaries()}
	bad := 0
	for _, v := range report.Boundaries {
		if v != "ok" {
			bad++
		}
	}
	save := func() error { return os.WriteFile(out, must(report), 0o600) }
	show := func(r result) {
		bad += r.Unexpected
		report.Cells = append(report.Cells, r)
		fmt.Printf("%-11s items=%-4d bytes=%-7d clients=%-2d n=%-4d unexpected=%d p50=%.2f p95=%.2f items/s=%.0f %s\n",
			r.Mode, r.Items, r.Bytes, r.Clients, r.Attempts, r.Unexpected, r.P50, r.P95, r.ItemsPerSec, r.Expected)
	}
	for _, c := range b.m.Reads {
		show(b.run(c, b.m.Calls, func(i int) (int, int64, int64, time.Duration, error) { return b.read(c, i) }))
		if err := save(); err != nil {
			return bad, err
		}
	}
	for _, c := range b.m.Puts {
		r, err := b.put(c)
		if err != nil {
			report.Error = err.Error()
			save()
			return bad, err
		}
		show(r)
		if err := save(); err != nil {
			return bad, err
		}
	}
	fmt.Println("boundaries:", string(must(report.Boundaries)))
	return bad, save()
}
