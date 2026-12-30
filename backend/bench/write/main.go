// Command write is a trial generator: put, import and raw import with several descriptor counts and sizes,
// refused writes, and the bytes of supplied vectors. The harness makes each reference from its own input.
// The expected results are these references and the rules of the contract, not a result of the store.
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
	"math/rand/v2"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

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
	CellSeconds float64 `json:"cell_seconds"`
	CellBytes   int     `json:"cell_bytes"`
	FlightBytes int     `json:"flight_bytes"`
	Cells       []cell  `json:"cells"`
}

type cell struct {
	Form       string `json:"form"`       // put, import or raw
	Count      int    `json:"count"`      // descriptors in one call
	Payload    int    `json:"payload"`    // bytes of each payload
	Descriptor int    `json:"descriptor"` // smallest bytes of each descriptor, or 0
	Clients    int    `json:"clients"`
	// Case is empty for a correct new write. repeat sends a write that the store has. wrong, missing and
	// corrupt have one bad descriptor or payload at the end of the call. vectors writes an index with
	// Payload bytes of vectors, and disorder does this with two records in the wrong order.
	Case string `json:"case"`
}

type result struct {
	cell
	Calls        int            `json:"calls"`
	Short        bool           `json:"short"`
	Unexpected   int            `json:"unexpected"`
	Failures     map[string]int `json:"failures,omitempty"`
	RequestBytes int            `json:"request_bytes"`
	Seconds      float64        `json:"seconds"`
	CPUSeconds   float64        `json:"process_cpu_s"`
	AllocBytes   uint64         `json:"alloc_bytes"`
	PeakRSSKiB   int64          `json:"process_peak_rss_kib"` // of the process from its start
	P50          float64        `json:"p50_ms"`
	P95          float64        `json:"p95_ms"`
	Max          float64        `json:"max_ms"`
	TimesMillis  []float64      `json:"times_ms"`
}

type storage interface {
	ops.Storage
	Fingerprint() string
}

