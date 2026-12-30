// Package client is a client of the network read binding `aavanam-read/v1` (document 22).
//
// It checks what a server gives before it returns a value: the envelope of the operation, the digest of each
// descriptor and the digest and the size of each payload. A result with a status that is not `ok` is a
// *StatusError, so a refusal, a missing object or an unsupported operation never becomes an empty value
// (STS-SET-2). The client sends each request one time, and it does not follow a redirect.
//
// The caller gives the transport and the authentication headers. The binding leaves the access control to
// the deployment.
package client

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
)

// The limits of a client with no configured value.
const (
	// DefaultTimeout is longer than the default deadline of a server, so the server gives its own result first.
	DefaultTimeout       = 60 * time.Second
	DefaultMaxReplyBytes = 64 << 20
)

// Config is the configuration of a client.
type Config struct {
	// URL is the base address of the binding, for example `http://127.0.0.1:8437`. The client adds the path
	// of NET-TRN-1. With UnixTransport, the host is only a name, for example `http://localhost`.
	URL string
	// Transport sends the requests. Nil is a transport with no proxy.
	Transport http.RoundTripper
	// Header has the headers of each request, for example `Authorization`. The client makes a copy.
	Header http.Header
	// Timeout is the limit of one full call: the connect, the send and the read of the reply. Zero is
	// DefaultTimeout.
	Timeout time.Duration
	// MaxReplyBytes is the limit of the size of a reply. Zero is DefaultMaxReplyBytes.
	MaxReplyBytes int64
}

// Client calls the operations of one server. Goroutines can share it.
type Client struct {
	base    string
	header  http.Header
	http    http.Client
	timeout time.Duration
	max     int64
}

// UnixTransport returns a transport that connects to the Unix socket at path (`aavanam-server --read-socket`).
// The caller makes sure that no other user can replace the socket.
func UnixTransport(path string) *http.Transport {
	return &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var dialer net.Dialer
		return dialer.DialContext(ctx, "unix", path)
	}}
}

// New returns a client. It does not connect.
func New(config Config) (*Client, error) {
	base, err := url.Parse(config.URL)
	switch {
	case err != nil:
		return nil, errors.New("client: the URL is not correct") // the text of the error can have a password
	case base.Scheme != "http" && base.Scheme != "https", base.Host == "", base.User != nil, base.RawQuery != "", base.Fragment != "":
		return nil, errors.New("client: the URL must have the form http://host or https://host, with an optional path")
	case config.Timeout < 0, config.MaxReplyBytes < 0:
		return nil, errors.New("client: a limit must not be less than zero")
	}
	c := &Client{base: strings.TrimRight(base.String(), "/"), header: config.Header.Clone(), timeout: config.Timeout, max: config.MaxReplyBytes}
	if c.header == nil {
		c.header = http.Header{}
	}
	if c.timeout == 0 {
		c.timeout = DefaultTimeout
	}
	if c.max == 0 {
		c.max = DefaultMaxReplyBytes
	}
	c.http.Transport = config.Transport
	if c.http.Transport == nil {
		c.http.Transport = &http.Transport{}
	}
	// A redirect can send the authentication headers to a different server. The 3xx reply is a ReplyError.
	c.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return c, nil
}

// Reason is one reason of a result or of an item (STS-RSN-2). A code that the caller does not know has the
// meaning of the status (NET-CMP-1).
type Reason struct {
	Code         string
	Refs         []string
	Capabilities []string
}

// StatusError is a result of the server with a status that is not `ok`. The status stays the status of the
// server, for example `not_found`, `unsupported` or `partial`.
type StatusError struct {
	Operation string
	Status    string
	Reasons   []Reason
}

func (e *StatusError) Error() string {
	codes := make([]string, len(e.Reasons))
	for n, r := range e.Reasons {
		codes[n] = r.Code
	}
	return fmt.Sprintf("client: %s gave the status %s (%s)", e.Operation, e.Status, strings.Join(codes, ", "))
}

