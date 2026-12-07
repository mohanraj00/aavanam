package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mohanraj00/aavanam/backend/api"
	"github.com/mohanraj00/aavanam/backend/bench/suite"
	"github.com/mohanraj00/aavanam/backend/bench/synth"
	"github.com/mohanraj00/aavanam/backend/conformance"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

func TestS2CheckFlag(t *testing.T) {
	if _, err := parse([]string{"-shape", "S2", "-check"}); err == nil || err.Error() != "S2 has no time targets, so -check is not permitted with S2" {
		t.Fatalf("expected the S2 -check error, got %v", err)
	}
	if _, err := parse([]string{"-shape", "S2"}); err != nil {
		t.Fatalf("expected S2 without -check to parse, got %v", err)
	}
}

func TestS2Measures(t *testing.T) {
	o, err := parse([]string{"-shape", "S2", "-overlays", "10", "-base-publications", "20",
		"-client-steps", "1,16", "-calls", "5", "-max-time", "1ns"})
	if err != nil {
		t.Fatal(err)
	}
	store := ops.New(ops.Writer, memstore.New(), conformance.Registry())
	ctx := context.Background()
	built, err := synth.BuildS2(ctx, store, o.s2, o.seed)
	if err != nil {
		t.Fatal(err)
	}
	call := httpCaller(handlerClient(api.Read(api.Config{Store: func() *ops.Store { return store }})), "http://bench/v1/op/")
	results, err := suite.S2Reads(call, storeCaller(store), built, o.calls, o.steps, o.limit)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 16 {
		t.Fatalf("got %d read measures, want 16", len(results))
	}
	for _, m := range results {
		if m.Failed != 0 || m.Target != 0 {
			t.Fatalf("unexpected measure: %+v", m)
		}
		want := max(m.Clients, 5)
		if m.Count != want {
			t.Fatalf("%s with %d clients made %d calls, want %d", m.Name, m.Clients, m.Count, want)
		}
	}
	scope := built.Scopes[0]
	if err := built.PublishOverlay(ctx, store); err != nil {
		t.Fatal(err)
	}
	if got := built.Scopes[0]; got.Head == scope.Head || got.Layer == scope.Layer {
		t.Fatal("the measured publication did not make a new head and layer")
	}
	export, err := suite.S2Export(storeCaller(store), built.View(built.Scopes[0], true))
	if err != nil || export.Count != 1 {
		t.Fatalf("filtered export: %+v, %v", export, err)
	}
	raw, err := json.Marshal(results[0])
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if err := json.Unmarshal(raw, &result); err != nil || result["failed"] != float64(0) {
		t.Fatalf("result does not give zero failed calls: %s", raw)
	}
}

func TestS2ReadFailures(t *testing.T) {
	ctx := context.Background()
	store := ops.New(ops.Writer, memstore.New(), conformance.Registry())
	shape := synth.S2
	shape.Overlays, shape.BasePublications = 2, 20
	built, err := synth.BuildS2(ctx, store, shape, 9)
	if err != nil {
		t.Fatal(err)
	}
	direct := storeCaller(store)
	handler := api.Read(api.Config{Store: func() *ops.Store { return store }})
	client := handlerClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/op/search_text":
			http.Error(w, "sample error", http.StatusServiceUnavailable)
		case "/v1/op/read":
			fmt.Fprint(w, `{"status":"failed","reasons":[{"code":"deadline_exceeded"}],"items":[]}`)
		default:
			handler.ServeHTTP(w, r)
		}
	}))
	read := httpCaller(client, "http://bench/v1/op/")
	// Simulate a response that breaks before the client reads the full body.
	readWithFault := func(op string, request []byte) ([]byte, error) {
		if op == "query_data" {
			return nil, transportFault("body", io.ErrUnexpectedEOF)
		}
		return read(op, request)
	}
	results, err := suite.S2Reads(readWithFault, direct, built, 1, []int{16}, time.Nanosecond)
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{"", "transport http_503", "transport body", "failed deadline_exceeded"}
	for i, m := range results {
		key := keys[i%len(keys)]
		failed := 0
		if key != "" {
			failed = 16
		}
		if m.Count != 16 || m.Failed != failed || m.FailureCounts[key] != failed {
			t.Fatalf("wrong count for %s: %+v", key, m)
		}
	}
	wrong := func(op string, request []byte) ([]byte, error) {
		if op == "search_text" {
			return []byte(`{"status":"ok","items":[]}`), nil
		}
		return direct(op, request)
	}
	if _, err := suite.S2Reads(wrong, direct, built, 1, []int{1}, 0); err == nil {
		t.Fatal("a wrong search result did not stop the measure")
	}
}

func storeCaller(store *ops.Store) suite.Caller {
	return func(op string, request []byte) ([]byte, error) {
		return store.Call(context.Background(), jsontext.S(op), request).JSON(), nil
	}
}

// handlerClient sends HTTP requests to a handler without a listening socket.
func handlerClient(h http.Handler) *http.Client {
	return &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Result(), nil
	})}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
