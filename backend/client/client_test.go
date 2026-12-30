package client_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mohanraj00/aavanam/backend/api"
	"github.com/mohanraj00/aavanam/backend/client"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// desk is a library desk server: the read handler of a store in memory with two published books of the
// collection `catalog`.
type desk struct {
	t          *testing.T
	store      *ops.Store
	handler    http.Handler
	snapshot   string
	harbor     string // the book `book/harbor`, which starts in 2025
	river      string // the book `book/river`, which starts in 2026
	unit       string // an object with no payload
	candidate  string
	receipt    string
	harborText string
}

type object = map[string]any

func digest(text string) string { return jsontext.Digest([]byte(text)) }

func (d *desk) write(operation string, request object) object {
	d.t.Helper()
	body, err := json.Marshal(request)
	if err != nil {
		d.t.Fatal(err)
	}
	var out object
	if err := json.Unmarshal(d.store.Call(context.Background(), jsontext.S(operation), body).JSON(), &out); err != nil {
		d.t.Fatal(err)
	}
	if out["status"] != "ok" {
		d.t.Fatalf("%s: %v", operation, out)
	}
	return out["items"].([]any)[0].(object)
}

func (d *desk) put(kind string, fields object, text string) string {
	d.t.Helper()
	descriptor, payloads := object{"descriptor_profile": "aavanam/base/v1", "kind": kind}, object{}
	for name, value := range fields {
		descriptor[name] = value
	}
	if text != "" {
		descriptor["payload"] = object{"digest": digest(text), "media_type": "text/plain", "size": len(text)}
		payloads[digest(text)] = base64.StdEncoding.EncodeToString([]byte(text))
	}
	encoded, err := json.Marshal(descriptor)
	if err != nil {
		d.t.Fatal(err)
	}
	return d.write("put", object{"descriptors": []string{string(encoded)}, "payloads": payloads})["ref"].(string)
}

func open(t *testing.T) *desk {
	d := &desk{t: t, store: ops.New(ops.Writer, memstore.New(), api.Registry()), harborText: "Harbor Lights, shelf 4\n"}
	d.store.Accept("sample-policy", func(context.Context, string, string, string) ops.Decision { return ops.Accepted })
	d.handler = api.Read(api.Config{Store: func() *ops.Store { return d.store }})
	d.harbor = d.put("artifact", object{"artifact_type": "sample/book/v1", "logical_id": "book/harbor"}, d.harborText)
	d.river = d.put("artifact", object{"artifact_type": "sample/book/v1", "logical_id": "book/river"}, "River Maps, shelf 9\n")
	var overlays []string
	for ref, year := range map[string]string{d.harbor: "2025", d.river: "2026"} {
		overlays = append(overlays, d.put("overlay", object{"subject": ref, "origin": "sample/desk/v1",
			"values": object{"from": year + "-01-01", "until": year + "-12-31"}}, ""))
	}
	set := d.put("overlay-set", object{"members": overlays}, "")
	bindings := d.put("binding-set", object{"bindings": object{"harbor": d.harbor, "river": d.river}}, "")
	d.unit = d.put("knowledge-unit", object{"binding_set": bindings, "logical_id": "unit/shelves"}, "")
	d.snapshot = d.write("create_snapshot", object{"collection": "catalog", "units": []string{d.unit}, "overlay_sets": []string{set}})["ref"].(string)
	d.candidate = d.write("create_candidate", object{"snapshot": d.snapshot, "policy": "sample-policy", "expected_head": nil})["candidate"].(string)
	d.receipt = d.put("receipt", object{"producer": "sample/desk/v1"}, "accepted\n")
	d.write("publish", object{"candidate": d.candidate, "receipt": d.receipt})
	return d
}