// Has tells if the result has a reason with the code.
func (e *StatusError) Has(code string) bool {
	for _, r := range e.Reasons {
		if r.Code == code {
			return true
		}
	}
	return false
}

// ErrDigestMismatch is the error of content that does not agree with its reference. errors.Is finds it in a
// *MismatchError.
var ErrDigestMismatch = errors.New("digest_mismatch")

// MismatchError tells which content of an object does not agree with its reference (IDN-CAN-2). The client
// gives no value of the object.
type MismatchError struct {
	Ref    string // the reference of the request
	Part   string // `descriptor` or `payload`
	Digest string // the expected digest
	Found  string // the digest of the received content
}

func (e *MismatchError) Error() string {
	return fmt.Sprintf("client: digest_mismatch: the %s of %s has the digest %s, not %s", e.Part, e.Ref, e.Found, e.Digest)
}

// Is makes a MismatchError equal to ErrDigestMismatch.
func (e *MismatchError) Is(target error) bool { return target == ErrDigestMismatch }

// ReplyError is a reply that is not the result of the call: an HTTP status that is not 200, a reply that is
// too large, or a body that is not the envelope of the operation.
type ReplyError struct {
	Operation  string
	HTTPStatus int
	Problem    string
}

func (e *ReplyError) Error() string {
	return fmt.Sprintf("client: %s: HTTP status %d: %s", e.Operation, e.HTTPStatus, e.Problem)
}

// call sends one operation and returns the items and the status of its envelope. `context` is the read context
// of the request, or "" for an operation with none.
func (c *Client) call(ctx context.Context, operation, readContext string, request ...jsontext.Member) (*reply, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	out, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/v1/op/"+operation, bytes.NewReader(canon.Canonical(jsontext.O(request...))))
	if err != nil {
		return nil, fmt.Errorf("client: %s: %w", operation, err)
	}
	for name, values := range c.header {
		out.Header[name] = append([]string(nil), values...)
	}
	out.Header.Set("Content-Type", "application/json")
	response, err := c.http.Do(out)
	if err != nil {
		return nil, fmt.Errorf("client: %s: %w", operation, err)
	}
	defer response.Body.Close()
	bad := func(problem string) error { return &ReplyError{operation, response.StatusCode, problem} }
	if response.StatusCode != http.StatusOK { // NET-TRN-4: the reply has no envelope
		return nil, bad("the reply has no envelope")
	}
	if media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type")); err != nil || media != "application/json" {
		return nil, bad("the reply is not application/json")
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, c.max+1))
	if err != nil {
		return nil, fmt.Errorf("client: %s: the reply is not complete: %w", operation, err)
	}
	if int64(len(body)) > c.max {
		return nil, bad(fmt.Sprintf("the reply is larger than %d bytes", c.max))
	}
	value, formError := jsontext.Parse(body, jsontext.Strict)
	if formError != nil {
		return nil, bad("the body is not correct JSON: " + formError.Error())
	}
	r, problem := envelopeOf(value, operation, readContext)
	if problem != "" {
		return nil, bad(problem)
	}
	return r, nil
}

// reply is a checked envelope (STS-ENV-1).
type reply struct {
	operation string
	status    string
	reasons   []Reason
	context   string
	items     []item
	bad       func(problem string) error
}

type item struct {
	status  string
	reasons []Reason
	value   jsontext.Value
}

// failure returns the error of a result that is not `ok`, or nil.
func (r *reply) failure() error {
	if r.status == "ok" {
		return nil
	}
	return &StatusError{r.operation, r.status, r.reasons}
}

// statuses has the closed status set (STS-SET-1).
var statuses = map[string]bool{"ok": true, "partial": true, "not_found": true, "unresolved": true, "ambiguous": true,
	"incompatible": true, "unsupported": true, "failed": true}

