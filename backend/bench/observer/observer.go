// Package observer measures the time that the diagnostic observer adds to a call (#347). It uses the store S0 of the
// budget bench, one client, and three stores over one storage: `off` and `control` have no observer, and `on` has an
// observer whose sink writes JSON lines to a file. Each step calls the three stores one time with the same request,
// in a random order of a fixed seed. Thus the three samples have the same load of the machine. The difference of
// `control` and `off` is the noise of the measure.
//
// This package is exported only for the use of the module reference of this project. It is experimental,
// and the Go promise of a v1 tag does not apply to it (docs/COMPATIBILITY.md).
package observer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mohanraj00/aavanam/backend/api"
	"github.com/mohanraj00/aavanam/backend/bench/measure"
	"github.com/mohanraj00/aavanam/backend/bench/suite"
	"github.com/mohanraj00/aavanam/backend/bench/synth"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/diagnostics"
)

// Seed is the seed of the store and of the order of the calls.
const Seed = 1

const (
	target = 1.05 // the largest ratio of the p95 of `on` to the p95 of `off`
	warm   = 20   // the steps of each operation before the measured steps
)

var arms = []string{"off", "control", "on"}

// result has the samples of one operation in one round.
type result struct {
	Operation string             `json:"operation"`
	Round     int                `json:"round"`
	Calls     int                `json:"calls"`      // of each store
	Errors    map[string]int     `json:"unexpected"` // the results that are not the expected result
	P50       map[string]float64 `json:"p50_us"`
	P95       map[string]float64 `json:"p95_us"`
	P99       map[string]float64 `json:"p99_us"`
	Control   float64            `json:"p95_control_ratio"`
	Overhead  float64            `json:"p95_observer_ratio"`
	Met       bool               `json:"met"`
}

type report struct {
	Machine  measure.Machine      `json:"machine"`
	Storage  string               `json:"storage"`
	Fixture  synth.Summary        `json:"fixture"`
	Target   float64              `json:"target"`
	Results  []result             `json:"results"`
	Observer diagnostics.Snapshot `json:"observer"`
	Attempts uint64               `json:"expected_attempts"` // of the store `on`, in each layer
}

type step struct {
	name, operation string
	calls           int
	body            func(i int, context string) []byte
	status, code    string
}

