// Package user has the operations of the user store profile (document 28): the changed records of one user, with an
// erase. It is separate from the operations of a knowledge store (USR-PRF-1). A Storage keeps the records.
package user

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"slices"
	"time"

	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// Store is one user store.
type Store struct {
	Storage Storage
	// Clock is the store clock of a grant (USR-WRT-2). Nil is the system clock.
	Clock func() time.Time
	// Debug lets a panic that is not a refusal or a storage fault continue, for tests.
	Debug bool
}

// result is the part of an envelope that an operation gives.
type result struct {
	status  string
	reasons []envelope.Reason
	items   []envelope.Item
	fields  []jsontext.Member
}

// call is one call in its transaction.
type call struct {
	tx      Tx
	head    Head
	now     float64
	request jsontext.Value
}

type handler func(c *call) result

var reads = map[string]handler{
	"user_info": info, "user_get": get, "user_list": listKeys, "user_request": request, "user_requests": requests,
	"user_erases": erases, "user_export": func(c *call) result { return export(c, bodyLimit) },
}

var writes = map[string]handler{
	"user_acquire": acquire, "user_release": release, "user_intent": intent, "user_commit": commit, "user_ack": ack,
	"user_restore": func(c *call) result { return restore(c, bodyLimit) }, "user_supersede": supersede,
}

// ofWriter has the operations of the writer role. user_intent is one only if it has a grant (USR-WRT-5).
var ofWriter = []string{"user_acquire", "user_release", "user_commit", "user_ack"}

// RandomID returns 128 random bits, for a store ID, the ID of a generation and a grant (USR-ID-1, USR-ID-2, USR-WRT-1).
func RandomID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // it never gives an error
	return hex.EncodeToString(b)
}

// NewHead returns the head of a new store (USR-ID-1 to USR-ID-3).
func NewHead() Head {
	return Head{StoreID: RandomID(), Generation: Generation{Number: 1, ID: RandomID()}}
}

// Call runs one operation and returns its envelope. The request is a JSON text.
func (s *Store) Call(ctx context.Context, operation jsontext.Value, requestText []byte) envelope.Envelope {
	name, _ := operation.Text()
	handle, write := writes[name], true
	if handle == nil {
		handle, write = reads[name], false
	}
	if handle == nil {
		return other(operation, name)
	}
	value, formError := jsontext.Parse(requestText, jsontext.Lenient)
	var out result
	var head Head
	cleanup := Pending
	failure := s.guard(func() {
		run := s.Storage.View
		if write {
			run = s.Storage.Update
		}
		run(ctx, func(tx Tx) {
			c := &call{tx: tx, head: tx.Head(), request: value}
			if slices.Contains(ofWriter, name) || name == "user_intent" && value.Has("grant") {
				c.now = s.seconds()
				c.endLife()
			}
			// An operation makes each check before its first write. Thus a refusal writes only the end of a life (USR-WRT-5).
			out = answer(c, handle, name, formError)
			head = c.head
			if t, ok := tx.(Cleaner); ok {
				cleanup = t.Cleanup()
			}
		})
	})
	e := envelope.New(operation, out.status, out.reasons...).WithItems(out.items)
	e.Profile = kinds.UserProfile
	if failure != nil {
		e.Status, e.Reasons = failure.Status, failure.Reasons
		e.Items = nil
		e.Fields = []jsontext.Member{jsontext.M("store_id", jsontext.Value{}), jsontext.M("generation", jsontext.Value{}),
			jsontext.M("sequence", jsontext.Value{})}
		if cleans(name) {
			e.Fields = append(e.Fields, jsontext.M("cleanup", jsontext.Value{}))
		}
		return e
	}
	e.Fields = append([]jsontext.Member{jsontext.M("store_id", jsontext.S(head.StoreID)),
		jsontext.M("generation", generationValue(head.Generation)), jsontext.M("sequence", integer(head.Sequence))}, out.fields...)
	if cleans(name) {
		e.Fields = append(e.Fields, jsontext.M("cleanup", jsontext.S(cleanup)))
	}
	return e
}

// cleans tells if the result of an operation has the field `cleanup` (USR-SEA-7).
func cleans(name string) bool {
	return name == "user_info" || name == "user_commit" || name == "user_restore"
}

