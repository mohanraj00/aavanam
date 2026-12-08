package api_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/mohanraj00/aavanam/backend/api"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

func callConfig(limit int, handlers map[string]ops.Handler) api.Config {
	registry := ops.NewRegistry()
	for name, run := range handlers {
		registry.Handle(name, run)
	}
	store := ops.New(ops.Writer, memstore.New(), registry)
	return api.Config{Store: func() *ops.Store { return store }, MaxCalls: limit, Deadline: time.Second}
}

func callOK(call *ops.Call) envelope.Envelope {
	return call.Envelope("ok", nil, nil)
}

func holdCall() (ops.Handler, <-chan struct{}, func()) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	return func(call *ops.Call) envelope.Envelope {
		started <- struct{}{}
		<-release
		return callOK(call)
	}, started, sync.OnceFunc(func() { close(release) })
}

func serveCall(h http.Handler, request *http.Request) <-chan *httptest.ResponseRecorder {
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		response := httptest.NewRecorder()
		h.ServeHTTP(response, request)
		done <- response
	}()
	return done
}

func postCall(h http.Handler, operation string) <-chan *httptest.ResponseRecorder {
	return serveCall(h, httptest.NewRequest(http.MethodPost, "/v1/op/"+operation, strings.NewReader("{}")))
}

func ready[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	default:
		t.Fatal("the call did not reach the expected point")
		var zero T
		return zero
	}
}

func waiting[T any](t *testing.T, ch <-chan T) {
	t.Helper()
	select {
	case <-ch:
		t.Fatal("the call continued before it could proceed")
	default:
	}
}

func wantCall(t *testing.T, response *httptest.ResponseRecorder, operation, status, reason string) {
	t.Helper()
	body := response.Body.String()
	e := parse(t, body)
	reasons, _ := e.Get("reasons")
	items, _ := e.Get("items")
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/json" ||
		text(e, "operation") != operation || text(e, "status") != status || items.Kind != jsontext.Array || len(items.Arr) != 0 {
		t.Fatalf("want %s %s with no items, got HTTP %d %s", operation, status, response.Code, body)
	}
	if reason != "" && (len(reasons.Arr) != 1 || text(reasons.Arr[0], "code") != reason) {
		t.Fatalf("want reason %s, got %s", reason, body)
	}
}

// NET-SCP-1: two different operations can run together. A third waits until one ends.
// NET-VER-1: about answers while both places are in use.
func TestReadCallLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		get, getStarted, releaseGet := holdCall()
		search, searchStarted, releaseSearch := holdCall()
		list, listStarted, releaseList := holdCall()
		defer releaseGet()
		defer releaseSearch()
		defer releaseList()
		config := callConfig(2, map[string]ops.Handler{
			"get": get, "search": search, "list_items": list, "publications": callOK,
		})
		h := api.Read(config)
		first, second := postCall(h, "get"), postCall(h, "search")
		synctest.Wait()
		ready(t, getStarted)
		ready(t, searchStarted)

		third := postCall(h, "list_items")
		about := serveCall(h, httptest.NewRequest(http.MethodGet, "/v1/about", nil))
		other := postCall(api.Read(config), "publications")
		synctest.Wait()
		waiting(t, listStarted)
		waiting(t, third)
		response := ready(t, about)
		if response.Code != http.StatusOK || text(parse(t, response.Body.String()), "api") != "aavanam-read/v1" {
			t.Fatalf("want the description at the limit, got HTTP %d %s", response.Code, response.Body)
		}
		wantCall(t, ready(t, other), "publications", "ok", "")

		releaseGet()
		synctest.Wait()
		wantCall(t, ready(t, first), "get", "ok", "")
		ready(t, listStarted)
		waiting(t, second)
		releaseList()
		releaseSearch()
		wantCall(t, <-third, "list_items", "ok", "")
		wantCall(t, <-second, "search", "ok", "")
	})
}

// NET-TRN-4, NET-SCP-2 and NET-LIM-1: these responses need no place.
func TestReadCallLimitExemptRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		get, started, release := holdCall()
		defer release()
		config := callConfig(1, map[string]ops.Handler{"get": get})
		config.MaxBodyBytes = 2
		h := api.Read(config)
		first := postCall(h, "get")
		synctest.Wait()
		ready(t, started)

		for _, tc := range []struct {
			method, path string
			body         io.Reader
			status       int
		}{
			{http.MethodGet, "/", nil, http.StatusNotFound},
			{http.MethodGet, "/v1/op/get", nil, http.StatusMethodNotAllowed},
			{http.MethodPost, "/v1/op/get", strings.NewReader("{} "), http.StatusRequestEntityTooLarge},
			{http.MethodPost, "/v1/op/get", iotest.ErrReader(io.ErrUnexpectedEOF), http.StatusBadRequest},
		} {
			done := serveCall(h, httptest.NewRequest(tc.method, tc.path, tc.body))
			synctest.Wait()
			response := ready(t, done)
			if response.Code != tc.status || response.Header().Get("Content-Type") == "application/json" {
				t.Errorf("want HTTP %d with no envelope, got HTTP %d %s", tc.status, response.Code, response.Body)
			}
		}
		missing := postCall(h, "list_items")
		synctest.Wait()
		wantCall(t, ready(t, missing), "list_items", "unsupported", "unsupported_operation")
		unknown := postCall(h, "sample_operation")
		synctest.Wait()
		response := ready(t, unknown)
		if response.Code != http.StatusOK || text(parse(t, response.Body.String()), "status") != "unsupported" {
			t.Errorf("want an unsupported result, got HTTP %d %s", response.Code, response.Body)
		}
		release()
		wantCall(t, <-first, "get", "ok", "")
	})
}

