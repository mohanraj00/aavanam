// Package api has the network binding of the store. Read is the network read binding `aavanam-read/v1`
// (document 22): the operations that do not write content, over HTTP. Write is the listener of a service
// for each operation of the operation table. It is not a part of the binding (NET-TRN-5).
//
// A handler gives the bytes of a request body to the core with no decode (NET-TRN-2). Each result of an
// operation has the HTTP status 200, and its status is in the envelope (NET-TRN-3). Access control is not
// in the scope of the specification: a deployment puts its access control in front of a listener.
package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/internal/budget"
)

// The identity of the API and its minor version (NET-VER-1).
const (
	Identity = "aavanam-read/v1"
	Minor    = 4
)

// The limits of a listener with no configured value.
const (
	DefaultMaxBodyBytes = 16 << 20
	DefaultDeadline     = 30 * time.Second
	DefaultMaxCalls     = 64
)

const (
	aboutPath = "/v1/about"
	opPrefix  = "/v1/op/"
)

// Config is the configuration of one listener.
type Config struct {
	// Store returns the store of a call.
	Store func() *ops.Store
	// MaxBodyBytes is the limit of the size of a request body (NET-LIM-1). Zero is DefaultMaxBodyBytes.
	MaxBodyBytes int64
	// Deadline is the deadline of one call (NET-LIM-2). Zero is DefaultDeadline.
	Deadline time.Duration
	// MaxCalls limits concurrent calls for the read handler only. A value below 1 uses DefaultMaxCalls.
	MaxCalls int
	// MaxResultBytes limits a result of the read handler (NET-LIM-3). Zero gives no limit.
	MaxResultBytes int64
}

func (c Config) limits() Config {
	if c.MaxBodyBytes <= 0 {
		c.MaxBodyBytes = DefaultMaxBodyBytes
	}
	if c.Deadline <= 0 {
		c.Deadline = DefaultDeadline
	}
	if c.MaxCalls <= 0 {
		c.MaxCalls = DefaultMaxCalls
	}
	return c
}

// Read returns the handler of the network read binding (NET-TRN-1 to NET-VER-1).
func Read(config Config) http.Handler {
	config = config.limits()
	return &handler{Config: config, readCalls: make(chan struct{}, config.MaxCalls)}
}

// Write returns the handler of the listener for each operation of the operation table. It has the paths
// and the responses of the read binding, but for `GET /v1/about`. A call runs to its end or to the deadline
// of its storage statements: the handler never gives `deadline_exceeded` for an update that can still
// commit (STS-ENV-4).
func Write(config Config) http.Handler { return &handler{Config: config.limits()} }

type handler struct {
	Config
	readCalls chan struct{}
}

// refuse gives a response with no envelope (NET-TRN-4).
func refuse(w http.ResponseWriter, status int, allow string) {
	if allow != "" {
		w.Header().Set("Allow", allow)
	}
	http.Error(w, http.StatusText(status), status)
}

func send(w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// operationOf returns the operation name of a path `/v1/op/<operation>`: one path segment of UTF-8 text.
func operationOf(u *url.URL) (string, bool) {
	segment, found := strings.CutPrefix(u.EscapedPath(), opPrefix)
	if !found || segment == "" || strings.Contains(segment, "/") {
		return "", false
	}
	name, err := url.PathUnescape(segment)
	if err != nil || !utf8.ValidString(name) {
		return "", false
	}
	return name, true
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	read := h.readCalls != nil
	if read && r.URL.EscapedPath() == aboutPath {
		if r.Method != http.MethodGet {
			refuse(w, http.StatusMethodNotAllowed, http.MethodGet)
			return
		}
		send(w, h.about())
		return
	}
	name, isCall := operationOf(r.URL)
	if !isCall {
		refuse(w, http.StatusNotFound, "")
		return
	}
	if r.Method != http.MethodPost {
		refuse(w, http.StatusMethodNotAllowed, http.MethodPost)
		return
	}
	store := h.Store()
	if !store.Supports(name) {
		// NET-SCP-2: the envelope of STS-MAL-5. The server does not check the body. An operation of a
		// profile that the store declares has a row with more than `unsupported` (IDX-PRF-4), so
		// NET-SCP-1 or NET-SCP-3 applies to it.
		result := store.Call(r.Context(), jsontext.S(name), nil)
		h.sendResult(w, store, name, nil, result)
		return
	}
	if read && !ops.InReadBinding(name) { // NET-SCP-3: the server does not run the operation
		refuse(w, http.StatusNotFound, "")
		return
	}
	if r.ContentLength > h.MaxBodyBytes { // NET-LIM-1
		refuse(w, http.StatusRequestEntityTooLarge, "")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, h.MaxBodyBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			refuse(w, http.StatusRequestEntityTooLarge, "")
		} else {
			refuse(w, http.StatusBadRequest, "") // the client did not send the body that it declared
		}
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), h.Deadline)
	defer cancel()
	if !read || !store.Handles(name) {
		h.sendResult(w, store, name, body, store.Call(ctx, jsontext.S(name), body))
		return
	}
	if h.MaxResultBytes > 0 {
		ctx = budget.With(ctx, h.MaxResultBytes)
	}
	result, complete := h.callRead(ctx, store, name, body)
	if complete {
		h.sendResult(w, store, name, body, result)
	} else if r.Context().Err() == nil {
		send(w, store.Stopped(name, body, "deadline_exceeded").JSON())
	}
}