type bench struct {
	m     manifest
	ctx   context.Context
	fresh func() (storage, error)
	keep  storage
	store *ops.Store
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

type envelope struct {
	Status  string `json:"status"`
	Reasons []struct {
		Code string `json:"code"`
	} `json:"reasons"`
	Items []struct {
		Ref     string `json:"ref"`
		Status  string `json:"status"`
		Reasons []struct {
			Code string `json:"code"`
		} `json:"reasons"`
	} `json:"items"`
}

func parse(b []byte) envelope {
	var e envelope
	if err := json.Unmarshal(b, &e); err != nil {
		panic(err)
	}
	return e
}

// code gives the status and each reason code of the envelope and of its items, one time each.
func (e envelope) code() string {
	out := []string{}
	for _, r := range e.Reasons {
		out = append(out, r.Code)
	}
	for _, x := range e.Items {
		for _, r := range x.Reasons {
			out = append(out, r.Code)
		}
	}
	slices.Sort(out)
	return strings.Join(append([]string{e.Status}, slices.Compact(out)...), " ")
}

// object is one descriptor with its payload. All its texts are ASCII and its numbers are integers, so the
// output of encoding/json with sorted keys is the canonical form.
type object struct {
	text, ref, digest string
	data              []byte
}

func object1(d map[string]any, data []byte) object {
	d["descriptor_profile"] = "aavanam/base/v1"
	text := must(d)
	return object{text: string(text), ref: digest(text), digest: digest(data), data: data}
}

func artifact(r *rand.ChaCha8, payload, size int, serial int64) object {
	data := make([]byte, payload)
	r.Read(data)
	binary.LittleEndian.PutUint64(data, uint64(serial)) // a payload has at least 8 bytes
	d := map[string]any{"kind": "artifact", "artifact_type": "sample/blob/v1",
		"payload": map[string]any{"digest": digest(data), "media_type": "application/octet-stream", "size": payload}}
	if n := size - len(must(d)) - len(`"descriptor_profile":"aavanam/base/v1",`); size > 0 && n > 0 {
		d["artifact_type"] = "sample/blob/v1" + strings.Repeat("x", n)
	}
	return object1(d, data)
}

// request is one call. The harness makes it before the timer starts.
type request struct {
	body     []byte
	refs     []string
	payloads map[string]string // the payload digest of each reference
}

func encode(form string, list []object, missing bool) request {
	out := request{payloads: map[string]string{}}
	texts := []string{}
	payloads := map[string]string{}
	type entry struct {
		Digest string `json:"digest"`
		Size   int    `json:"size"`
	}
	entries, section := []entry{}, []byte{}
	for i, o := range list {
		texts = append(texts, o.text)
		out.refs = append(out.refs, o.ref)
		out.payloads[o.ref] = o.digest
		if missing && i == len(list)-1 {
			continue
		}
		if form == "raw" {
			entries, section = append(entries, entry{o.digest, len(o.data)}), append(section, o.data...)
		} else {
			payloads[o.digest] = base64.StdEncoding.EncodeToString(o.data)
		}
	}
	slices.Sort(out.refs)
	switch form {
	case "put":
		out.body = must(map[string]any{"descriptors": texts, "payloads": payloads})
	case "import":
		out.body = must(map[string]any{"bundle": map[string]any{"format": "aavanam-bundle/v1", "roots": []string{list[0].ref},
			"descriptors": texts, "payloads": payloads}})
	case "raw":
		out.body = append(must(map[string]any{"format": "aavanam-bundle-raw/v1", "roots": []string{list[0].ref},
			"descriptors": texts, "payloads": entries}), '\n')
		out.body = append(out.body, section...)
	}
	return out
}

func (b *bench) send(form string, body []byte) (envelope, time.Duration) {
	start := time.Now()
	var out []byte
	switch form {
	case "raw":
		out = b.store.ImportRaw(b.ctx, bytes.NewReader(body)).JSON()
	default:
		out = b.store.Call(b.ctx, jsontext.S(form), body).JSON()
	}
	elapsed := time.Since(start)
	return parse(out), elapsed
}

// expected gives the result of a case by the contract. A put gives a result for each descriptor, and each
// descriptor that passed its checks has batch_aborted (STS-ENV-5). An import that fails has no items (BUN-IMP-4).
func expected(c cell) string {
	aborted := ""
	if c.Form == "put" && c.Count > 1 {
		aborted = " batch_aborted"
	}
	switch c.Case {
	case "wrong":
		return "failed" + aborted + " field_type" // STS-MAL-3 step 3
	case "missing":
		if c.Form == "put" {
			return "not_found" + aborted + " payload_missing" // STS-MAL-3 step 5
		}
		return "failed bundle_incomplete" // BUN-IMP-2
	case "corrupt":
		return "failed" + aborted + " digest_mismatch" // STS-MAL-3 step 5, BUN-RAW-4 step 3
	case "disorder":
		return "failed payload_form" // IDX-VEC-4
	}
	return "ok"
}

func (b *bench) make(c cell, r *rand.ChaCha8, serial int64) request {
	list := make([]object, c.Count)
	for i := range list {
		list[i] = artifact(r, c.Payload, c.Descriptor, serial*1000+int64(i))
	}
	last := &list[len(list)-1]
	switch c.Case {
	case "wrong":
		*last = object1(map[string]any{"kind": "artifact", "artifact_type": 1,
			"payload": map[string]any{"digest": last.digest, "media_type": "application/octet-stream", "size": len(last.data)}}, last.data)
	case "corrupt":
		last.data = slices.Clone(last.data)
		last.data[len(last.data)-1] ^= 1 // the digest stays
	}
	return encode(c.Form, list, c.Case == "missing")
}

const dimensions = 4096

// snapshot stores a snapshot with one unit for each record and gives its reference and the unit references.
func (b *bench) snapshot(records int) (string, []string, error) {
	put := func(list []object) error {
		for part := range slices.Chunk(list, 500) {
			r := request{}
			texts, payloads := []string{}, map[string]string{}
			for _, o := range part {
				texts = append(texts, o.text)
				if len(o.data) > 0 {
					payloads[o.digest] = base64.StdEncoding.EncodeToString(o.data)
				}
			}
			r.body = must(map[string]any{"descriptors": texts, "payloads": payloads})
			if e, _ := b.send("put", r.body); e.code() != "ok" {
				return errors.New("the snapshot of the vectors: " + e.code())
			}
		}
		return nil
	}
	text := []byte("the text of each unit")
	one := object1(map[string]any{"kind": "artifact", "artifact_type": "sample/document/v1",
		"payload": map[string]any{"digest": digest(text), "media_type": "text/plain", "size": len(text)}}, text)
	set := object1(map[string]any{"kind": "binding-set", "bindings": map[string]string{"text": one.ref}}, nil)
	units, refs := make([]object, records), make([]string, records)
	for i := range units {
		units[i] = object1(map[string]any{"kind": "knowledge-unit", "logical_id": fmt.Sprintf("vector/%06d", i), "binding_set": set.ref}, nil)
		refs[i] = units[i].ref
	}
	for _, list := range [][]object{{one}, {set}, units} {
		if err := put(list); err != nil {
			return "", nil, err
		}
	}
	slices.Sort(refs)
	e := parse(b.store.Call(b.ctx, jsontext.S("create_snapshot"), must(map[string]any{"collection": "vectors", "units": refs})).JSON())
	if e.code() != "ok" {
		return "", nil, errors.New("create_snapshot: " + e.code())
	}
	return e.Items[0].Ref, refs, nil
}

func (b *bench) index(c cell, r *rand.ChaCha8, snapshot string, units []string) request {
	data := make([]byte, len(units)*(32+dimensions))
	r.Read(data)
	at := func(i int) []byte { return data[i*(32+dimensions):][:32] }
	for i, ref := range units {
		key, err := hex.DecodeString(ref[strings.LastIndexByte(ref, ':')+1:])
		if err != nil {
			panic(err)
		}
		copy(at(i), key)
	}
	if c.Case == "disorder" { // the last two keys
		i, j := len(units)-2, len(units)-1
		first := slices.Clone(at(i))
		copy(at(i), at(j))
		copy(at(j), first)
	}
	o := object1(map[string]any{"kind": "retrieval-index", "snapshot": snapshot, "method": "aavanam/supplied-vectors/v1",
		"parameters": map[string]any{"model": map[string]string{"name": "sample-model", "digest": digest([]byte("sample"))},
			"dimensions": dimensions, "element": "int8", "similarity": "dot"},
		"vectors": map[string]any{"digest": digest(data), "media_type": "application/octet-stream", "size": len(data)}}, data)
	return encode(c.Form, []object{o}, false)
}

func cpu() (float64, int64) {
	var u syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &u)
	return float64(u.Utime.Sec+u.Stime.Sec) + float64(u.Utime.Usec+u.Stime.Usec)/1e6, u.Maxrss
}