// connect returns a client of the handler. `change` can change each reply, as a faulty server does.
func connect(t *testing.T, handler http.Handler, change func(operation string, body []byte) []byte, options ...func(*client.Config)) *client.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if change == nil {
			handler.ServeHTTP(w, r)
			return
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, r)
		w.Header().Set("Content-Type", recorder.Header().Get("Content-Type"))
		w.WriteHeader(recorder.Code)
		_, _ = w.Write(change(filepath.Base(r.URL.Path), recorder.Body.Bytes()))
	}))
	t.Cleanup(server.Close)
	config := client.Config{URL: server.URL}
	for _, option := range options {
		option(&config)
	}
	c, err := client.New(config)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (d *desk) context(c *client.Client) string {
	d.t.Helper()
	opened, err := c.OpenContext(context.Background(), client.OpenRequest{Heads: []string{"catalog"}, Life: time.Minute})
	if err != nil {
		d.t.Fatal(err)
	}
	if !reflect.DeepEqual(opened.Roots, []string{d.snapshot}) {
		d.t.Fatalf("roots %v", opened.Roots)
	}
	return opened.ID
}

const in2025 = `{"ranges":[{"type":"date","lower":"from","upper":"until","match":"contains","value":"2025-06-01"}]}`

// Each operation of the client against the read handler (issue #330, criterion 1).
func TestTheOperations(t *testing.T) {
	d, ctx := open(t), context.Background()
	c := connect(t, d.handler, nil)
	id := d.context(c)

	items, err := c.ListItems(ctx, client.ListRequest{Context: id, Kinds: []string{"artifact"}, LogicalIDs: []string{"book/harbor", "book/river"},
		Filter: []byte(in2025)})
	if err != nil || !reflect.DeepEqual(items, []client.ListItem{{Status: "ok", Ref: d.harbor, Kind: "artifact", LogicalID: "book/harbor"}}) {
		t.Fatalf("list: %v %v", items, err)
	}
	book, err := c.Read(ctx, id, items[0].Ref)
	if err != nil || string(book.Payload) != d.harborText || !book.HasPayload || book.Kind != "artifact" || jsontext.Digest(book.Descriptor) != d.harbor {
		t.Fatalf("read: %+v %v", book, err)
	}
	unit, err := c.Read(ctx, id, d.unit)
	if err != nil || unit.HasPayload || unit.Payload != nil || jsontext.Digest(unit.Descriptor) != d.unit {
		t.Fatalf("an object with no payload: %+v %v", unit, err)
	}
	log, err := c.Publications(ctx, "catalog")
	if want := []client.Publication{{Candidate: d.candidate, Receipt: d.receipt, Head: d.snapshot}}; err != nil || !reflect.DeepEqual(log, want) {
		t.Fatalf("publications: %v %v", log, err)
	}
	if log, err = c.Publications(ctx, "journals"); err != nil || log == nil || len(log) != 0 {
		t.Fatalf("a collection with no publication: %v %v", log, err)
	}
	if err := c.CloseContext(ctx, id); err != nil {
		t.Fatal(err)
	}
	_, err = c.Read(ctx, id, d.harbor)
	refused(t, err, "failed", "context_expired")
}

func refused(t *testing.T, err error, status, code string) {
	t.Helper()
	var found *client.StatusError
	if !errors.As(err, &found) || found.Status != status || !found.Has(code) {
		t.Fatalf("the error is %v, not %s with %s", err, status, code)
	}
}

