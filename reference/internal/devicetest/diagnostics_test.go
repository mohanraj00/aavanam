package devicetest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mohanraj00/aavanam/backend/api"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/diagnostics"
)

// marker is in each value that a diagnostic sink must not get: a payload, a query, a context identity, an
// operation name, a collection and a storage message.
const marker = "zqmarker"

// faulty is a storage whose next session fails, or waits for the end of the context of its call.
type faulty struct {
	ops.Storage
	fault, wait bool
}

func (s *faulty) Session(ctx context.Context) ops.Session {
	if s.fault {
		ops.Raise(errors.New("the disk of " + marker + " does not answer"))
	}
	session := s.Storage.Session(ctx)
	if s.wait {
		<-ctx.Done()
		session.HasDeferred(digest(nil)) // a database gives its own error for a context that ended
		ops.Raise(ctx.Err())             // the storage in memory gives none
	}
	return session
}

// diagnosed runs one list of calls on a store. It returns the envelopes. Each call has an expected event of
// expectedEvents, in the same order.
func diagnosed(t *testing.T, store *ops.Store, bundle json.RawMessage, root, artifact, unit string) []envelope.Envelope {
	t.Helper()
	storage := &faulty{Storage: store.Storage}
	store.Storage = storage
	defer func() { store.Storage = storage.Storage }()
	var out []envelope.Envelope
	do := func(ctx context.Context, operation string, request any) envelope.Envelope {
		result := store.Call(ctx, jsontext.S(operation), jsonBytes(t, request))
		out = append(out, result)
		return result
	}
	ctx := t.Context()
	do(ctx, "import", fields{"bundle": bundle})
	id := do(ctx, "open_context", fields{"roots": []string{root}}).Context.Str // one item for each root
	export := fields{"context": id, "roots": []string{root}}
	do(ctx, "list_items", fields{"context": id})
	do(ctx, "read", fields{"context": id, "ref": artifact})
	do(ctx, "read_many", fields{"context": id, "refs": []string{artifact, digest([]byte("absent"))}})
	do(ctx, "search_text", fields{"context": id, "query": marker})
	do(ctx, "export", export)
	do(ctx, "create_snapshot", fields{"collection": catalog, marker: 1}) // PUB-SNP-1: unknown_field

	do(ctx, "read", fields{"context": id, "ref": digest([]byte("absent"))})
	do(ctx, "read", fields{"context": marker, "ref": artifact})
	do(ctx, "export", fields{"context": marker, "roots": []string{root}})
	do(ctx, marker, fields{})

	storage.fault = true
	do(ctx, "export", export)
	storage.fault, storage.wait = false, true
	short, stop := context.WithTimeout(ctx, 10*time.Millisecond)
	do(short, "export", export)
	stop()
	ended, cancel := context.WithCancel(ctx)
	time.AfterFunc(10*time.Millisecond, cancel)
	do(ended, "export", export)
	storage.wait = false

	// A damaged descriptor: the bytes do not agree with the reference.
	storage.Storage.Session(ctx).Update(func(tx ops.Tx) {
		kind, text, _ := tx.Object(unit)
		targets := tx.Targets(unit)
		tx.DeleteObjects([]string{unit})
		tx.PutObject(ops.Object{Ref: unit, Kind: kind, Text: append(text, ' '), Targets: targets})
	})
	store.Forget([]string{unit})
	do(ctx, "read", fields{"context": id, "ref": unit})
	do(ctx, "close_context", fields{"context": id})
	return out
}

// expectedEvents has the operation, the stage, the result, the code, the items and the items that are not ok. The
// device store refuses a write before it reads the request (BUN-IMP-6), so its code of create_snapshot is different.
func expectedEvents(createSnapshot string) []string {
	return []string{
		"import import ok  le_10 0",
		"open_context open ok  le_1 0",
		"list_items list ok  le_10 0",
		"read read ok  le_1 0",
		"read_many read_many partial items_not_ok le_10 le_1",
		"search_text search ok  le_1 0",
		"export export ok  le_10 0",
		"create_snapshot publication refused " + createSnapshot,
		"read read refused unknown_ref le_1 le_1",
		"read read refused context_expired 0 0", // CTX-LIF-5
		"export export refused context_expired 0 0",
		"other other refused unsupported_operation  ",
		"export export failed storage_error 0 0",
		"export export timed_out deadline_exceeded 0 0",
		"export export cancelled cancelled 0 0",
		"read read refused descriptor_mismatch le_1 le_1",
		"close_context open ok  0 0",
	}
}

func lineOf(e diagnostics.Event) string {
	return fmt.Sprintf("%s %s %s %s %s %s", e.Operation, e.Stage, e.Result, e.Code, e.Items, e.ItemsNotOK)
}

// recorded is a sink that keeps each event and its JSON line.
type recorded struct {
	events []diagnostics.Event
	lines  bytes.Buffer
}

