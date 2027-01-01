// Command openloop measures a fixed arrival schedule. The fixture and the
// schedule are frozen in a separate step before the timed run.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/mohanraj00/aavanam/backend/api"
	"github.com/mohanraj00/aavanam/backend/bench/measure"
	"github.com/mohanraj00/aavanam/backend/bench/suite"
	"github.com/mohanraj00/aavanam/backend/bench/synth"
	"github.com/mohanraj00/aavanam/backend/conformance"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/diagnostics"
	"github.com/mohanraj00/aavanam/backend/pg"
)

const (
	format     = "aavanam-open-loop/v1"
	warmScopes = 16
)

type cell struct {
	Rate     int `json:"rate"`
	Attempts int `json:"attempts"`
}

type manifest struct {
	Format         string          `json:"format"`
	FreezeSource   string          `json:"freeze_source"`
	Machine        measure.Machine `json:"machine"`
	GOMAXPROCS     int             `json:"gomaxprocs"`
	Seed           uint64          `json:"seed"`
	Shape          synth.S2Shape   `json:"shape"`
	Fixture        synth.S2Summary `json:"fixture"`
	ExpectedDigest string          `json:"expected_views_sha256"`
	Cells          []cell          `json:"cells"`
	DeadlineMS     int             `json:"deadline_ms"`
	Workers        int             `json:"workers"`
	WarmScopes     int             `json:"warm_scopes"`
	Schedule       []string        `json:"schedule"`
	Network        string          `json:"network"`
	ReadLimit      int             `json:"server_read_limit"`
	// ReuseScopes lets a long run open the scopes again after the last one. Such an open is not a first open.
	ReuseScopes bool `json:"reuse_scopes,omitempty"`
}

var schedule = []string{
	"cold_open", "cold_open", "cold_open", "warm_open",
	"read", "read", "read", "read",
	"search_text", "search_text", "search_text", "search_text",
	"list_items", "list_items", "list_items", "list_items",
	"query_data", "query_data", "publication", "negative",
}

// The failure is in the store dependency. Only the separate fault listener
// uses this storage. A normal read uses the actual storage throughout.
type unavailable struct{}

func (unavailable) Session(context.Context) ops.Session {
	ops.Raise(errors.New("sample dependency unavailable"))
	return nil
}

type workload struct {
	store       *ops.Store
	fixture     *synth.S2Store
	views       []synth.S2View
	warm        []string
	client      *http.Client
	read, fault *httptest.Server
	writer      chan struct{}
	version     int
}

func build(ctx context.Context, m manifest, storage ops.Storage, cacheBytes int64) (*workload, error) {
	store := ops.New(ops.Writer, storage, conformance.Registry())
	if cacheBytes != 0 {
		// The generator reads descriptors, so set the limit before it starts.
		limit := reflect.ValueOf(store).Elem().FieldByName("DescriptorCacheBytes")
		if !limit.CanSet() || !limit.CanInt() {
			return nil, errors.New("the implementation has no limit of the descriptor cache")
		}
		limit.SetInt(cacheBytes)
	}
	fixture, err := synth.BuildS2(ctx, store, m.Shape, m.Seed)
	if err != nil {
		return nil, err
	}
	w := &workload{store: store, fixture: fixture, writer: make(chan struct{}, 1),
		version: m.Shape.BasePublications / m.Shape.Interval}
	for _, scope := range fixture.Scopes {
		w.views = append(w.views, fixture.View(scope, true))
	}
	return w, nil
}