// A closed status stays the status of the server, and the result is not an empty value (STS-SET-2).
func TestAStatusThatIsNotOKIsAnError(t *testing.T) {
	d, ctx := open(t), context.Background()
	c := connect(t, d.handler, nil)
	id := d.context(c)
	absent := digest("no object")

	opened, err := c.OpenContext(ctx, client.OpenRequest{Heads: []string{"catalog", "journals"}})
	refused(t, err, "unresolved", "no_head")
	if opened != nil {
		t.Fatal("a refused open gives a context")
	}
	book, err := c.Read(ctx, id, absent)
	refused(t, err, "not_found", "unknown_ref")
	if book != nil {
		t.Fatal("a missing object gives a value")
	}
	_, err = c.Read(ctx, id, d.receipt)
	refused(t, err, "not_found", "not_in_context")
	items, err := c.ListItems(ctx, client.ListRequest{Context: id, Kinds: []string{"no-kind"}})
	refused(t, err, "unsupported", "unknown_kind")
	if items != nil {
		t.Fatal("a refused listing gives items")
	}

	// `partial` gives the items and the error (STS-ENV-3).
	items, err = c.ListItems(ctx, client.ListRequest{Context: id, Kinds: []string{"artifact"}, Limit: 1})
	refused(t, err, "partial", "bounds_reached")
	if len(items) != 1 {
		t.Fatalf("the page has %d items", len(items))
	}
	rest, err := c.ListItems(ctx, client.ListRequest{Context: id, Kinds: []string{"artifact"}, Limit: 1, Offset: 1})
	if err != nil || len(rest) != 1 || rest[0].Ref == items[0].Ref {
		t.Fatalf("the last page: %v %v", rest, err)
	}
	all, err := c.ListItems(ctx, client.ListRequest{Context: id, Kinds: []string{"artifact", "knowledge-unit"}, Filter: []byte(in2025)})
	refused(t, err, "partial", "items_not_ok")
	if len(all) != 2 || all[1].Status != "unresolved" || all[1].Reasons[0].Code != "no_metadata" || all[1].Ref != "" {
		t.Fatalf("a failed filter check: %+v", all)
	}

	// A server that does not have the operation (NET-SCP-2, NET-CMP-2).
	old := connect(t, d.handler, func(operation string, _ []byte) []byte {
		return []byte(`{"context":null,"items":[],"operation":"` + operation + `","operation_profile":"aavanam/base/v1",` +
			`"reasons":[{"capabilities":[],"code":"unsupported_operation","refs":[]}],"status":"unsupported"}`)
	})
	_, err = old.Publications(ctx, "catalog")
	refused(t, err, "unsupported", "unsupported_operation")
}

// A planted change of the content gives digest_mismatch and no value (criterion 2). The same client with no
// change reads the object, so each refusal has its positive pair.
func TestAPlantedChangeIsRefused(t *testing.T) {
	d, ctx := open(t), context.Background()
	encoded := base64.StdEncoding.EncodeToString([]byte(d.harborText))
	changed := base64.StdEncoding.EncodeToString([]byte(strings.Replace(d.harborText, "4", "5", 1)))
	river, err := connect(t, d.handler, nil).Read(ctx, d.context(connect(t, d.handler, nil)), d.river)
	if err != nil {
		t.Fatal(err)
	}
	for name, plant := range map[string]struct{ old, new, part string }{
		"no change":                   {"", "", ""},
		"a payload byte":              {encoded, changed, "payload"},
		"a payload of no bytes":       {encoded, "", "payload"},
		"a descriptor value":          {`"logical_id":"book/harbor"`, `"logical_id":"book/harbour"`, "descriptor"},
		"a new descriptor field":      {`"artifact_type":`, `"added":1,"artifact_type":`, "descriptor"},
		"the payload digest":          {digest(d.harborText), digest("x"), "descriptor"},
		"the content of another book": {"", string(river.Descriptor), "descriptor"},
	} {
		t.Run(name, func(t *testing.T) {
			planted := false
			c := connect(t, d.handler, func(operation string, body []byte) []byte {
				if operation != "read" || plant.part == "" {
					return body
				}
				planted = true
				if plant.old == "" {
					var reply map[string]any
					if err := json.Unmarshal(body, &reply); err != nil {
						t.Error(err)
					}
					reply["items"].([]any)[0].(object)["descriptor"] = json.RawMessage(plant.new)
					out, _ := json.Marshal(reply)
					return out
				}
				if !bytes.Contains(body, []byte(plant.old)) {
					t.Errorf("the reply does not have %s", plant.old)
				}
				return bytes.Replace(body, []byte(plant.old), []byte(plant.new), 1)
			})
			book, err := c.Read(ctx, d.context(c), d.harbor)
			if plant.part == "" {
				if err != nil || string(book.Payload) != d.harborText {
					t.Fatalf("%v %v", book, err)
				}
				return
			}
			var found *client.MismatchError
			if !planted || !errors.Is(err, client.ErrDigestMismatch) || !errors.As(err, &found) || found.Part != plant.part || found.Ref != d.harbor {
				t.Fatalf("the error is %v", err)
			}
			if book != nil || !strings.Contains(err.Error(), "digest_mismatch") {
				t.Fatalf("a changed object gives a value: %v %v", book, err)
			}
		})
	}
}

