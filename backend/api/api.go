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
	"github.com/mohanraj00/aavanam/backend/diagnostics"
	"github.com/mohanraj00/aavanam/backend/internal/budget"
)

// The identity of the API and its minor version (NET-VER-1).
const (
	Identity = "aavanam-read/v1"
	Minor    = 5
)

// The limits of a listener with no configured value.
const (
	DefaultMaxBodyBytes = 1 << 20
	DefaultDeadline     = 30 * time.Second
	DefaultMaxCalls     = 64
	// A write has the payloads in its body, so its default limit is larger.
	defaultWriteMaxBodyBytes = 16 << 20
)

const (
	aboutPath = "/v1/about"
	opPrefix  = "/v1/op/"
)

// Config is the configuration of one listener.
type Config struct {
	// Store returns the store of a call. The observer of the store also gets an event for each request.
	Store func() *ops.Store
	// MaxBodyBytes is the limit of the size of a request body (NET-LIM-1). Zero is DefaultMaxBodyBytes for Read, and
	// 16 MiB for Write.
	MaxBodyBytes int64
	// Deadline is the deadline of one call (NET-LIM-2). Zero is DefaultDeadline.
	Deadline time.Duration
	// MaxCalls limits concurrent calls for the read handler only. A value below 1 uses DefaultMaxCalls.
	MaxCalls int
	// MaxResultBytes limits a result of the read handler (NET-LIM-3). Zero gives no limit.
	MaxResultBytes int64
}

func (c Config) limits(maxBody int64) Config {
	if c.MaxBodyBytes <= 0 {
		c.MaxBodyBytes = maxBody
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
	config = config.limits(DefaultMaxBodyBytes)
	return &handler{Config: config, readCalls: make(chan struct{}, config.MaxCalls)}
}

// Write returns the handler of the listener for each operation of the operation table. It has the paths
// and the responses of the read binding, but for `GET /v1/about`. A call runs to its end or to the deadline
// of its storage statements: the handler never gives `deadline_exceeded` for an update that can still
// commit (STS-ENV-4).
func Write(config Config) http.Handler {
	return &handler{Config: config.limits(defaultWriteMaxBodyBytes)}
}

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

func send(w http.ResponseWriter, body []byte) error {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write(body)
	return err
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
		_ = send(w, h.about())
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
	attempt := store.Observer.Start(diagnostics.RequestLayer, name)
	outcome := diagnostics.NewOutcome(diagnostics.Failed, "storage_error") // a panic of the handler
	defer func() { attempt.End(outcome) }()
	outcome = h.serve(w, r, store, name)
}

// stopped returns the outcome of a request that got no result: the client stopped it, or a limit refused it.
func stopped(r *http.Request, code string) diagnostics.Outcome {
	if r.Context().Err() != nil {
		return diagnostics.NewOutcome(diagnostics.Cancelled, diagnostics.CodeCancelled)
	}
	return diagnostics.NewOutcome(diagnostics.Refused, code)
}

// serve gives the response of one request for an operation, and returns its diagnostic outcome.
func (h *handler) serve(w http.ResponseWriter, r *http.Request, store *ops.Store, name string) diagnostics.Outcome {
	read := h.readCalls != nil
	if !store.Supports(name) {
		// NET-SCP-2: the envelope of STS-MAL-5. The server does not check the body. An operation of a
		// profile that the store declares has a row with more than `unsupported` (IDX-PRF-4), so
		// NET-SCP-1 or NET-SCP-3 applies to it.
		result := store.Call(r.Context(), jsontext.S(name), nil)
		return h.sendResult(w, r, store, name, nil, result)
	}
	if read && !ops.InReadBinding(name) { // NET-SCP-3: the server does not run the operation
		refuse(w, http.StatusNotFound, "")
		return diagnostics.NewOutcome(diagnostics.Refused, diagnostics.CodeNotInBinding)
	}
	if r.ContentLength > h.MaxBodyBytes { // NET-LIM-1
		refuse(w, http.StatusRequestEntityTooLarge, "")
		return diagnostics.NewOutcome(diagnostics.Refused, diagnostics.CodeRequestTooLarge)
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, h.MaxBodyBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			refuse(w, http.StatusRequestEntityTooLarge, "")
			return stopped(r, diagnostics.CodeRequestTooLarge)
		}
		refuse(w, http.StatusBadRequest, "") // the client did not send the body that it declared
		return stopped(r, diagnostics.CodeRequestIncomplete)
	}
	ctx, cancel := context.WithTimeout(r.Context(), h.Deadline)
	defer cancel()
	if !read || !store.Handles(name) {
		return h.sendResult(w, r, store, name, body, store.Call(ctx, jsontext.S(name), body))
	}
	if h.MaxResultBytes > 0 {
		ctx = budget.With(ctx, h.MaxResultBytes)
	}
	result, complete, wait := h.callRead(ctx, store, name, body)
	var outcome diagnostics.Outcome
	switch {
	case complete:
		outcome = h.sendResult(w, r, store, name, body, result)
	case r.Context().Err() == nil:
		outcome = sendEnvelope(w, r, body, store.Stopped(name, body, "deadline_exceeded"))
	default:
		outcome = stopped(r, "")
		outcome.RequestBytes = int64(len(body))
	}
	outcome.QueueWait = wait
	return outcome
}

// sendEnvelope sends a result. A response that the client did not take is a cancelled request.
func sendEnvelope(w http.ResponseWriter, r *http.Request, request []byte, result envelope.Envelope) diagnostics.Outcome {
	return sendBody(w, r, request, result, result.JSON())
}

func sendBody(w http.ResponseWriter, r *http.Request, request []byte, result envelope.Envelope, body []byte) diagnostics.Outcome {
	outcome := diagnostics.OutcomeOf(r.Context(), result)
	if send(w, body) != nil {
		outcome.Result, outcome.Code = diagnostics.Cancelled, diagnostics.CodeCancelled
	}
	if request != nil { // nil is a body that the handler did not read
		outcome.RequestBytes = int64(len(request))
	}
	outcome.ResultBytes = int64(len(body))
	return outcome
}

func (h *handler) sendResult(w http.ResponseWriter, r *http.Request, store *ops.Store, name string, request []byte, result envelope.Envelope) diagnostics.Outcome {
	body := result.JSON()
	if h.readCalls != nil && h.MaxResultBytes > 0 && int64(len(body)) > h.MaxResultBytes && !resultLimitExempt(name, result) {
		return sendEnvelope(w, r, request, store.Stopped(name, request, "incomplete_result"))
	}
	return sendBody(w, r, request, result, body)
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

func (h *handler) callRead(ctx context.Context, store *ops.Store, name string, body []byte) (result envelope.Envelope, complete bool, wait time.Duration) {
	start := time.Now()
	// NET-LIM-2: the wait for a place counts in the deadline.
	select {
	case h.readCalls <- struct{}{}:
	case <-ctx.Done():
		return envelope.Envelope{}, false, time.Since(start)
	}
	wait = time.Since(start)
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
		return result, true, wait
	case <-ctx.Done():
		return envelope.Envelope{}, false, wait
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