func (w *workload) digest() string {
	b, err := json.Marshal(w.views)
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// observe gives the store an observer whose sink writes JSON lines to a file of the run. The function that it returns
// writes the last lines and the counts.
func (w *workload) observe(output string) (func() error, error) {
	lines, err := os.OpenFile(filepath.Join(output, "diagnostics.jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	buffered := bufio.NewWriter(lines)
	observer := diagnostics.New(diagnostics.JSONLines(buffered), 0)
	w.store.Observer = observer
	return func() error {
		err := observer.Close(context.Background())
		return errors.Join(err, buffered.Flush(), lines.Close(), writeNew(filepath.Join(output, "diagnostics.json"), observer.Snapshot()))
	}, nil
}

func (w *workload) serve(m manifest) {
	faultStore := ops.New(ops.Writer, unavailable{}, conformance.Registry())
	faultStore.Profiles = kinds.Profiles{kinds.LayerProfile: true}
	config := api.Config{Store: func() *ops.Store { return w.store },
		Deadline: time.Duration(m.DeadlineMS) * time.Millisecond, MaxCalls: m.ReadLimit}
	w.read = httptest.NewServer(api.Read(config))
	config.Store = func() *ops.Store { return faultStore }
	w.fault = httptest.NewServer(api.Read(config))
	w.client = &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: m.Workers, MaxConnsPerHost: m.Workers}}
}

func (w *workload) close() {
	w.client.CloseIdleConnections()
	w.read.Close()
	w.fault.Close()
}

type attempt struct {
	Cell          int                      `json:"rate"`
	Index         int                      `json:"index"`
	Operation     string                   `json:"operation"`
	ScheduledMS   float64                  `json:"scheduled_ms"`
	Started       bool                     `json:"started"`
	StartMS       float64                  `json:"start_ms,omitempty"`
	EndMS         float64                  `json:"end_ms,omitempty"`
	LatencyMS     float64                  `json:"latency_ms,omitempty"`
	ServiceMS     float64                  `json:"service_ms,omitempty"`
	Backlog       int64                    `json:"backlog"`
	Outcome       string                   `json:"outcome"`
	Code          string                   `json:"code,omitempty"`
	Detail        string                   `json:"detail,omitempty"`
	Expected      bool                     `json:"expected"`
	RequestBytes  int                      `json:"request_bytes"`
	ResponseBytes int                      `json:"response_bytes"`
	WriterWaitMS  float64                  `json:"writer_queue_ms,omitempty"`
	Stages        []synth.PublicationStage `json:"publication_stages,omitempty"`
}

func (w *workload) call(ctx context.Context, base, op string, data []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/op/"+op, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := w.client.Do(req)
	if err != nil {
		return nil, &measure.TransportError{Kind: "request", Err: err}
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return body, &measure.TransportError{Kind: "body", Err: err}
	}
	if res.StatusCode != http.StatusOK {
		return body, &measure.TransportError{Kind: fmt.Sprintf("http_%d", res.StatusCode), Err: errors.New("HTTP refusal")}
	}
	if len(body) == 0 {
		return body, &measure.TransportError{Kind: "missing_result", Err: errors.New("empty HTTP result")}
	}
	return body, nil
}

func (w *workload) open(ctx context.Context, view synth.S2View) (string, error) {
	req, check := suite.OpenLoopRequest(view, "", "open_context")
	body, err := w.call(ctx, w.read.URL, "open_context", req)
	if err != nil {
		return "", err
	}
	if err = check(body); err != nil {
		return "", err
	}
	e, err := suite.Decode(body)
	return e.Context, err
}

func (w *workload) prepare(ctx context.Context, m manifest) error {
	for _, view := range w.views[1 : 1+m.WarmScopes] {
		id, err := w.open(ctx, view)
		if err != nil {
			return err
		}
		w.warm = append(w.warm, id)
		// Warm each measured path once. These operations are outside the timed schedule.
		for _, op := range []string{"read", "search_text", "query_data", "list_items"} {
			req, check := suite.OpenLoopRequest(view, id, op)
			body, err := w.call(ctx, w.read.URL, op, req)
			if err != nil {
				return err
			}
			if err := check(body); err != nil {
				return fmt.Errorf("warm %s: %w", op, err)
			}
		}
	}
	return nil
}

const absentReference = "sha256:0000000000000000000000000000000000000000000000000000000000000000"

func expectedFailure(body []byte, status, code string) error {
	var e suite.Envelope
	if err := json.Unmarshal(body, &e); err != nil {
		return err
	}
	if e.Status == "failed" && status != "failed" && len(e.Reasons) == 1 {
		got, _ := e.Reasons[0]["code"].(string)
		return &measure.StatusError{Status: e.Status, Code: got} // The store gives no answer about the reference.
	}
	if e.Status != status || len(e.Reasons) != 1 || e.Reasons[0]["code"] != code {
		return fmt.Errorf("incorrect negative outcome: %s", e.Status)
	}
	if code == "unknown_ref" {
		// CRD-READ-2, CRD-READ-3: one refused item has only status and reasons.
		if len(e.Items) != 1 || len(e.Items[0]) != 2 || e.Items[0]["status"] != status {
			return errors.New("incorrect missing read item")
		}
		reasons, ok := e.Items[0]["reasons"].([]any)
		if !ok || len(reasons) != 1 {
			return errors.New("incorrect missing read item reasons")
		}
		reason, ok := reasons[0].(map[string]any)
		if !ok || reason["code"] != code {
			return errors.New("incorrect missing read reason")
		}
		for _, r := range []map[string]any{reason, e.Reasons[0]} {
			refs, ok := r["refs"].([]any)
			if !ok || len(refs) != 1 || refs[0] != absentReference {
				return errors.New("incorrect missing read reference")
			}
		}
	} else if len(e.Items) != 0 {
		return errors.New("dependency failure gave items")
	}
	return nil
}

// wrongResult is a complete answer that failed its check. It stays wrong if the
// deadline of the attempt ends during the check.
type wrongResult struct{ error }

func checked(err error) error {
	var status *measure.StatusError
	if err == nil || errors.As(err, &status) {
		return err
	}
	return wrongResult{err}
}

func classify(a *attempt, ctx context.Context, err error) {
	if err == nil {
		a.Outcome = "ok"
		a.Expected = true
		return
	}
	var status *measure.StatusError
	var transport *measure.TransportError
	var wrong wrongResult
	switch {
	case errors.As(err, &wrong):
		a.Outcome = "incorrect"
		a.Code = "check_failed"
		a.Detail = err.Error()
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
		a.Outcome = "deadline"
	case errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled):
		a.Outcome = "cancelled"
	case errors.As(err, &status):
		a.Code = status.Code
		switch status.Code {
		case "deadline_exceeded":
			a.Outcome = "deadline"
		case "storage_error":
			a.Outcome = "dependency"
		default:
			a.Outcome = "refused"
		}
	case errors.As(err, &transport):
		a.Outcome = "transport"
		a.Code = transport.Kind
		switch {
		case transport.Kind == "missing_result":
			a.Outcome = "missing_result"
		case strings.HasPrefix(transport.Kind, "http_"):
			a.Outcome = "http_refused"
		}
	default:
		a.Outcome = "incorrect"
		a.Code = "check_failed"
		a.Detail = err.Error()
	}
}