// A reply that is not the result of the call gives a ReplyError and no value.
func TestAReplyThatIsNotTheResult(t *testing.T) {
	d, ctx := open(t), context.Background()
	id := d.context(connect(t, d.handler, nil))
	replace := func(old, new string) func(string, []byte) []byte {
		return func(_ string, body []byte) []byte {
			if !bytes.Contains(body, []byte(old)) {
				t.Errorf("the reply does not have %s", old)
			}
			return bytes.Replace(body, []byte(old), []byte(new), 1)
		}
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(d.harborText))
	for name, change := range map[string]func(string, []byte) []byte{
		"not JSON":                func(string, []byte) []byte { return []byte("ok") },
		"no body":                 func(string, []byte) []byte { return nil },
		"a duplicate key":         replace(`"status":"ok"`, `"status":"ok","status":"ok"`),
		"a different operation":   replace(`"operation":"read"`, `"operation":"get"`),
		"a different profile":     replace(`"operation_profile":"aavanam/base/v1"`, `"operation_profile":"aavanam/base/v2"`),
		"a different context":     replace(`"context":"`+id, `"context":"x`+id),
		"an unknown status":       replace(`"status":"ok"`, `"status":"good"`),
		"a status with no reason": replace(`"status":"ok"`, `"status":"failed"`),
		"no items": func(string, []byte) []byte {
			return []byte(`{"context":"` + id + `","items":[],"operation":"read","operation_profile":"aavanam/base/v1","reasons":[],"status":"ok"}`)
		},
		"the object of a different ref": replace(`"ref":"`+d.harbor, `"ref":"`+d.river),
		"no payload bytes":              replace(`"data":"`+encoded+`"`, `"data":null`),
		"bytes that are not base64":     replace(encoded, "*"),
		"a different kind":              replace(`"kind":"artifact","reasons"`, `"kind":"schema","reasons"`),
	} {
		t.Run(name, func(t *testing.T) {
			book, err := connect(t, d.handler, change).Read(ctx, id, d.harbor)
			var found *client.ReplyError
			if book != nil || !errors.As(err, &found) || found.HTTPStatus != http.StatusOK {
				t.Fatalf("%v %v", book, err)
			}
		})
	}
	// The items of a `partial` result also come from the read context of the request (CTX-OPN-3).
	for name, change := range map[string]func(string, []byte) []byte{
		"partial of a different context": replace(`"context":"`+id+`"`, `"context":"x`+id+`"`),
		"partial with no context":        replace(`"context":"`+id+`"`, `"context":null`),
	} {
		t.Run(name, func(t *testing.T) {
			items, err := connect(t, d.handler, change).ListItems(ctx, client.ListRequest{Context: id, Kinds: []string{"artifact"}, Limit: 1})
			var found *client.ReplyError
			if items != nil || !errors.As(err, &found) || found.HTTPStatus != http.StatusOK {
				t.Fatalf("%v %v", items, err)
			}
		})
	}
	// NET-CMP-1: a field that the client does not know has no effect.
	c := connect(t, d.handler, replace(`{"context"`, `{"added":[1],"context"`))
	if _, err := c.Read(ctx, id, d.harbor); err != nil {
		t.Fatal(err)
	}
}

func TestAnHTTPStatusThatIsNot200(t *testing.T) {
	d, ctx := open(t), context.Background()
	reached := 0
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached++
		d.handler.ServeHTTP(w, r)
	}))
	defer target.Close()
	for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect, http.StatusUnauthorized,
		http.StatusRequestEntityTooLarge, http.StatusInternalServerError} {
		c := connect(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", target.URL+r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"context":null,"items":[],"operation":"publications","operation_profile":"aavanam/base/v1","reasons":[],"status":"ok"}`)
		}), nil)
		_, err := c.Publications(ctx, "catalog")
		var found *client.ReplyError
		if !errors.As(err, &found) || found.HTTPStatus != status {
			t.Errorf("%d: %v", status, err)
		}
	}
	if reached != 0 {
		t.Error("the client followed a redirect")
	}
}