func (b *bench) run(number int, c cell) (result, error) {
	r := result{cell: c, Failures: map[string]int{}}
	vectors := c.Case == "vectors" || c.Case == "disorder"
	size := c.Count * (c.Payload + max(c.Descriptor, 300))
	if c.Clients*size > b.m.FlightBytes {
		return r, errors.New("the cell has too many bytes in flight")
	}
	b.keep = nil
	b.store = nil
	runtime.GC()
	var err error
	if b.keep, err = b.fresh(); err != nil {
		return r, err
	}
	b.store = ops.New(ops.Writer, b.keep, conformance.Registry())
	b.store.Profiles, _ = kinds.DeclaredProfiles(kinds.IndexProfile)
	var snapshot string
	var units []string
	if vectors {
		if snapshot, units, err = b.snapshot(c.Payload / (32 + dimensions)); err != nil {
			return r, err
		}
	}
	var seed [32]byte
	binary.LittleEndian.PutUint64(seed[:], b.m.Seed)
	binary.LittleEndian.PutUint64(seed[8:], uint64(number))
	next := func(client int) func(int64) request {
		binary.LittleEndian.PutUint64(seed[16:], uint64(client))
		random := rand.NewChaCha8(seed)
		return func(serial int64) request {
			if vectors {
				return b.index(c, random, snapshot, units)
			}
			return b.make(c, random, serial)
		}
	}
	var again request
	if c.Case == "repeat" {
		again = next(c.Clients)(0)
		if e, _ := b.send(c.Form, again.body); e.code() != "ok" {
			return r, errors.New("the first write: " + e.code())
		}
	}
	unchanged := c.Case != "" && c.Case != "vectors"
	before := b.keep.Fingerprint()
	limit := min(b.m.Calls, b.m.CellBytes/size)
	want := expected(c)
	times := make([][]time.Duration, c.Clients)
	var done atomic.Int64
	var mu sync.Mutex
	accepted := map[string]string{}
	fail := func(text string) {
		mu.Lock()
		defer mu.Unlock()
		r.Unexpected++
		r.Failures[text]++
	}
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	cpu0, _ := cpu()
	start := time.Now()
	stop := start.Add(time.Duration(b.m.CellSeconds * float64(time.Second)))
	var group sync.WaitGroup
	for client := range c.Clients {
		source := next(client)
		group.Go(func() {
			for time.Now().Before(stop) {
				n := done.Add(1)
				if n > int64(limit) {
					return
				}
				x := again
				if c.Case != "repeat" {
					x = source(n)
				}
				mu.Lock()
				r.RequestBytes = max(r.RequestBytes, len(x.body))
				mu.Unlock()
				e, d := b.send(c.Form, x.body)
				times[client] = append(times[client], d)
				if got := e.code(); got != want {
					fail("got " + got + ", want " + want)
					continue
				}
				if want != "ok" {
					continue
				}
				got := make([]string, len(e.Items))
				for i, item := range e.Items {
					got[i] = item.Ref
				}
				slices.Sort(got)
				if !slices.Equal(got, x.refs) {
					fail("wrong references")
				}
				mu.Lock()
				for _, ref := range x.refs {
					accepted[ref] = x.payloads[ref]
				}
				mu.Unlock()
			}
		})
	}
	group.Wait()
	r.Seconds = time.Since(start).Seconds()
	cpu1, peak := cpu()
	r.CPUSeconds, r.PeakRSSKiB = cpu1-cpu0, peak
	runtime.ReadMemStats(&m1)
	r.AllocBytes = m1.TotalAlloc - m0.TotalAlloc
	after := b.keep.Fingerprint()
	if (after == before) != (unchanged || len(accepted) == 0) {
		fail("the fingerprint of the store is wrong after the calls")
	}
	// Each accepted object is in the storage with its exact text and payload. The harness makes the digests again.
	stored := b.keep.Session(b.ctx)
	n := 0
	for ref, payload := range accepted {
		if n++; n > 200 {
			break
		}
		_, text, ok := stored.Object(ref)
		data, has := stored.Blob(payload)
		if !ok || !has || digest(text) != ref || digest(data) != payload {
			fail("an accepted object is not in the storage with its exact bytes")
		}
	}
	all := slices.Concat(times...)
	r.Calls, r.Short = len(all), len(all) < limit
	of := measure.Of("", c.Clients, all)
	r.P50, r.P95, r.Max = of.P50, of.P95, of.Max
	for _, d := range all {
		r.TimesMillis = append(r.TimesMillis, measure.Ms(d))
	}
	return r, nil
}