func (w *workload) execute(ctx context.Context, a *attempt, scope int) {
	if a.Operation == "publication" {
		wait := time.Now()
		select {
		case w.writer <- struct{}{}:
		case <-ctx.Done():
			a.WriterWaitMS = measure.Ms(time.Since(wait))
			classify(a, ctx, ctx.Err())
			return
		}
		defer func() { <-w.writer }()
		a.WriterWaitMS = measure.Ms(time.Since(wait))
		// A failed publication can be stored. The next one needs the head that the store has.
		if _, err := w.fixture.SettlePublication(ctx, w.store); err != nil {
			classify(a, ctx, err)
			if a.Detail = "settle: " + err.Error(); errors.Is(err, synth.ErrUnknownHead) {
				a.Outcome = "lost_publication"
			} else if ctx.Err() == nil {
				a.Outcome, a.Code = "dependency", "head_not_readable"
			}
			return
		}
		w.version++
		stages, err := w.fixture.PublishNext(ctx, w.store, w.version)
		a.Stages = stages
		for _, stage := range stages {
			a.RequestBytes += stage.RequestBytes
			a.ResponseBytes += stage.ResponseBytes
		}
		if err != nil {
			if len(stages) > 0 {
				last := stages[len(stages)-1]
				if last.Status != "" && last.Status != "ok" {
					err = &measure.StatusError{Status: last.Status, Code: last.Code}
				}
			}
			classify(a, ctx, err)
			return
		}
		// Check that the published head and the new artifact are readable.
		view := w.fixture.View(w.fixture.Scopes[0], false)
		openReq, openCheck := suite.OpenLoopRequest(view, "", "open_context")
		openBody, err := w.call(ctx, w.read.URL, "open_context", openReq)
		a.RequestBytes += len(openReq)
		a.ResponseBytes += len(openBody)
		if err == nil {
			err = checked(openCheck(openBody))
		}
		if err == nil {
			e, _ := suite.Decode(openBody)
			id := e.Context
			req, check := suite.OpenLoopRequest(view, id, "read")
			body, callErr := w.call(ctx, w.read.URL, "read", req)
			a.RequestBytes += len(req)
			a.ResponseBytes += len(body)
			err = callErr
			if err == nil {
				err = checked(check(body))
			}
		}
		classify(a, ctx, err)
		return
	}
	view := w.views[scope]
	warm := scope - 1
	op := a.Operation
	contextID := ""
	if op == "cold_open" || op == "warm_open" {
		op = "open_context"
	} else {
		contextID = w.warm[warm]
	}
	base := w.read.URL
	var req []byte
	var check measure.Check
	if a.Operation == "dependency" {
		base = w.fault.URL
		op = "read"
		req, _ = suite.OpenLoopRequest(view, contextID, op)
		check = func(body []byte) error { return expectedFailure(body, "failed", "storage_error") }
	} else if a.Operation == "missing" {
		op = "read"
		req, _ = json.Marshal(map[string]string{"context": contextID, "ref": absentReference})
		check = func(body []byte) error { return expectedFailure(body, "not_found", "unknown_ref") }
	} else {
		req, check = suite.OpenLoopRequest(view, contextID, op)
	}
	body, err := w.call(ctx, base, op, req)
	a.RequestBytes, a.ResponseBytes = len(req), len(body)
	if err == nil {
		err = checked(check(body))
	}
	classify(a, ctx, err)
	if err == nil {
		switch a.Operation {
		case "dependency":
			a.Outcome = "dependency"
			a.Code = "storage_error"
		case "missing":
			a.Outcome = "missing"
			a.Code = "unknown_ref"
		case "query_data":
			a.Code = "bounds_reached"
		}
	}
}