func (h *handler) sendResult(w http.ResponseWriter, store *ops.Store, name string, request []byte, result envelope.Envelope) {
	body := result.JSON()
	if h.readCalls != nil && h.MaxResultBytes > 0 && int64(len(body)) > h.MaxResultBytes && !resultLimitExempt(name, result) {
		body = store.Stopped(name, request, "incomplete_result").JSON()
	}
	send(w, body)
}

// resultLimitExempt applies NET-LIM-4.
func resultLimitExempt(name string, result envelope.Envelope) bool {
	if name == "open_context" || name == "close_context" || (name == "export" && result.Status == "ok") {
		return true
	}
	if result.Status == "failed" && len(result.Items) == 0 && len(result.Reasons) == 1 {
		switch result.Reasons[0].Code {
		case "deadline_exceeded", "incomplete_result":
			return true
		}
	}
	return false
}

func (h *handler) callRead(ctx context.Context, store *ops.Store, name string, body []byte) (envelope.Envelope, bool) {
	// NET-LIM-2: the wait for a place counts in the deadline.
	select {
	case h.readCalls <- struct{}{}:
	case <-ctx.Done():
		return envelope.Envelope{}, false
	}
	// NET-LIM-2: the response has the complete result or `deadline_exceeded`, never a part of the items.
	// An operation of the binding writes no content, so a call that the deadline stopped changes none.
	done := make(chan envelope.Envelope, 1)
	go func() {
		// The operation keeps its place after the handler returns.
		defer func() { <-h.readCalls }()
		// The context can end when a place becomes free or before this goroutine runs.
		if ctx.Err() == nil {
			done <- store.Call(ctx, jsontext.S(name), body)
		}
	}()
	select {
	case result := <-done:
		return result, true
	case <-ctx.Done():
		return envelope.Envelope{}, false
	}
}

// about returns the description of the API (NET-VER-1).
func (h *handler) about() []byte {
	store := h.Store()
	supported := ops.Operations()
	for profile := range store.Profiles {
		supported = append(supported, ops.ProfileOperations(profile)...)
	}
	var operations []string
	for _, operation := range supported {
		if ops.InReadBinding(operation) && store.Handles(operation) {
			operations = append(operations, operation)
		}
	}
	sort.Strings(operations)
	fields := []jsontext.Member{
		jsontext.M("api", jsontext.S(Identity)),
		jsontext.M("api_minor", jsontext.N(Minor)),
		jsontext.M("profile", jsontext.S(kinds.BaseProfile)),
		jsontext.M("profile_minor", jsontext.N(kinds.ProfileMinor)),
		jsontext.M("operations", jsontext.Strings(operations)),
		jsontext.M("max_body_bytes", jsontext.N(float64(h.MaxBodyBytes))),
		jsontext.M("deadline_ms", jsontext.N(float64(h.Deadline.Milliseconds()))),
	}
	if h.MaxResultBytes > 0 {
		fields = append(fields, jsontext.M("max_result_bytes", jsontext.N(float64(h.MaxResultBytes))))
	}
	if store.Handles("read_many") { // CRD-MANY-4
		fields = append(fields, jsontext.M("read_many_max_refs", jsontext.N(ops.ReadManyMaxRefs)),
			jsontext.M("read_many_max_payload_bytes", jsontext.N(ops.ReadManyMaxPayloadBytes)),
			jsontext.M("read_many_max_descriptor_bytes", jsontext.N(ops.ReadManyMaxDescriptorBytes)))
	}
	return canon.Canonical(jsontext.O(fields...))
}

// Server returns an HTTP server for a handler of this package, with time limits for the header, the body
// and an idle connection. `deadline` is the deadline of one call.
func Server(handler http.Handler, deadline time.Duration) *http.Server {
	if deadline <= 0 {
		deadline = DefaultDeadline
	}
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       deadline + 30*time.Second,
		WriteTimeout:      2*deadline + 30*time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 16,
	}
}