// NET-LIM-2: the wait counts in the deadline. An operation keeps its place until it ends.
func TestReadCallLimitDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		get, getStarted, releaseGet := holdCall()
		defer releaseGet()
		list, listStarted, releaseList := holdCall()
		releaseList()
		h := api.Read(callConfig(1, map[string]ops.Handler{"get": get, "list_items": list}))

		first := postCall(h, "get")
		synctest.Wait()
		ready(t, getStarted)
		second := postCall(h, "list_items")
		synctest.Wait()
		waiting(t, second)
		wantCall(t, <-second, "list_items", "failed", "deadline_exceeded")
		wantCall(t, <-first, "get", "failed", "deadline_exceeded")
		waiting(t, listStarted)

		third := postCall(h, "list_items")
		wantCall(t, <-third, "list_items", "failed", "deadline_exceeded")
		waiting(t, listStarted)

		releaseGet()
		synctest.Wait()
		wantCall(t, <-postCall(h, "list_items"), "list_items", "ok", "")
		ready(t, listStarted)
	})
}

// pipeListener supplies one connection to an HTTP server.
type pipeListener struct{ conn net.Conn }

func (l *pipeListener) Accept() (net.Conn, error) {
	if l.conn == nil {
		return nil, net.ErrClosed
	}
	conn := l.conn
	l.conn = nil
	return conn, nil
}

func (*pipeListener) Close() error   { return nil }
func (*pipeListener) Addr() net.Addr { return nil }

func TestReadCallLimitDisconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		get, getStarted, releaseGet := holdCall()
		defer releaseGet()
		list, listStarted, releaseList := holdCall()
		releaseList()
		h := api.Read(callConfig(1, map[string]ops.Handler{"get": get, "list_items": list}))
		first := postCall(h, "get")
		synctest.Wait()
		ready(t, getStarted)

		serverConn, clientConn := net.Pipe()
		defer serverConn.Close()
		defer clientConn.Close()
		returned := make(chan struct{})
		server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer close(returned)
			h.ServeHTTP(w, r)
		})}
		go server.Serve(&pipeListener{conn: serverConn})
		if _, err := io.WriteString(clientConn, "POST /v1/op/list_items HTTP/1.1\r\nHost: test\r\nContent-Length: 2\r\n\r\n{}"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		waiting(t, returned)
		waiting(t, listStarted)

		clientConn.Close()
		synctest.Wait()
		ready(t, returned)
		waiting(t, first)
		waiting(t, listStarted)
		releaseGet()
		wantCall(t, <-first, "get", "ok", "")
		wantCall(t, <-postCall(h, "list_items"), "list_items", "ok", "")
		ready(t, listStarted)
	})
}

func TestReadCallLimitAfterBody(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := api.Read(callConfig(1, map[string]ops.Handler{"get": callOK, "list_items": callOK}))
		body, writer := io.Pipe()
		defer writer.Close()
		first := serveCall(h, httptest.NewRequest(http.MethodPost, "/v1/op/get", body))
		synctest.Wait()
		waiting(t, first)
		second := postCall(h, "list_items")
		synctest.Wait()
		wantCall(t, ready(t, second), "list_items", "ok", "")
		if _, err := io.WriteString(writer, "{}"); err != nil {
			t.Fatal(err)
		}
		writer.Close()
		wantCall(t, <-first, "get", "ok", "")
	})
}

func TestReadCallLimitAfterPanic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := api.Read(callConfig(1, map[string]ops.Handler{
			"get":        func(*ops.Call) envelope.Envelope { panic("test operation") },
			"list_items": callOK,
		}))
		wantCall(t, <-postCall(h, "get"), "get", "failed", "storage_error")
		wantCall(t, <-postCall(h, "list_items"), "list_items", "ok", "")
	})
}

func TestWriteHasNoCallLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		put, putStarted, releasePut := holdCall()
		defer releasePut()
		h := api.Write(callConfig(1, map[string]ops.Handler{"put": put, "publish": callOK}))
		first := postCall(h, "put")
		synctest.Wait()
		ready(t, putStarted)
		second := postCall(h, "publish")
		synctest.Wait()
		wantCall(t, ready(t, second), "publish", "ok", "")
		waiting(t, first)
		releasePut()
		wantCall(t, <-first, "put", "ok", "")
	})
}

func TestReadCallLimitWithCanceledContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		get, started, release := holdCall()
		release()
		h := api.Read(callConfig(1, map[string]ops.Handler{"get": get}))
		for range 64 {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/op/get", strings.NewReader("{}"))
			response := <-serveCall(h, request)
			if response.Body.Len() != 0 {
				t.Fatalf("want no response on a closed connection, got %s", response.Body)
			}
			synctest.Wait()
			waiting(t, started)
		}
		wantCall(t, <-postCall(h, "get"), "get", "ok", "")
		ready(t, started)
	})
}