type resources struct {
	CPUSeconds       float64 `json:"cpu_seconds"`
	PeakRSSBytes     int64   `json:"process_peak_rss_bytes"`
	HeapBytes        uint64  `json:"heap_bytes"`
	AllocatedBytes   uint64  `json:"total_allocated_bytes"`
	MutexWaitSeconds float64 `json:"process_mutex_wait_seconds"`
}

func resourceSnapshot() resources {
	var r syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &r)
	rss := r.Maxrss
	if runtime.GOOS == "linux" {
		rss *= 1024
	}
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	sample := []metrics.Sample{{Name: "/sync/mutex/wait/total:seconds"}}
	metrics.Read(sample)
	return resources{float64(r.Utime.Sec+r.Stime.Sec) + float64(r.Utime.Usec+r.Stime.Usec)/1e6,
		rss, mem.HeapAlloc, mem.TotalAlloc, sample[0].Value.Float64()}
}

type summary struct {
	Count           int            `json:"count"`
	Started         int            `json:"started"`
	Expected        int            `json:"expected"`
	VerifiedSuccess int            `json:"verified_success"`
	Outcomes        map[string]int `json:"outcomes"`
	P50             *float64       `json:"p50_ms"`
	P95             *float64       `json:"p95_ms"`
	P99             *float64       `json:"p99_ms"`
	SuccessP50      *float64       `json:"verified_success_p50_ms"`
	SuccessP99      *float64       `json:"verified_success_p99_ms"`
	SuccessP95      *float64       `json:"verified_success_p95_ms"`
	BytesIn         int            `json:"request_bytes"`
	BytesOut        int            `json:"response_bytes"`
	MaxBacklog      int64          `json:"max_backlog"`
	WriterQueueMS   float64        `json:"writer_queue_ms"`
}

func summarize(rows []attempt) summary {
	s := summary{Count: len(rows), Outcomes: map[string]int{}}
	var latency, success []float64
	for _, a := range rows {
		s.Outcomes[a.Outcome]++
		s.MaxBacklog = max(s.MaxBacklog, a.Backlog)
		if a.Expected {
			s.Expected++
		}
		if a.Started {
			s.Started++
			latency = append(latency, a.LatencyMS)
		}
		if a.Outcome == "ok" && a.Expected {
			s.VerifiedSuccess++
			success = append(success, a.LatencyMS)
		}
		s.BytesIn += a.RequestBytes
		s.BytesOut += a.ResponseBytes
		s.WriterQueueMS += a.WriterWaitMS
	}
	percentile := func(v []float64, p float64) *float64 {
		if len(v) == 0 {
			return nil
		}
		t := make([]time.Duration, len(v))
		for i, d := range v {
			t[i] = time.Duration(d * float64(time.Millisecond))
		}
		slices.Sort(t)
		value := measure.Ms(measure.Percentile(t, p))
		return &value
	}
	s.P50 = percentile(latency, .5)
	s.P95 = percentile(latency, .95)
	s.P99 = percentile(latency, .99)
	s.SuccessP50 = percentile(success, .5)
	s.SuccessP95 = percentile(success, .95)
	s.SuccessP99 = percentile(success, .99)
	return s
}