// guard runs f and returns the failure of a storage fault or of a defect (STS-MAL-1).
func (s *Store) guard(f func()) (failure *envelope.Failure) {
	defer func() {
		switch p := recover().(type) {
		case nil:
		case *ops.Fault:
			failure = ops.FaultFailure(p)
		default:
			if s.Debug {
				panic(p)
			}
			failure = envelope.Fail("storage_error")
		}
	}()
	f()
	return nil
}

// answer checks the form of the request and runs the operation.
func answer(c *call, handle handler, name string, formError *jsontext.FormError) (out result) {
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		refusal, ok := p.(*envelope.Failure)
		if !ok {
			panic(p)
		}
		out = result{status: refusal.Status, reasons: refusal.Reasons}
	}()
	if formError != nil {
		ops.Fail(formError.Codes...)
	}
	if c.request.Kind != jsontext.Object {
		ops.Fail("field_type")
	}
	if code := check(c.request, forms[name]); code != "" {
		ops.Fail(code)
	}
	if c.head.Superseded.Number > 0 && slices.Contains([]string{"user_acquire", "user_intent", "user_commit", "user_ack"}, name) {
		ops.Fail("store_superseded") // USR-WRT-7
	}
	return handle(c)
}

// other is the result of an operation that is not in the table of the profile (USR-PRF-4).
func other(operation jsontext.Value, name string) envelope.Envelope {
	why := envelope.R("unsupported_role")
	profile, reserved := ops.Reserved[name]
	switch {
	case operation.Kind != jsontext.String:
		operation, why = jsontext.Value{}, envelope.R("unsupported_operation")
	case reserved:
		why = envelope.Reason{Code: "reserved_profile", Capabilities: []string{profile}}
	case !ops.Known(name):
		why = envelope.R("unsupported_operation")
	case len(name) > 9 && name[:9] == "producer_":
		why = envelope.R("producer_section_absent")
	}
	e := envelope.New(operation, "unsupported", why).WithItems(nil)
	e.Profile = kinds.UserProfile
	return e
}

func (s *Store) seconds() float64 {
	now := time.Now()
	if s.Clock != nil {
		now = s.Clock()
	}
	return float64(now.UnixMicro()) / 1e6
}

// The writer role

// endLife records the end of a life. If the clock is before the start of the life, the life starts again (USR-WRT-5).
func (c *call) endLife() {
	switch {
	case c.head.Writer == "":
		return
	case c.head.Start+float64(c.head.Life) <= c.now:
		c.head.Writer, c.head.Start, c.head.Life = "", 0, 0
	case c.head.Start > c.now:
		c.head.Start = c.now
	default:
		return
	}
	c.tx.SetHead(c.head)
}

// hold checks that the grant of the request has the role (USR-WRT-4).
func (c *call) hold() {
	if c.head.Writer == "" || c.head.Writer != c.text("grant") {
		ops.Fail("writer_lost")
	}
}

func acquire(c *call) result {
	grant := c.text("grant")
	switch {
	case grant != "":
		c.hold() // USR-WRT-3
	case c.head.Writer != "":
		ops.Fail("writer_busy")
	default:
		grant = RandomID()
	}
	c.head.Writer, c.head.Start, c.head.Life = grant, c.now, c.integer("life", 0)
	c.tx.SetHead(c.head)
	return done(nil, jsontext.M("grant", jsontext.S(grant)))
}

func release(c *call) result {
	c.hold()
	c.head.Writer, c.head.Start, c.head.Life = "", 0, 0
	c.tx.SetHead(c.head)
	return done(nil)
}

// supersede is `user_supersede` (USR-WRT-7, USR-WRT-8).
func supersede(c *call) result {
	if c.text("store_id") != c.head.StoreID {
		ops.Fail("store_mismatch")
	}
	given := generationIn(c.request)
	for _, known := range []Generation{c.head.Generation, c.head.Superseded} {
		if known.Number == given.Number && known.ID != given.ID {
			ops.Fail("generation_conflict")
		}
	}
	if given.Number > max(c.head.Generation.Number, c.head.Superseded.Number) {
		c.head.Superseded = given
		c.head.Writer, c.head.Start, c.head.Life = "", 0, 0
		c.tx.SetHead(c.head)
	}
	return done(nil, c.superseded())
}