// envelopeOf checks the fields of STS-ENV-1 and STS-ENV-2. A field that the client does not know has no
// effect (NET-CMP-1). The second result is the problem of a value that is not the envelope of the call.
func envelopeOf(v jsontext.Value, operation, readContext string) (*reply, string) {
	if v.Kind != jsontext.Object || text(v, "operation") != operation || text(v, "operation_profile") != kinds.BaseProfile || !v.Has("context") {
		return nil, "the body is not the envelope of the operation"
	}
	r := &reply{operation: operation, context: text(v, "context")}
	r.bad = func(problem string) error { return &ReplyError{operation, http.StatusOK, problem} }
	var problem string
	if r.status, r.reasons, problem = outcome(v); problem != "" {
		return nil, problem
	}
	if readContext != "" && r.context != readContext && (r.status == "ok" || r.status == "partial") { // CTX-OPN-3
		return nil, "the envelope has a different read context"
	}
	items, has := v.Get("items")
	if !has {
		return r, ""
	}
	if items.Kind != jsontext.Array {
		return nil, "the items are not a list"
	}
	for _, i := range items.Arr {
		status, reasons, problem := outcome(i)
		switch {
		case problem != "":
			return nil, "an item: " + problem
		case status == "partial", r.status == "ok" && status != "ok": // STS-SET-1, STS-ENV-3 rule 4
			return nil, "the status of an item does not agree with the envelope"
		}
		r.items = append(r.items, item{status, reasons, i})
	}
	return r, ""
}

// outcome returns the status and the reasons of an envelope or of an item (STS-RSN-1, STS-RSN-2).
func outcome(v jsontext.Value) (string, []Reason, string) {
	status := text(v, "status")
	list, has := v.Get("reasons")
	if v.Kind != jsontext.Object || !statuses[status] || !has || list.Kind != jsontext.Array {
		return "", nil, "the status or the reasons are not correct"
	}
	if (status == "ok") != (len(list.Arr) == 0) {
		return "", nil, "the reasons do not agree with the status"
	}
	var reasons []Reason
	for _, r := range list.Arr {
		code := text(r, "code")
		if code == "" {
			return "", nil, "a reason has no code"
		}
		reasons = append(reasons, Reason{code, texts(r, "refs"), texts(r, "capabilities")})
	}
	return status, reasons, ""
}

// text returns the string of a field of an object, or "".
func text(v jsontext.Value, name string) string {
	if v.Kind != jsontext.Object {
		return ""
	}
	value, _ := v.Get(name)
	out, _ := value.Text()
	return out
}

func texts(v jsontext.Value, name string) []string {
	list, _ := v.Get(name)
	var out []string
	for _, entry := range list.Arr {
		if s, ok := entry.Text(); ok {
			out = append(out, s)
		}
	}
	return out
}

// OpenRequest is the request of OpenContext (CTX-OPN-1). It has one or more roots or heads.
type OpenRequest struct {
	Roots []string // references
	Heads []string // collection names (CTX-VIW-2)
	// Life is the declared life of the context, in full seconds (CTX-LIF-1). Zero is no time limit. A client
	// that can stop before CloseContext sets it.
	Life time.Duration
}

// ReadContext is an open read context.
type ReadContext struct {
	ID string
	// Roots has the snapshot or the unit of each root and then of each head, in the order of the request.
	Roots []string
}

// OpenContext opens a read context.
func (c *Client) OpenContext(ctx context.Context, request OpenRequest) (*ReadContext, error) {
	var fields []jsontext.Member
	if len(request.Roots) > 0 {
		fields = append(fields, jsontext.M("roots", jsontext.Strings(request.Roots)))
	}
	if len(request.Heads) > 0 {
		fields = append(fields, jsontext.M("heads", jsontext.Strings(request.Heads)))
	}
	if request.Life != 0 {
		if request.Life < time.Second || request.Life%time.Second != 0 {
			return nil, errors.New("client: the life of a read context is a number of full seconds")
		}
		fields = append(fields, jsontext.M("life", jsontext.N(float64(request.Life/time.Second))))
	}
	r, err := c.call(ctx, "open_context", "", fields...)
	if err != nil {
		return nil, err
	}
	if err := r.failure(); err != nil {
		return nil, err
	}
	if r.context == "" || len(r.items) != len(request.Roots)+len(request.Heads) {
		return nil, r.bad("the result does not have the read context and one item for each root")
	}
	out := &ReadContext{ID: r.context}
	for n, i := range r.items {
		ref := text(i.value, "ref")
		if !jsontext.IsDigest(ref) || (n < len(request.Roots) && ref != request.Roots[n]) {
			return nil, r.bad("a root of the read context is not the root of the request")
		}
		out.Roots = append(out.Roots, ref)
	}
	return out, nil
}