func marshal(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// steps returns the requests of the workload. Their order and their bytes come from the fixture only.
func steps(s *synth.Store, calls int) []step {
	request := func(fields map[string]any) func(int, string) []byte {
		return func(_ int, id string) []byte {
			fields["context"] = id
			return marshal(fields)
		}
	}
	root := s.Heads[0]
	few := max(calls/10, 1)
	return []step{
		{"open_context", "open_context", calls, func(int, string) []byte { return marshal(map[string]any{"roots": []string{root}}) }, "ok", ""},
		{"read_row", "read", calls, func(i int, id string) []byte {
			return marshal(map[string]any{"context": id, "ref": s.Table,
				"selector": map[string]any{"selector_profile": "aavanam/row/v1", "index": (i * 7919) % s.Shape.TableRows}})
		}, "ok", ""},
		{"read_64KiB", "read", calls, func(i int, id string) []byte {
			return marshal(map[string]any{"context": id, "ref": s.Wide[i%len(s.Wide)]})
		}, "ok", ""},
		{"read_refused", "read", calls, request(map[string]any{"ref": "sha256:" + strings.Repeat("0", 64)}), "not_found", "unknown_ref"},
		{"read_many", "read_many", calls, request(map[string]any{"refs": s.Wide[:10]}), "ok", ""},
		{"list_items", "list_items", calls, request(map[string]any{"kinds": []string{"data-resource"}}), "ok", ""},
		{"search_text", "search_text", calls, request(map[string]any{"query": synth.Query}), "ok", ""},
		{"query_data", "query_data", calls, request(map[string]any{"resources": []string{s.Table}, "where": map[string]any{"group": synth.Group}}), "ok", ""},
		{"export", "export", few, request(map[string]any{"roots": []string{root}}), "ok", ""},
	}
}

// expected tells if a body has the expected status and reason.
func expected(body []byte, s step) bool {
	var e struct {
		Status  string                  `json:"status"`
		Reasons []struct{ Code string } `json:"reasons"`
	}
	return json.Unmarshal(body, &e) == nil && e.Status == s.status && (s.code == "" || (len(e.Reasons) == 1 && e.Reasons[0].Code == s.code))
}

// lane is one of the three stores, with its caller and its read context.
type lane struct {
	store *ops.Store
	call  suite.Caller
	id    string
}

func measureAll(lanes map[string]*lane, s *synth.Store, calls, rounds int, rep *report) error {
	for _, name := range arms {
		opened, err := suite.Do(lanes[name].call, "open_context", map[string]any{"roots": []string{s.Heads[0]}})
		if err != nil {
			return err
		}
		lanes[name].id = opened.Context
	}
	rep.Attempts++
	rng := rand.New(rand.NewPCG(Seed, Seed))
	for round := 1; round <= rounds; round++ {
		for _, st := range steps(s, calls) {
			samples := map[string][]time.Duration{}
			r := result{Operation: st.name, Round: round, Calls: st.calls, Errors: map[string]int{"off": 0, "control": 0, "on": 0},
				P50: map[string]float64{}, P95: map[string]float64{}, P99: map[string]float64{}}
			for i := -warm; i < st.calls; i++ {
				for _, n := range rng.Perm(len(arms)) {
					l := lanes[arms[n]]
					body := st.body(max(i, 0), l.id)
					start := time.Now()
					out, err := l.call(st.operation, body)
					elapsed := time.Since(start)
					if err != nil || !expected(out, st) {
						r.Errors[arms[n]]++
					}
					if i >= 0 {
						samples[arms[n]] = append(samples[arms[n]], elapsed)
					}
				}
				rep.Attempts++
			}
			for _, name := range arms {
				slices.Sort(samples[name])
				us := func(q float64) float64 {
					return float64(measure.Percentile(samples[name], q).Nanoseconds()) / 1000
				}
				r.P50[name], r.P95[name], r.P99[name] = us(0.5), us(0.95), us(0.99)
			}
			r.Control, r.Overhead = r.P95["control"]/r.P95["off"], r.P95["on"]/r.P95["off"]
			r.Met = r.Overhead <= target
			rep.Results = append(rep.Results, r)
			fmt.Printf("%d | %-12s | %5d | %v | %9.1f / %9.1f / %9.1f | %9.1f / %9.1f / %9.1f | %.3f | %.3f | %v\n", round, st.name, st.calls,
				r.Errors, r.P50["off"], r.P95["off"], r.P99["off"], r.P50["on"], r.P95["on"], r.P99["on"], r.Control, r.Overhead, r.Met)
		}
	}
	return nil
}

// overHTTP returns a caller that sends each request to a read handler of the store on the loopback address.
func overHTTP(store *ops.Store) (suite.Caller, func()) {
	server := httptest.NewServer(api.Read(api.Config{Store: func() *ops.Store { return store }, Deadline: time.Minute}))
	return func(operation string, request []byte) ([]byte, error) {
		response, err := server.Client().Post(server.URL+"/v1/op/"+operation, "application/json", bytes.NewReader(request))
		if err != nil {
			return nil, err
		}
		defer response.Body.Close()
		return io.ReadAll(response.Body)
	}, server.Close
}

// Direct returns a caller of a store in this process.
func Direct(ctx context.Context, store *ops.Store) suite.Caller {
	return func(operation string, request []byte) ([]byte, error) {
		return store.Call(ctx, jsontext.S(operation), request).JSON(), nil
	}
}

// Stores gives the storage of a run. It returns a function that makes a store over the storage, and a function that
// closes the storage. dir is a directory for its files.
type Stores func(ctx context.Context, dir string) (built *synth.Store, fresh func() *ops.Store, done func(), err error)

// Main runs the bench and writes the result. network tells to call each store through its read handler on the
// loopback address.
func Main(storage string, network bool, open Stores) {
	if err := run(storage, network, open); err != nil {
		fmt.Fprintln(os.Stderr, "observer:", err)
		os.Exit(1)
	}
}

func run(storage string, network bool, open Stores) error {
	calls := flag.Int("calls", 2000, "the calls of each operation and of each store in one round. An export has a tenth of them")
	rounds := flag.Int("rounds", 3, "the number of rounds")
	dir := flag.String("out", "", "a new directory for the result and for the JSON lines")
	if !flag.Parsed() {
		flag.Parse()
	}
	if *dir == "" || *calls < 1 || *rounds < 1 {
		return errors.New("-out is required, and -calls and -rounds are 1 or more")
	}
	if err := os.Mkdir(*dir, 0o700); err != nil {
		return err
	}
	ctx := context.Background()
	built, fresh, done, err := open(ctx, *dir)
	if err != nil {
		return err
	}
	defer done()

	lines, err := os.Create(filepath.Join(*dir, "diagnostics.jsonl"))
	if err != nil {
		return err
	}
	defer lines.Close()
	buffered := bufio.NewWriter(lines)
	observer := diagnostics.New(diagnostics.JSONLines(buffered), 0)
	lanes := map[string]*lane{}
	for _, name := range arms {
		l := &lane{store: fresh()}
		if name == "on" {
			l.store.Observer = observer
		}
		l.call = Direct(ctx, l.store)
		if network {
			call, done := overHTTP(l.store)
			defer done()
			l.call = call
		}
		lanes[name] = l
	}
	rep := &report{Machine: measure.Describe(), Storage: storage, Fixture: built.Summary(), Target: target}
	fmt.Println("round | operation | calls | unexpected | off p50 / p95 / p99 us | on p50 / p95 / p99 us | control ratio | observer ratio | met")
	if err := measureAll(lanes, built, *calls, *rounds, rep); err != nil {
		return err
	}
	if err := observer.Close(ctx); err != nil {
		return err
	}
	if err := buffered.Flush(); err != nil {
		return err
	}
	rep.Observer = observer.Snapshot()
	out, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	fmt.Printf("expected attempts in each layer %d, delivered %d, dropped %d, failed %d\n", rep.Attempts, rep.Observer.Delivered,
		rep.Observer.Dropped, rep.Observer.Failed)
	return os.WriteFile(filepath.Join(*dir, "result.json"), append(out, '\n'), 0o600)
}