func TestTheLimits(t *testing.T) {
	d, ctx := open(t), context.Background()
	id, size := d.context(connect(t, d.handler, nil)), 0
	measure := func(_ string, body []byte) []byte { size = len(body); return body }
	if _, err := connect(t, d.handler, measure).Read(ctx, id, d.harbor); err != nil {
		t.Fatal(err)
	}
	limit := func(n int) func(*client.Config) { return func(c *client.Config) { c.MaxReplyBytes = int64(n) } }
	if _, err := connect(t, d.handler, nil, limit(size)).Read(ctx, id, d.harbor); err != nil {
		t.Fatalf("a reply of exactly the limit: %v", err)
	}
	_, err := connect(t, d.handler, nil, limit(size-1)).Read(ctx, id, d.harbor)
	var found *client.ReplyError
	if !errors.As(err, &found) || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("a large reply: %v", err)
	}

	// The time limit is for the full call: this server sends the head, and then no body.
	stop := make(chan struct{})
	slow := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.(http.Flusher).Flush()
		<-stop
	})
	c := connect(t, slow, nil, func(c *client.Config) { c.Timeout = 50 * time.Millisecond })
	_, err = c.Read(ctx, id, d.harbor)
	close(stop)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a slow reply: %v", err)
	}
}

// The caller gives the transport and the headers (criterion 3 of the capability).
func TestTheTransportAndTheHeaders(t *testing.T) {
	d, ctx := open(t), context.Background()
	folder, err := os.MkdirTemp("", "desk") // a short path: a Unix socket has a limit of the length
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(folder)
	path := filepath.Join(folder, "read.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Path+" "+r.Header.Get("Authorization"))
		d.handler.ServeHTTP(w, r)
	})}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()
	header := http.Header{"Authorization": {"Bearer desk-test"}}
	c, err := client.New(client.Config{URL: "http://localhost", Transport: client.UnixTransport(path), Header: header})
	if err != nil {
		t.Fatal(err)
	}
	header.Set("Authorization", "changed")
	if _, err := c.Publications(ctx, "catalog"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(seen, []string{"/v1/op/publications Bearer desk-test"}) {
		t.Fatalf("the server got %v", seen)
	}
}

// The page has the text of the example that this package compiles and runs.
func TestThePageHasTheExample(t *testing.T) {
	source, err := os.ReadFile("example_test.go")
	if err != nil {
		t.Fatal(err)
	}
	page, err := os.ReadFile("../../docs/how-to/read-from-go.md")
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(string(page), "```go\n")[1:]
	if len(parts) != 2 {
		t.Fatalf("the page has %d Go parts", len(parts))
	}
	for _, part := range parts {
		code, _, _ := strings.Cut(part, "```")
		if !strings.Contains(string(source), code) {
			t.Errorf("the example does not have this part of the page:\n%s", code)
		}
	}
}

func TestTheConfiguration(t *testing.T) {
	for _, config := range []client.Config{{}, {URL: "ftp://desk"}, {URL: "http://"}, {URL: "http://u:p@desk"}, {URL: "http://desk?a=b"},
		{URL: "http://desk", Timeout: -1}, {URL: "http://desk", MaxReplyBytes: -1}, {URL: "http://u:secret@desk\x00"}} {
		if c, err := client.New(config); err == nil || c != nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%+v: %v", config, err)
		}
	}
	c, err := client.New(client.Config{URL: "http://127.0.0.1:1/desk/"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.OpenContext(context.Background(), client.OpenRequest{Heads: []string{"catalog"}, Life: time.Millisecond}); err == nil {
		t.Error("a life that is not a number of full seconds")
	}
	if _, err := c.ListItems(context.Background(), client.ListRequest{Filter: []byte("{")}); err == nil || !strings.Contains(err.Error(), "filter") {
		t.Errorf("a filter that is not JSON: %v", err)
	}
}