// CloseContext ends a read context (CTX-LIF-3).
func (c *Client) CloseContext(ctx context.Context, readContext string) error {
	r, err := c.call(ctx, "close_context", readContext, jsontext.M("context", jsontext.S(readContext)))
	if err != nil {
		return err
	}
	return r.failure()
}

// ListRequest is the request of ListItems (DSC-LST-1).
type ListRequest struct {
	Context    string
	Kinds      []string
	LogicalIDs []string
	// Filter is the JSON text of a filter (DSC-FLT-8), or empty for no filter.
	Filter []byte
	Offset int64
	Limit  int64 // zero is no limit
}

// ListItem is the location of one object (DSC-LOC-1). It is not a value: Read gives the object. An item with a
// failed filter check has only a status and reasons (DSC-FLT-5).
type ListItem struct {
	Status    string
	Reasons   []Reason
	Ref       string
	Kind      string
	LogicalID string // "" for an object with no logical ID
}

// ListItems lists the objects of a read context. If the status of the result is `partial`, it returns the items
// and also a *StatusError: the reason `bounds_reached` tells that more items follow, and `items_not_ok` tells that
// the store cannot tell if an object applies (DSC-FLT-6). With each other error, it returns no items.
func (c *Client) ListItems(ctx context.Context, request ListRequest) ([]ListItem, error) {
	fields := []jsontext.Member{jsontext.M("context", jsontext.S(request.Context))}
	if len(request.Kinds) > 0 {
		fields = append(fields, jsontext.M("kinds", jsontext.Strings(request.Kinds)))
	}
	if len(request.LogicalIDs) > 0 {
		fields = append(fields, jsontext.M("logical_ids", jsontext.Strings(request.LogicalIDs)))
	}
	if len(request.Filter) > 0 {
		filter, err := jsontext.Parse(request.Filter, jsontext.Strict)
		if err != nil {
			return nil, fmt.Errorf("client: the filter is not correct JSON: %w", err)
		}
		fields = append(fields, jsontext.M("filter", filter))
	}
	if request.Offset != 0 {
		fields = append(fields, jsontext.M("offset", jsontext.N(float64(request.Offset))))
	}
	if request.Limit != 0 {
		fields = append(fields, jsontext.M("limit", jsontext.N(float64(request.Limit))))
	}
	r, err := c.call(ctx, "list_items", request.Context, fields...)
	if err != nil {
		return nil, err
	}
	if r.status != "ok" && r.status != "partial" {
		return nil, r.failure()
	}
	out := make([]ListItem, 0, len(r.items))
	for _, i := range r.items {
		entry := ListItem{Status: i.status, Reasons: i.reasons}
		if i.status == "ok" {
			logical, has := i.value.Get("logical_id")
			entry.Ref, entry.Kind, entry.LogicalID = text(i.value, "ref"), text(i.value, "kind"), logical.Str
			if !jsontext.IsDigest(entry.Ref) || entry.Kind == "" || !has || (logical.Kind != jsontext.String && logical.Kind != jsontext.Null) {
				return nil, r.bad("an item does not have the fields of a listing")
			}
		}
		out = append(out, entry)
	}
	return out, r.failure()
}

// Object is one object whose content agrees with its reference.
type Object struct {
	Ref  string
	Kind string
	// Descriptor is the canonical form of the descriptor (IDN-CAN-1). Its SHA-256 digest is Ref.
	Descriptor []byte
	// Payload has the bytes of the field `payload` of the descriptor. HasPayload is false for a descriptor with
	// no such field.
	Payload    []byte
	HasPayload bool
}