func (r *recorded) sink(event diagnostics.Event) error {
	r.events = append(r.events, event)
	return diagnostics.JSONLines(&r.lines)(event)
}

func closeObserver(t *testing.T, o *diagnostics.Observer) diagnostics.Snapshot {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := o.Close(ctx); err != nil {
		t.Fatal(err)
	}
	return o.Snapshot()
}

func noMarker(t *testing.T, what, text string) {
	t.Helper()
	for _, prohibited := range []string{marker, "sha256:", "ctx", "http:", "disk", catalog} {
		if strings.Contains(text, prohibited) {
			t.Errorf("%s has the prohibited text %q:\n%s", what, prohibited, text)
		}
	}
}

// The same calls give the same operation names, stages, results, codes and counts on the backend and on the device
// store. The expected events come from the schema (docs/design/diagnostics.md) and from the clauses of each
// operation. No sink gets a prohibited value.
func TestDiagnosticsOfTheBackendAndTheDevice(t *testing.T) {
	_, writer, reader := newStores(t)
	artifact, unit := putEntry(t, writer, "The seal of "+marker+" is blue.\n")
	root := itemRef(t, call(t, writer, "create_snapshot", fields{"collection": catalog, "units": []string{unit}}, "ok"))
	bundle := exportBundle(t, writer, root)
	for _, c := range []struct {
		name       string
		store      *ops.Store
		create     string
		dependency bool
	}{{"backend", writer, "unknown_field le_1 le_1", false}, {"device", reader, "read_only_store 0 0", true}} {
		t.Run(c.name, func(t *testing.T) {
			sink := &recorded{}
			c.store.Observer = diagnostics.New(sink.sink, 0)
			results := diagnosed(t, c.store, bundle, root, artifact, unit)
			counts := closeObserver(t, c.store.Observer)
			c.store.Observer = nil

			want := expectedEvents(c.create)
			if len(sink.events) != len(want) || counts.Delivered != uint64(len(want)) || counts.Dropped+counts.Failed != 0 {
				t.Fatalf("%d events and %+v, not %d events", len(sink.events), counts, len(want))
			}
			for n, event := range sink.events {
				if got := lineOf(event); got != want[n] {
					t.Errorf("event %d: %q, not %q (%s)", n, got, want[n], results[n].JSON())
				}
				if event.Layer != diagnostics.OperationLayer || event.Elapsed <= 0 || event.QueueWait != diagnostics.NotMeasured ||
					event.RequestBytes == "" || event.ResultBytes != "" {
					t.Errorf("event %d has an incorrect layer, time or size: %+v", n, event)
				}
				if event.Operation == diagnostics.Other || event.Code == "storage_error" {
					continue // the call stopped before it had a session
				}
				if measured := event.Dependency != diagnostics.NotMeasured; measured != c.dependency && event.Code != "read_only_store" {
					t.Errorf("event %d: the dependency time is %v", n, event.Dependency)
				}
				if event.LockWait+max(event.Dependency, 0) > event.Elapsed {
					t.Errorf("event %d: the parts are longer than the call: %+v", n, event)
				}
			}
			noMarker(t, "the JSON lines", sink.lines.String())
			noMarker(t, "the counts", string(jsonBytes(t, counts)))
			checkCounts(t, counts, sink.events)
		})
	}
}

// checkCounts compares the counts with the events: each started attempt completed one time.
func checkCounts(t *testing.T, counts diagnostics.Snapshot, events []diagnostics.Event) {
	t.Helper()
	type key struct {
		layer     diagnostics.Layer
		operation string
		result    diagnostics.Result
	}
	want := map[key]uint64{}
	for _, e := range events {
		want[key{e.Layer, e.Operation, e.Result}]++
	}
	for _, c := range counts.Operations {
		var completed uint64
		for result, n := range c.Completed {
			completed += n
			if k := (key{c.Layer, c.Operation, result}); want[k] != n {
				t.Errorf("%v: %d completed, and %d events", k, n, want[k])
			}
			delete(want, key{c.Layer, c.Operation, result})
		}
		if c.Started != completed || c.Unfinished != 0 {
			t.Errorf("%s: %d started, %d completed, %d unfinished", c.Operation, c.Started, completed, c.Unfinished)
		}
	}
	if len(want) > 0 {
		t.Errorf("events with no count: %v", want)
	}
}