func (c *call) superseded() jsontext.Member {
	if c.head.Superseded.Number == 0 {
		return jsontext.M("superseded_by", jsontext.Value{})
	}
	return jsontext.M("superseded_by", generationValue(c.head.Superseded))
}

// The reads

func info(c *call) result {
	return done(nil, jsontext.M("last_number", integer(c.head.LastNumber)), c.superseded())
}

func get(c *call) result {
	var items []envelope.Item
	for _, read := range c.list("reads") {
		key := textOf(read, "key")
		last := c.tx.Current(key)
		number := integerOf(read, "revision", last)
		found, has := c.tx.Revision(key, number)
		switch {
		case last == 0:
			items = append(items, envelope.Refused([]string{"unknown_user_key"}))
		case !has:
			items = append(items, envelope.Refused([]string{"unknown_revision"}))
		case found.State == Erased:
			items = append(items, envelope.Refused([]string{"record_erased"}))
		default:
			items = append(items, envelope.OK(revisionFields(found)...))
		}
	}
	status, reasons := envelope.Summary(items, true)
	return result{status: status, reasons: reasons, items: items}
}

func listKeys(c *call) result {
	most := c.integer("limit", -1)
	var items []envelope.Item
	for _, r := range c.tx.List(c.text("prefix"), c.text("after"), more(most)) {
		items = append(items, envelope.OK(revisionFields(r)...))
	}
	return page(items, most)
}

func request(c *call) result {
	if len(c.request.Obj) != 1 {
		ops.Fail("field_count") // USR-REQ-6
	}
	var found Request
	var has bool
	if key := c.text("request"); key != "" {
		found, has = c.tx.Request(key)
	} else {
		found, has = c.tx.RequestNumber(c.integer("number", 0))
	}
	code := ""
	if !has {
		code = "unknown_request"
	} else if found.State == Erased {
		code = "request_erased"
	}
	if code != "" {
		item := envelope.Refused([]string{code})
		return result{status: item.Status, reasons: item.Reasons, items: []envelope.Item{item}}
	}
	return done([]envelope.Item{envelope.OK(requestFields(found)...)})
}

func requests(c *call) result {
	states := States
	if value, has := c.request.Get("states"); has {
		states = ops.Strings(value)
	}
	most := c.integer("limit", -1)
	var items []envelope.Item
	for _, r := range c.tx.Requests(states, c.integer("after", 0), more(most)) {
		items = append(items, envelope.OK(requestFields(r)...))
	}
	return page(items, most)
}

func erases(c *call) result {
	found := c.tx.Erases(c.integer("after", 0))
	most := c.integer("limit", -1)
	end := len(found)
	if most >= 0 && most < int64(end) {
		end = int(most)
		for end < len(found) && found[end].Sequence == found[end-1].Sequence {
			end++ // the full last sequence (USR-ERS-8)
		}
	}
	var items []envelope.Item
	for _, e := range found[:end] {
		items = append(items, envelope.OK(eraseFields(e)...))
	}
	if end < len(found) {
		return bounded(items)
	}
	return done(items)
}

// more is the number of rows to read for a limit: one more row shows that the limit stopped the operation.
func more(most int64) int64 {
	if most < 0 {
		return -1
	}
	return most + 1
}

func page(items []envelope.Item, most int64) result {
	if most >= 0 && int64(len(items)) > most {
		return bounded(items[:most])
	}
	return done(items)
}

func done(items []envelope.Item, fields ...jsontext.Member) result {
	return result{status: "ok", items: items, fields: fields}
}

func bounded(items []envelope.Item) result {
	return result{status: "partial", reasons: []envelope.Reason{envelope.R("bounds_reached")}, items: items}
}

// The requests