type cellResult struct {
	Started           time.Time          `json:"started"` // the planned times of the attempts count from here
	Cell              cell               `json:"cell"`
	ElapsedSeconds    float64            `json:"elapsed_seconds"`
	RateWindowSeconds float64            `json:"rate_window_seconds"`
	VerifiedRate      float64            `json:"verified_rate"`
	AchievedRate      float64            `json:"achieved_rate"`
	Summary           summary            `json:"summary"`
	Operations        map[string]summary `json:"operations"`
	Before, After     resources
}

func runCell(ctx context.Context, w *workload, m manifest, c cell, cold *int, encoder *json.Encoder) (cellResult, error) {
	result := cellResult{Cell: c, Operations: map[string]summary{}, Before: resourceSnapshot()}
	rows := make([]attempt, c.Attempts)
	slots := make(chan struct{}, m.Workers)
	var active atomic.Int64
	var group sync.WaitGroup
	var logMu sync.Mutex
	var logErr error
	record := func(a attempt) {
		logMu.Lock()
		defer logMu.Unlock()
		if err := encoder.Encode(a); err != nil && logErr == nil {
			logErr = err
		}
		if m.ReuseScopes {
			a.Stages, a.Detail = nil, "" // The event has them. A long run must not keep them in memory.
		}
		rows[a.Index] = a
	}
	start := time.Now()
	result.Started = start.UTC()
	for i := range c.Attempts {
		due := time.Duration(int64(i) * int64(time.Second) / int64(c.Rate))
		op := m.Schedule[i%len(m.Schedule)]
		if op == "negative" {
			if (i/len(m.Schedule))%2 == 0 {
				op = "dependency"
			} else {
				op = "missing"
			}
		}
		scope := 1 + i%m.WarmScopes
		if op == "cold_open" {
			scope = *cold
			if *cold = *cold + 1; m.ReuseScopes && *cold == len(w.views) {
				*cold = 1 + m.WarmScopes
			}
		}
		a := attempt{Cell: c.Rate, Index: i, Operation: op, ScheduledMS: measure.Ms(due)}
		if remaining := time.Until(start.Add(due)); remaining > 0 && ctx.Err() == nil {
			timer := time.NewTimer(remaining)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
			}
		}
		a.Backlog = active.Load()
		if ctx.Err() != nil {
			a.Outcome = "aborted"
			record(a)
			continue
		}
		select {
		case slots <- struct{}{}:
			active.Add(1)
		default:
			a.Outcome = "backlog_drop"
			record(a)
			continue
		}
		group.Add(1)
		go func() {
			defer group.Done()
			defer func() { active.Add(-1); <-slots }()
			began := time.Now()
			a.Started = true
			a.StartMS = measure.Ms(began.Sub(start))
			callCtx, cancel := context.WithDeadline(ctx, start.Add(due).Add(time.Duration(m.DeadlineMS)*time.Millisecond))
			defer cancel()
			w.execute(callCtx, &a, scope)
			end := time.Now()
			a.EndMS = measure.Ms(end.Sub(start))
			a.ServiceMS = measure.Ms(end.Sub(began))
			a.LatencyMS = measure.Ms(end.Sub(start.Add(due)))
			record(a)
		}()
	}
	group.Wait()
	result.ElapsedSeconds = time.Since(start).Seconds()
	result.RateWindowSeconds = max(result.ElapsedSeconds, float64(c.Attempts)/float64(c.Rate))
	result.After = resourceSnapshot()
	result.Summary = summarize(rows)
	result.AchievedRate = float64(result.Summary.Started) / result.RateWindowSeconds
	result.VerifiedRate = float64(result.Summary.VerifiedSuccess) / result.RateWindowSeconds
	perOp := map[string][]attempt{}
	for _, a := range rows {
		perOp[a.Operation] = append(perOp[a.Operation], a)
	}
	for op, list := range perOp {
		result.Operations[op] = summarize(list)
	}
	return result, logErr
}

func writeNew(path string, value any) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	e := json.NewEncoder(f)
	e.SetIndent("", "  ")
	return e.Encode(value)
}