// Read reads one object of a read context, with all its payload bytes (CRD-READ-1). It checks the digest of the
// descriptor, and the size and the digest of the payload. A mismatch gives a *MismatchError and no value. The
// client has no selector, because it cannot check a part of a payload against a digest.
func (c *Client) Read(ctx context.Context, readContext, ref string) (*Object, error) {
	r, err := c.call(ctx, "read", readContext, jsontext.M("context", jsontext.S(readContext)), jsontext.M("ref", jsontext.S(ref)))
	if err != nil {
		return nil, err
	}
	if err := r.failure(); err != nil {
		return nil, err
	}
	if len(r.items) != 1 || text(r.items[0].value, "ref") != ref {
		return nil, r.bad("the result is not the object of the request")
	}
	return objectOf(r, r.items[0].value, ref)
}

// objectOf checks the item of CRD-READ-3 against its reference.
func objectOf(r *reply, v jsontext.Value, ref string) (*Object, error) {
	descriptor, _ := v.Get("descriptor")
	if descriptor.Kind != jsontext.Object {
		return nil, r.bad("the item has no descriptor")
	}
	out := &Object{Ref: ref, Kind: text(descriptor, "kind"), Descriptor: canon.Canonical(descriptor)}
	if found := jsontext.Digest(out.Descriptor); found != ref {
		return nil, &MismatchError{Ref: ref, Part: "descriptor", Digest: ref, Found: found}
	}
	if text(v, "kind") != out.Kind {
		return nil, r.bad("the kind of the item is not the kind of the descriptor")
	}
	payload, has := descriptor.Get("payload")
	data, _ := v.Get("data")
	if !has {
		if data.Kind != jsontext.Null {
			return nil, r.bad("the item has bytes, and the descriptor has no payload")
		}
		return out, nil
	}
	encoded, isText := data.Text()
	content, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if !isText || err != nil {
		return nil, r.bad("the item does not have the bytes of the payload")
	}
	digest := text(payload, "digest")
	if found := jsontext.Digest(content); found != digest {
		return nil, &MismatchError{Ref: ref, Part: "payload", Digest: digest, Found: found}
	}
	size, _ := payload.Get("size")
	if n, ok := size.Int(); !ok || n != int64(len(content)) {
		return nil, r.bad("the size of the payload is not the size of the descriptor")
	}
	out.Payload, out.HasPayload = content, true
	return out, nil
}

// Publication is one record of a head update (PUB-LOG-2).
type Publication struct {
	Candidate    string
	Receipt      string
	Activation   string // "" if the request had no activation
	PreviousHead string // "" if the collection had no head
	Head         string
}

// Publications returns the publications of a collection, in the order of the head updates (PUB-LOG-3). A
// collection with no publication gives an empty list and no error.
func (c *Client) Publications(ctx context.Context, collection string) ([]Publication, error) {
	r, err := c.call(ctx, "publications", "", jsontext.M("collection", jsontext.S(collection)))
	if err != nil {
		return nil, err
	}
	if err := r.failure(); err != nil {
		return nil, err
	}
	out := make([]Publication, 0, len(r.items))
	for _, i := range r.items {
		var p Publication
		for _, field := range []struct {
			name     string
			to       *string
			optional bool
		}{{"candidate", &p.Candidate, false}, {"receipt", &p.Receipt, false}, {"activation", &p.Activation, true},
			{"previous_head", &p.PreviousHead, true}, {"head", &p.Head, false}} {
			value, has := i.value.Get(field.name)
			if has && field.optional && value.Kind == jsontext.Null {
				continue
			}
			if !jsontext.IsDigest(value.Str) || value.Kind != jsontext.String {
				return nil, r.bad("a publication does not have the field " + field.name)
			}
			*field.to = value.Str
		}
		out = append(out, p)
	}
	return out, nil
}