func intent(c *call) result {
	if c.request.Has("grant") {
		c.hold() // USR-REQ-10
	}
	key := c.text("request")
	given := Intent{Type: c.text("type"), Input: c.bytes("input"), Affects: c.texts("affects"), Sources: sourcesOf(c.request)}
	found, has := c.tx.Request(key)
	if !has {
		number := c.head.LastNumber + 1
		if c.integer("number", number) != number {
			ops.Fail("number_moved") // USR-REQ-9
		}
		c.checkSources(given.Sources, nil, "")
		c.checkSeals(1)
		c.head.LastNumber = number
		c.head.Sequence++
		c.tx.SetHead(c.head)
		c.tx.PutRequest(Request{Key: key, Number: number, State: Open, Intent: &given})
		return intentDone(key, number, Open, false)
	}
	if found.State == Erased {
		ops.Fail("request_erased")
	}
	if found.Intent == nil || c.integer("number", found.Number) != found.Number || !sameIntent(*found.Intent, given) {
		ops.Fail("request_conflict")
	}
	return intentDone(key, found.Number, found.State, true)
}

func intentDone(key string, number int64, state string, repeated bool) result {
	return done([]envelope.Item{envelope.OK(jsontext.M("request", jsontext.S(key)), jsontext.M("number", integer(number)),
		jsontext.M("state", jsontext.S(state)), jsontext.M("repeated", jsontext.B(repeated)))})
}

func sameIntent(a, b Intent) bool {
	return a.Type == b.Type && string(a.Input) == string(b.Input) && sameSet(a.Affects, b.Affects) && sameSet(a.Sources, b.Sources)
}

// sameSet compares two sets. Each one has no entry two times.
func sameSet[T comparable](a, b []T) bool {
	if len(a) != len(b) {
		return false
	}
	in := make(map[T]bool, len(a))
	for _, x := range a {
		in[x] = true
	}
	return !slices.ContainsFunc(b, func(x T) bool { return !in[x] })
}

func ack(c *call) result {
	c.hold()
	key := c.text("request")
	found, has := c.tx.Request(key)
	switch {
	case !has:
		ops.Fail("unknown_request")
	case found.State == Erased:
		ops.Fail("request_erased")
	case found.State == Open:
		ops.Fail("receipt_missing")
	}
	repeated := found.State == Acknowledged
	if !repeated {
		found.State = Acknowledged
		c.tx.PutRequest(found)
		c.head.Sequence++
		c.tx.SetHead(c.head)
	}
	return done([]envelope.Item{envelope.OK(jsontext.M("request", jsontext.S(key)), jsontext.M("state", jsontext.S(Acknowledged)),
		jsontext.M("repeated", jsontext.B(repeated)))})
}

// state gives the number and the state of a revision or of a request.
func (c *call) state(s Source) (number int64, state string, has bool) {
	if t, ok := c.tx.(Sealing); ok {
		return t.State(s)
	}
	if s.Request != "" {
		r, has := c.tx.Request(s.Request)
		return r.Number, r.State, has
	}
	r, has := c.tx.Revision(s.Key, s.Revision)
	return r.Number, r.State, has
}

// checkSeals checks that a sealed store can make the seals of the operation. It is the last check (USR-SEA-4).
func (c *call) checkSeals(count int64) {
	if t, ok := c.tx.(Sealing); ok && !t.Seals(count) {
		ops.Fail("seal_limit")
	}
}

// checkSources checks that the store has each source and that no source is erased (USR-REC-6). `written` has the
// revisions of the earlier writes of the commit, and `own` is its request key (USR-CMT-7).
func (c *call) checkSources(list []Source, written map[string]int64, own string) {
	for _, s := range list {
		if s.Request != "" && s.Request == own || s.Request == "" && written[s.Key] == s.Revision {
			continue
		}
		_, state, has := c.state(s)
		if !has {
			ops.Fail("source_missing")
		}
		if state == Erased {
			ops.Fail("source_erased")
		}
	}
}

// The JSON values

func integer(n int64) jsontext.Value { return jsontext.N(float64(n)) }

func encoded(data []byte) jsontext.Value { return jsontext.S(base64.StdEncoding.EncodeToString(data)) }

func generationValue(g Generation) jsontext.Value {
	return jsontext.O(jsontext.M("number", integer(g.Number)), jsontext.M("id", jsontext.S(g.ID)))
}