// A disabled, a slow or a failed observer does not change a result.
func TestObserverDoesNotChangeAResult(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	observers := map[string]*diagnostics.Observer{
		"disabled": nil,
		"counts":   diagnostics.New(nil, 0),
		"slow":     diagnostics.New(func(diagnostics.Event) error { <-release; return nil }, 1),
		"failed":   diagnostics.New(func(diagnostics.Event) error { return errors.New(marker) }, 1),
		"panic":    diagnostics.New(func(diagnostics.Event) error { panic(marker) }, 1),
	}
	outcomes := map[string][]string{}
	for name, observer := range observers {
		for _, kind := range []string{"backend", "device"} {
			_, writer, reader := newStores(t)
			artifact, unit := putEntry(t, writer, "The seal of "+marker+" is blue.\n")
			root := itemRef(t, call(t, writer, "create_snapshot", fields{"collection": catalog, "units": []string{unit}}, "ok"))
			bundle := exportBundle(t, writer, root)
			store := map[string]*ops.Store{"backend": writer, "device": reader}[kind]
			store.Observer = observer
			var results []string
			var id string
			for _, e := range diagnosed(t, store, bundle, root, artifact, unit) {
				if id == "" && e.Context.Kind == jsontext.String {
					id = e.Context.Str
				}
				text := string(e.JSON())
				if id != "" {
					text = strings.ReplaceAll(text, id, "the context") // the identity of a context is random
				}
				results = append(results, text)
			}
			if before, has := outcomes[kind]; !has {
				outcomes[kind] = results
			} else if !slices.Equal(before, results) {
				t.Errorf("%s, %s observer: the results are different", kind, name)
			}
		}
		if name != "disabled" {
			calls := uint64(2 * len(expectedEvents("")))
			var started uint64
			for _, c := range observer.Snapshot().Operations {
				started += c.Started
			}
			if started != calls {
				t.Errorf("%s: %d started attempts, not %d", name, started, calls)
			}
		}
	}
}

// A call over the network has one event of each layer with the same operation, result and code.
func TestDiagnosticsOverTheNetwork(t *testing.T) {
	_, writer, _ := newStores(t)
	artifact, unit := putEntry(t, writer, "The seal of "+marker+" is blue.\n")
	root := itemRef(t, call(t, writer, "create_snapshot", fields{"collection": catalog, "units": []string{unit}}, "ok"))
	sink := &recorded{}
	writer.Observer = diagnostics.New(sink.sink, 0)
	server := httptest.NewServer(api.Read(api.Config{Store: func() *ops.Store { return writer }}))
	post := func(operation string, request fields) string {
		response, err := http.Post(server.URL+"/v1/op/"+operation+"?"+marker, "application/json", bytes.NewReader(jsonBytes(t, request)))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("HTTP %d, %v", response.StatusCode, err)
		}
		var result struct{ Context string }
		if err := json.Unmarshal(body, &result); err != nil {
			t.Fatal(err)
		}
		return result.Context
	}
	id := post("open_context", fields{"roots": []string{root}})
	post("read", fields{"context": id, "ref": artifact})
	post("read", fields{"context": id, "ref": digest([]byte("absent"))})
	post(marker, fields{})
	server.Close() // after the end of each handler
	counts := closeObserver(t, writer.Observer)

	want := []string{"open_context open ok  le_1 0", "read read ok  le_1 0", "read read refused unknown_ref le_1 le_1",
		"other other refused unsupported_operation  "}
	got := map[diagnostics.Layer][]string{}
	for _, event := range sink.events {
		got[event.Layer] = append(got[event.Layer], lineOf(event))
		if event.Layer == diagnostics.RequestLayer && (event.ResultBytes == "" || event.LockWait != diagnostics.NotMeasured ||
			(event.Operation != diagnostics.Other && event.QueueWait < 0)) {
			t.Errorf("a request event has an incorrect time or size: %+v", event)
		}
	}
	for _, layer := range []diagnostics.Layer{diagnostics.OperationLayer, diagnostics.RequestLayer} {
		if !slices.Equal(got[layer], want) {
			t.Errorf("%s: %q, not %q", layer, got[layer], want)
		}
	}
	noMarker(t, "the JSON lines", sink.lines.String())
	checkCounts(t, counts, sink.events)
}

// An import that waits for the write lock of a different open of the same directory has a lock wait.
func TestDiagnosticLockWaitOfTheDevice(t *testing.T) {
	dir, writer, reader := newStores(t)
	_, unit := putEntry(t, writer, "The seal is blue.\n")
	root := itemRef(t, call(t, writer, "create_snapshot", fields{"collection": catalog, "units": []string{unit}}, "ok"))
	bundle := exportBundle(t, writer, root)
	dev, _ := secondOpen(t, dir)
	const hold = 300 * time.Millisecond
	inside, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		dev.Session(context.Background()).Update(func(ops.Tx) { close(inside); time.Sleep(hold) })
	}()
	<-inside
	sink := &recorded{}
	reader.Observer = diagnostics.New(sink.sink, 0)
	call(t, reader, "import", fields{"bundle": bundle}, "ok")
	<-done
	call(t, reader, "import", fields{"bundle": bundle}, "ok")
	closeObserver(t, reader.Observer)
	if first, second := sink.events[0], sink.events[1]; first.LockWait < hold/2 || second.LockWait >= hold/2 || second.Dependency <= 0 {
		t.Errorf("the lock wait is %v with a different update, and %v with none", first.LockWait, second.LockWait)
	}
}