func run(ctx context.Context) (runErr error) {
	mode := flag.String("mode", "run", "freeze or run")
	manifestPath := flag.String("manifest", "", "path of the frozen workload JSON")
	output := flag.String("out", "", "new directory for a run and its raw events")
	source := flag.String("source", "", "exact source commit of the implementation")
	scopes := flag.Int("scopes", 1000, "scope count for freeze")
	smoke := flag.Bool("smoke", false, "freeze a short development schedule")
	cells := flag.String("cells", "", "freeze this schedule, for example 1:220,10:1100 (rate:attempts)")
	reuse := flag.Bool("reuse-scopes", false, "freeze a long schedule that opens the scopes again")
	storage := flag.String("storage", "mem", "mem or pg. pg uses AAVANAM_PG_DSN and an empty database")
	cacheBytes := flag.Int64("descriptor-cache-bytes", 0, "limit of the descriptor cache, for an implementation that has one")
	observe := flag.Bool("observe", false, "give the store a diagnostic observer that writes diagnostics.jsonl (#347)")
	flag.Parse()
	commit, commitErr := hex.DecodeString(*source)
	if *manifestPath == "" || commitErr != nil || len(commit) != 20 {
		return errors.New("manifest and full source commit SHA are required")
	}
	if *mode == "freeze" {
		m := manifest{Format: format, FreezeSource: *source, Machine: measure.Describe(), GOMAXPROCS: runtime.GOMAXPROCS(0), Seed: 1, Shape: synth.S2Shape{Overlays: *scopes, BaseUnits: 100, OverlayUnits: 3, BasePublications: 1, Interval: 1},
			Cells: []cell{{1, 220}, {10, 1100}, {30, 1100}, {70, 1100}, {100, 1100}}, DeadlineMS: 3000, Workers: 64, WarmScopes: warmScopes,
			Schedule: schedule, Network: "HTTP loopback; keep-alive; in-process gated publication", ReadLimit: 64}
		if *smoke {
			m.Cells = []cell{{1, 2}, {10, 40}, {30, 40}, {70, 40}, {100, 40}}
		}
		m.ReuseScopes = *reuse
		if *cells != "" {
			m.Cells = nil
			for _, text := range strings.Split(*cells, ",") {
				var c cell
				if _, err := fmt.Sscanf(text, "%d:%d", &c.Rate, &c.Attempts); err != nil {
					return fmt.Errorf("invalid cell %q", text)
				}
				m.Cells = append(m.Cells, c)
			}
		}
		if err := validate(m); err != nil {
			return err
		}
		w, err := build(ctx, m, memstore.New(), 0)
		if err != nil {
			return err
		}
		m.Fixture = w.fixture.Summary()
		m.ExpectedDigest = w.digest()
		if err := writeNew(*manifestPath, m); err != nil {
			return err
		}
		fmt.Printf("frozen %s, fixture %s, expected %s\n", *manifestPath, m.Fixture.Digest, m.ExpectedDigest)
		return nil
	}
	if *mode != "run" || *output == "" {
		return errors.New("run requires out")
	}
	body, err := os.ReadFile(*manifestPath)
	if err != nil {
		return err
	}
	var m manifest
	if err := json.Unmarshal(body, &m); err != nil {
		return err
	}
	if err := validate(m); err != nil {
		return err
	}
	if err := os.Mkdir(*output, 0700); err != nil {
		return err
	}
	defer func() {
		finish := map[string]any{"finished": time.Now().UTC(), "complete": runErr == nil}
		if runErr != nil {
			finish["error"] = runErr.Error()
		}
		if err := writeNew(filepath.Join(*output, "finish.json"), finish); err != nil && runErr == nil {
			runErr = err
		}
	}()
	meta := map[string]any{"format": format, "source": *source, "manifest_sha256": fmt.Sprintf("%x", sha256.Sum256(body)),
		"machine": measure.Describe(), "started": time.Now().UTC(), "storage": *storage, "descriptor_cache_bytes": *cacheBytes, "observer": *observe, "gomaxprocs": runtime.GOMAXPROCS(0)}
	if info, ok := debug.ReadBuildInfo(); ok {
		meta["build"] = info.String()
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	binary, err := os.ReadFile(executable)
	if err != nil {
		return err
	}
	meta["binary_sha256"] = fmt.Sprintf("%x", sha256.Sum256(binary))
	if err := writeNew(filepath.Join(*output, "run.json"), meta); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(*output, "manifest.json"), body, 0600); err != nil {
		return err
	}
	events, err := os.OpenFile(filepath.Join(*output, "attempts.jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer events.Close()
	if m.Machine != measure.Describe() || m.GOMAXPROCS != runtime.GOMAXPROCS(0) {
		return errors.New("machine or Go runtime differs from the frozen workload")
	}
	backing, closeStorage, err := openStorage(ctx, *storage)
	if err != nil {
		return err
	}
	defer closeStorage()
	w, err := build(ctx, m, backing, *cacheBytes)
	if err != nil {
		return err
	}
	stopSamples, err := sampleResources(filepath.Join(*output, "resources.jsonl"))
	if err != nil {
		return err
	}
	defer stopSamples()
	if w.fixture.Summary() != m.Fixture || w.digest() != m.ExpectedDigest {
		return errors.New("fixture differs from frozen manifest")
	}
	if *observe {
		finish, err := w.observe(*output)
		if err != nil {
			return err
		}
		defer func() {
			if err := finish(); err != nil && runErr == nil {
				runErr = err
			}
		}()
	}
	w.serve(m)
	defer w.close()
	if err := w.prepare(ctx, m); err != nil {
		return err
	}
	cold := 1 + m.WarmScopes
	enc := json.NewEncoder(events)
	failed := false
	for _, c := range m.Cells {
		fmt.Printf("rate %d: start %s\n", c.Rate, time.Now().UTC().Format(time.RFC3339Nano))
		r, err := runCell(ctx, w, m, c, &cold, enc)
		if err != nil {
			return err
		}
		if err := writeNew(filepath.Join(*output, fmt.Sprintf("rate-%d.json", c.Rate)), r); err != nil {
			return err
		}
		fmt.Printf("rate %d: started %d/%d, verified %d, expected %d, elapsed %.3fs\n", c.Rate, r.Summary.Started, c.Attempts, r.Summary.VerifiedSuccess, r.Summary.Expected, r.ElapsedSeconds)
		failed = failed || r.Summary.Expected != c.Attempts
		if err := events.Sync(); err != nil {
			return err
		}
	}
	if failed {
		return errors.New("one or more attempts did not give the expected result")
	}
	return nil
}

// openStorage gives the storage of a run and the function that closes it.
func openStorage(ctx context.Context, name string) (ops.Storage, func(), error) {
	switch name {
	case "mem":
		return memstore.New(), func() {}, nil
	case "pg":
		store, err := pg.Open(ctx, os.Getenv("AAVANAM_PG_DSN"))
		if err != nil {
			return nil, nil, err
		}
		return store, store.Close, nil
	}
	return nil, nil, fmt.Errorf("unknown storage %q", name)
}

// sampleResources writes the resources of the process each 10 seconds, so a
// long run shows a growth of the memory.
func sampleResources(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		defer f.Close()
		tick := time.NewTicker(10 * time.Second)
		defer tick.Stop()
		enc := json.NewEncoder(f)
		for {
			_ = enc.Encode(struct {
				Time       time.Time `json:"time"`
				Goroutines int       `json:"goroutines"`
				resources
			}{time.Now().UTC(), runtime.NumGoroutine(), resourceSnapshot()})
			select {
			case <-tick.C:
			case <-stop:
				return
			}
		}
	}()
	return func() { close(stop); <-done }, nil
}

func validate(m manifest) error {
	if m.Format != format || !slices.Equal(m.Schedule, schedule) || m.WarmScopes < 1 || m.DeadlineMS < 1 || m.Workers < 1 || m.ReadLimit < 1 {
		return errors.New("invalid frozen workload")
	}
	cold := 0
	last := 0
	for _, c := range m.Cells {
		if c.Rate <= last || c.Attempts < 1 {
			return errors.New("invalid rate cell")
		}
		last = c.Rate
		for i := range c.Attempts {
			if m.Schedule[i%len(m.Schedule)] == "cold_open" {
				cold++
			}
		}
	}
	if m.ReuseScopes {
		cold = 1
	}
	if 1+m.WarmScopes+cold > m.Shape.Overlays {
		return errors.New("not enough distinct cold scopes")
	}
	return m.Shape.Validate()
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