func main() {
	kind := flag.String("storage", "mem", "mem or pg")
	path := flag.String("manifest", "", "the workload file")
	out := flag.String("out", "", "the result file")
	flag.Parse()
	bad, err := run(*kind, *path, *out)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if bad > 0 {
		fmt.Fprintln(os.Stderr, bad, "unexpected results")
		os.Exit(1)
	}
}

func run(kind, path, out string) (int, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	b := &bench{ctx: context.Background()}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&b.m); err != nil {
		return 0, err
	}
	switch kind {
	case "mem":
		b.fresh = func() (storage, error) { return memstore.New(), nil }
	case "pg":
		db, err := pg.Open(b.ctx, os.Getenv("AAVANAM_PG_DSN"))
		if err != nil {
			return 0, err
		}
		defer db.Close()
		b.fresh = func() (storage, error) { return db, db.Truncate(b.ctx) }
	default:
		return 0, errors.New("unknown storage")
	}
	report := struct {
		Storage  string   `json:"storage"`
		Manifest string   `json:"manifest_sha256"`
		Go       string   `json:"go"`
		MaxProcs int      `json:"gomaxprocs"`
		Cells    []result `json:"cells"`
	}{Storage: kind, Manifest: digest(raw), Go: runtime.Version(), MaxProcs: runtime.GOMAXPROCS(0)}
	bad := 0
	for i, c := range b.m.Cells {
		r, err := b.run(i, c)
		if err != nil {
			r.Unexpected++
			r.Failures[err.Error()]++
		}
		bad += r.Unexpected
		report.Cells = append(report.Cells, r)
		fmt.Printf("%-6s %-8s count=%-3d payload=%-8d descriptor=%-5d clients=%-2d calls=%-3d unexpected=%d p50=%.2f p95=%.2f max=%.2f\n",
			c.Form, c.Case, c.Count, c.Payload, c.Descriptor, c.Clients, r.Calls, r.Unexpected, r.P50, r.P95, r.Max)
		for text, n := range r.Failures {
			fmt.Println("  ", n, text)
		}
		if err := os.WriteFile(out, must(report), 0o600); err != nil {
			return bad, err
		}
	}
	return bad, nil
}