func sourceValues(list []Source) jsontext.Value {
	out := make([]jsontext.Value, len(list))
	for i, s := range list {
		if s.Request != "" {
			out[i] = jsontext.O(jsontext.M("request", jsontext.S(s.Request)))
		} else {
			out[i] = jsontext.O(jsontext.M("key", jsontext.S(s.Key)), jsontext.M("revision", integer(s.Revision)))
		}
	}
	return jsontext.A(out)
}

func changeValues(list []Change) jsontext.Value {
	out := make([]jsontext.Value, len(list))
	for i, x := range list {
		out[i] = jsontext.O(jsontext.M("key", jsontext.S(x.Key)), jsontext.M("revision", integer(x.Revision)))
	}
	return jsontext.A(out)
}

// revisionFields has the fields of USR-REC-1.
func revisionFields(r Revision) []jsontext.Member {
	out := []jsontext.Member{jsontext.M("key", jsontext.S(r.Key)), jsontext.M("revision", integer(r.Number)),
		jsontext.M("state", jsontext.S(r.State))}
	if r.State == Erased {
		return out
	}
	return append(out, jsontext.M("type", jsontext.S(r.Type)), jsontext.M("value", encoded(r.Value)),
		jsontext.M("sources", sourceValues(r.Sources)), jsontext.M("request", jsontext.S(r.Request)))
}

// eraseFields has the fields of USR-ERS-7.
func eraseFields(e Erase) []jsontext.Member {
	return []jsontext.Member{jsontext.M("key", jsontext.S(e.Key)), jsontext.M("revision", integer(e.Revision)),
		jsontext.M("sequence", integer(e.Sequence)), jsontext.M("generation", generationValue(e.Generation))}
}

// requestFields has the fields of USR-REQ-5.
func requestFields(r Request) []jsontext.Member {
	var number, intent, receipt jsontext.Value
	if r.Number != 0 {
		number = integer(r.Number)
	}
	out := []jsontext.Member{jsontext.M("request", jsontext.S(r.Key)), jsontext.M("number", number), jsontext.M("state", jsontext.S(r.State))}
	if r.State == Erased {
		return out
	}
	if i := r.Intent; i != nil {
		intent = jsontext.O(jsontext.M("type", jsontext.S(i.Type)), jsontext.M("input", encoded(i.Input)),
			jsontext.M("affects", jsontext.Strings(i.Affects)), jsontext.M("sources", sourceValues(i.Sources)))
	}
	if x := r.Receipt; x != nil {
		receipt = jsontext.O(jsontext.M("type", jsontext.S(x.Type)), jsontext.M("decision", encoded(x.Decision)),
			jsontext.M("sources", sourceValues(x.Sources)), jsontext.M("writes", changeValues(x.Writes)),
			jsontext.M("erases", changeValues(x.Erases)), jsontext.M("sequence", integer(x.Sequence)),
			jsontext.M("generation", generationValue(x.Generation)))
	}
	return append(out, jsontext.M("intent", intent), jsontext.M("receipt", receipt))
}

// The fields of a request. The form check passed, so each value has its type.

func textOf(v jsontext.Value, name string) string {
	value, _ := v.Get(name)
	return value.Str
}

func integerOf(v jsontext.Value, name string, absent int64) int64 {
	value, has := v.Get(name)
	if !has {
		return absent
	}
	n, _ := value.Int()
	return n
}

func bytesOf(v jsontext.Value, name string) []byte {
	data, _ := base64.StdEncoding.DecodeString(textOf(v, name))
	return data
}

func sourcesOf(v jsontext.Value) []Source {
	value, _ := v.Get("sources")
	return sourcesIn(value)
}

func sourcesIn(list jsontext.Value) []Source {
	out := make([]Source, len(list.Arr))
	for i, s := range list.Arr {
		out[i] = Source{Key: textOf(s, "key"), Revision: integerOf(s, "revision", 0), Request: textOf(s, "request")}
	}
	return out
}

func (c *call) text(name string) string { return textOf(c.request, name) }

func (c *call) integer(name string, absent int64) int64 { return integerOf(c.request, name, absent) }

func (c *call) bytes(name string) []byte { return bytesOf(c.request, name) }

func (c *call) list(name string) []jsontext.Value {
	value, _ := c.request.Get(name)
	return value.Arr
}

func (c *call) texts(name string) []string {
	value, _ := c.request.Get(name)
	return ops.Strings(value)
}
