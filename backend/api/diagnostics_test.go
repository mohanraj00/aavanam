package api_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mohanraj00/aavanam/backend/api"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/diagnostics"
)

// diagnosed gives the store of a configuration an observer. The function returns the events of each layer and the
// counts, after the end of the observer.
func diagnosed(t *testing.T, config api.Config) func() (map[diagnostics.Layer][]string, diagnostics.Snapshot) {
	t.Helper()
	events := map[diagnostics.Layer][]string{}
	observer := diagnostics.New(func(e diagnostics.Event) error {
		events[e.Layer] = append(events[e.Layer], fmt.Sprintf("%s %s %s", e.Operation, e.Result, e.Code))
		return nil
	}, 0)
	config.Store().Observer = observer
	return func() (map[diagnostics.Layer][]string, diagnostics.Snapshot) {
		if err := observer.Close(context.Background()); err != nil {
			t.Fatal(err)
		}
		return events, observer.Snapshot()
	}
}

func wantEvents(t *testing.T, got map[diagnostics.Layer][]string, counts diagnostics.Snapshot, request, operation []string) {
	t.Helper()
	if !slices.Equal(got[diagnostics.RequestLayer], request) {
		t.Errorf("the request events are %q, not %q", got[diagnostics.RequestLayer], request)
	}
	if !slices.Equal(got[diagnostics.OperationLayer], operation) {
		t.Errorf("the operation events are %q, not %q", got[diagnostics.OperationLayer], operation)
	}
	var started, completed uint64
	for _, c := range counts.Operations {
		started += c.Started
		for _, n := range c.Completed {
			completed += n
		}
	}
	if want := uint64(len(request) + len(operation)); started != want || completed != want {
		t.Errorf("%d started and %d completed attempts, not %d", started, completed, want)
	}
}

// A request that the handler refuses has a request event, and no operation event.
func TestDiagnosticsOfRefusedRequests(t *testing.T) {
	config := callConfig(1, map[string]ops.Handler{"get": callOK, "export": func(c *ops.Call) envelope.Envelope {
		return c.Envelope("ok", nil, []envelope.Item{envelope.Ref(strings.Repeat("r", 200))})
	}, "list_items": func(c *ops.Call) envelope.Envelope {
		return c.Envelope("ok", nil, []envelope.Item{envelope.Ref(strings.Repeat("r", 400))})
	}})
	config.MaxBodyBytes, config.MaxResultBytes = 8, 300
	finish := diagnosed(t, config)
	h := api.Read(config)
	send := func(method, path string, body io.Reader) {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(method, path, body))
	}
	send("POST", "/v1/op/get", strings.NewReader("{}"))
	send("POST", "/v1/op/put", strings.NewReader("{}"))                                                // not in the binding
	send("POST", "/v1/op/get", strings.NewReader("{         }"))                                       // a declared length
	send("POST", "/v1/op/get", io.MultiReader(strings.NewReader("{      }"), strings.NewReader("  "))) // no declared length
	send("POST", "/v1/op/get", io.MultiReader(strings.NewReader("{"), iotestError{}))
	send("POST", "/v1/op/list_items", strings.NewReader("{}")) // larger than the result limit
	send("GET", "/v1/op/get", nil)                             // not a call
	send("GET", "/v1/about", nil)                              // not a call
	send("POST", "/v1/other", nil)                             // not a call
	events, counts := finish()
	wantEvents(t, events, counts, []string{"get ok ", "put refused not_in_binding", "get refused request_too_large",
		"get refused request_too_large", "get refused request_incomplete", "list_items refused incomplete_result"},
		[]string{"get ok ", "list_items ok "})
}

type iotestError struct{}

func (iotestError) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

// A request that waits for a place until its deadline has no operation. An operation that ends after the deadline of
// its request has its own event. The two attempts have different results.
func TestDiagnosticsOfTheDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		get, started, release := holdCall()
		defer release()
		config := callConfig(1, map[string]ops.Handler{"get": get, "list_items": callOK})
		finish := diagnosed(t, config)
		h := api.Read(config)
		first := postCall(h, "get")
		synctest.Wait()
		ready(t, started)
		time.Sleep(time.Millisecond)
		second := postCall(h, "list_items")
		wantCall(t, <-first, "get", "failed", "deadline_exceeded")
		wantCall(t, <-second, "list_items", "failed", "deadline_exceeded")
		for _, c := range config.Store().Observer.Snapshot().Operations {
			if c.Layer == diagnostics.OperationLayer && (c.Operation != "get" || c.Unfinished != 1) {
				t.Errorf("the operation that did not end: %+v", c)
			}
		}
		release()
		synctest.Wait()
		events, counts := finish()
		wantEvents(t, events, counts, []string{"get timed_out deadline_exceeded", "list_items timed_out deadline_exceeded"}, []string{"get ok "})
	})
}

// A client that closes its connection makes a cancelled request.
func TestDiagnosticsOfACancelledRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		config := callConfig(1, map[string]ops.Handler{"get": func(c *ops.Call) envelope.Envelope {
			<-c.Ctx.Done()
			ops.Raise(c.Ctx.Err())
			return envelope.Envelope{}
		}})
		finish := diagnosed(t, config)
		h := api.Read(config)
		serverConn, clientConn := net.Pipe()
		defer serverConn.Close()
		returned := make(chan struct{})
		server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer close(returned)
			h.ServeHTTP(w, r)
		})}
		go server.Serve(&pipeListener{conn: serverConn})
		if _, err := io.WriteString(clientConn, "POST /v1/op/get HTTP/1.1\r\nHost: test\r\nContent-Length: 2\r\n\r\n{}"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		clientConn.Close()
		<-returned
		synctest.Wait()
		events, counts := finish()
		wantEvents(t, events, counts, []string{"get cancelled cancelled"}, []string{"get cancelled cancelled"})
	})
}

// A panic in an operation is a failed attempt of each layer, and the service continues.
func TestDiagnosticsOfAPanic(t *testing.T) {
	config := callConfig(1, map[string]ops.Handler{"get": func(*ops.Call) envelope.Envelope { panic("no") }})
	finish := diagnosed(t, config)
	wantCall(t, <-postCall(api.Read(config), "get"), "get", "failed", "storage_error")
	events, counts := finish()
	wantEvents(t, events, counts, []string{"get failed storage_error"}, []string{"get failed storage_error"})
}
