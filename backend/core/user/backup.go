package user

import (
	"bytes"
	"cmp"
	"slices"
	"strings"

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// The body of a backup, the erase list and the restore (USR-BAK-1 to USR-BAK-10). These functions are internal. The body
// is in plain form, so no operation and no exported function gives it (USR-BAK-1).

const bodyFormat = "aavanam-user-backup-body/v1"

// bodyLimit is the largest body in bytes (USR-BAK-4).
const bodyLimit = 256 << 20

// A restore adds 1 to a sequence and to the number of a generation (USR-BAK-6).
func below(least int64) test {
	return func(v jsontext.Value) bool {
		n, _ := v.Int()
		return atLeast(least)(v) && n < maxInteger
	}
}

func nested(fields ...field) test {
	return func(v jsontext.Value) bool { return v.Kind == jsontext.Object && check(v, fields) == "" }
}

func orNull(t test) test {
	return func(v jsontext.Value) bool { return v.Kind == jsontext.Null || t(v) }
}

var (
	generationForm = req("generation", nested(req("number", below(1)), req("id", isText)))
	changeForm     = one(req("key", isText), req("revision", atLeast(1)))
	eraseForm      = []field{req("key", isText), req("revision", atLeast(1)), req("sequence", below(1)), generationForm}

	headForm = []field{req("format", oneOf(bodyFormat)), req("store_id", isText), generationForm, req("sequence", below(0)),
		req("last_number", atLeast(0)), req("revisions", atLeast(0)), req("requests", atLeast(0)), req("erases", atLeast(0))}
	liveForm = []field{req("key", isText), req("revision", atLeast(1)), req("state", oneOf(Live)), req("type", isText),
		req("value", isBytes), sources, req("request", isText)}
	erasedForm  = []field{req("key", isText), req("revision", atLeast(1)), req("state", oneOf(Erased))}
	requestForm = []field{req("request", isText), req("number", orNull(atLeast(1))), req("state", oneOf(Open, Committed, Acknowledged)),
		req("intent", orNull(nested(req("type", isText), req("input", isBytes), req("affects", textSet(0, isText)), sources))),
		req("receipt", orNull(nested(req("type", isText), req("decision", isBytes), sources, list("writes", 0, false, changeForm),
			list("erases", 0, false, changeForm), req("sequence", atLeast(1)), generationForm)))}
	erasedRequestForm = []field{req("request", isText), req("number", orNull(atLeast(1))), req("state", oneOf(Erased))}

	restoreForm = []field{req("expected_store_id", isText),
		list("erase_list", 0, false, one(append([]field{req("store_id", isText)}, eraseForm...)...)), req("newest_generation", below(0))}
)

// state is the content of one body.
type state struct {
	head      Head
	revisions []Revision
	requests  []Request
	erases    []Erase
}

// The lines. The entries of a set are in the order of their encoding (USR-BAK-3).

func sortedSources(list []Source) []Source {
	text := func(s Source) []byte { return canon.Canonical(sourceValues([]Source{s})) }
	return slices.SortedFunc(slices.Values(list), func(a, b Source) int { return bytes.Compare(text(a), text(b)) })
}

func sortedTexts(list []string) []string {
	text := func(s string) []byte { return canon.Canonical(jsontext.S(s)) }
	return slices.SortedFunc(slices.Values(list), func(a, b string) int { return bytes.Compare(text(a), text(b)) })
}

func line(out []byte, fields []jsontext.Member) []byte {
	return append(canon.Append(out, jsontext.O(fields...)), '\n')
}

func headLine(h Head, revisions, requests, erases int) []byte {
	return line(nil, []jsontext.Member{jsontext.M("format", jsontext.S(bodyFormat)), jsontext.M("store_id", jsontext.S(h.StoreID)),
		jsontext.M("generation", generationValue(h.Generation)), jsontext.M("sequence", integer(h.Sequence)),
		jsontext.M("last_number", integer(h.LastNumber)), jsontext.M("revisions", integer(int64(revisions))),
		jsontext.M("requests", integer(int64(requests))), jsontext.M("erases", integer(int64(erases)))})
}

func revisionLine(out []byte, r Revision) []byte {
	r.Sources = sortedSources(r.Sources)
	return line(out, revisionFields(r))
}

func requestLine(out []byte, r Request) []byte {
	if r.Intent != nil {
		i := *r.Intent
		i.Affects, i.Sources = sortedTexts(i.Affects), sortedSources(i.Sources)
		r.Intent = &i
	}
	if r.Receipt != nil {
		x := *r.Receipt
		x.Sources = sortedSources(x.Sources)
		r.Receipt = &x
	}
	return line(out, requestFields(r))
}

func eraseLine(out []byte, e Erase) []byte { return line(out, eraseFields(e)) }

// body returns the body of the state of the store (USR-BAK-2). It fails if the body has more than `most` bytes.
func body(t Tx, most int) []byte {
	var lines []byte
	var revisions, requests int
	fits := func(size int) {
		if size > most {
			ops.Fail("backup_too_large")
		}
	}
	t.Each(func(r Revision) {
		lines = revisionLine(lines, r)
		revisions++
		fits(len(lines))
	}, func(r Request) {
		lines = requestLine(lines, r)
		requests++
		fits(len(lines))
	})
	entries := t.Erases(0)
	for _, e := range entries {
		lines = eraseLine(lines, e)
	}
	head := headLine(t.Head(), revisions, requests, len(entries))
	fits(len(head) + len(lines))
	return append(head, lines...)
}

// The check of a body (USR-BAK-5)

func demand(fact bool) {
	if !fact {
		ops.Fail("backup_invalid")
	}
}

// records reads the lines of a body. Each line has its form, and the counts agree with the head line.
func records(data []byte) state {
	demand(len(data) > 0 && data[len(data)-1] == '\n')
	texts := bytes.Split(data[:len(data)-1], []byte("\n"))
	read := func(text []byte, form func(jsontext.Value) []field) jsontext.Value {
		v, formError := jsontext.Parse(text, jsontext.Strict)
		demand(formError == nil && v.Kind == jsontext.Object && check(v, form(v)) == "")
		return v
	}
	byState := func(live, erased []field) func(jsontext.Value) []field {
		return func(v jsontext.Value) []field {
			if textOf(v, "state") == Erased {
				return erased
			}
			return live
		}
	}
	h := read(texts[0], one(headForm...))
	var s state
	s.head = Head{StoreID: textOf(h, "store_id"), Generation: generationIn(h), Sequence: integerOf(h, "sequence", 0),
		LastNumber: integerOf(h, "last_number", 0)}
	texts = texts[1:]
	group := func(name string) [][]byte {
		n := integerOf(h, name, 0)
		demand(n <= int64(len(texts)))
		out := texts[:n]
		texts = texts[n:]
		return out
	}
	for _, text := range group("revisions") {
		s.revisions = append(s.revisions, revisionIn(read(text, byState(liveForm, erasedForm))))
	}
	for _, text := range group("requests") {
		s.requests = append(s.requests, requestIn(read(text, byState(requestForm, erasedRequestForm))))
	}
	for _, text := range group("erases") {
		s.erases = append(s.erases, eraseIn(read(text, one(eraseForm...))))
	}
	demand(len(texts) == 0)
	return s
}

// encoding returns the body of a state.
func (s state) encoding() []byte {
	out := headLine(s.head, len(s.revisions), len(s.requests), len(s.erases))
	for _, r := range s.revisions {
		out = revisionLine(out, r)
	}
	for _, r := range s.requests {
		out = requestLine(out, r)
	}
	for _, e := range s.erases {
		out = eraseLine(out, e)
	}
	return out
}

// checked returns the state of a valid body.
func checked(data []byte) state {
	s := records(data)
	demand(bytes.Equal(s.encoding(), data)) // the encoding and the order of each set (USR-BAK-3)

	states := map[Source]string{} // of each revision and of each request
	for i, r := range s.requests {
		demand(i == 0 || s.requests[i-1].Key < r.Key)
		states[Source{Request: r.Key}] = r.State
	}
	for i, r := range s.revisions {
		states[Source{Key: r.Key, Revision: r.Number}] = r.State
		if i > 0 {
			last := s.revisions[i-1]
			demand(last.Key < r.Key || last.Key == r.Key && last.Number < r.Number)
		}
	}
	live := func(list []Source) {
		for _, at := range list {
			demand(states[at] != "" && states[at] != Erased)
		}
	}
	numbers := map[int64]bool{}
	for _, r := range s.requests {
		if r.Number != 0 {
			demand(!numbers[r.Number] && r.Number <= s.head.LastNumber)
			numbers[r.Number] = true
		}
		if r.State == Erased {
			continue
		}
		demand((r.Number == 0) == (r.Intent == nil) && (r.Receipt == nil) == (r.State == Open) && (r.Intent != nil || r.Receipt != nil))
		if r.Intent != nil {
			live(r.Intent.Sources)
		}
		if r.Receipt != nil {
			live(r.Receipt.Sources)
		}
	}
	demand(int64(len(numbers)) == s.head.LastNumber)

	highest, named, seen := map[string]int64{}, map[Change]bool{}, map[Erase]bool{}
	for i, e := range s.erases {
		demand(i == 0 || s.erases[i-1].Sequence <= e.Sequence)
		demand(!seen[e] && e.Sequence <= s.head.Sequence && e.Generation.Number <= s.head.Generation.Number)
		seen[e], named[Change{Key: e.Key, Revision: e.Revision}] = true, true
		highest[e.Key] = max(highest[e.Key], e.Revision)
	}
	for key, number := range highest {
		demand(states[Source{Key: key, Revision: number}] != "")
	}
	for i, r := range s.revisions {
		next := int64(1)
		if i > 0 && s.revisions[i-1].Key == r.Key {
			next = s.revisions[i-1].Number + 1
		}
		if r.State == Erased {
			demand(r.Number == next || named[Change{Key: r.Key, Revision: r.Number}])
			continue
		}
		demand(r.Number == next && r.Number > highest[r.Key])
		by := states[Source{Request: r.Request}]
		demand(by != "" && by != Open)
		live(r.Sources)
	}
	return s
}

// The restore

// restore writes a body into a new store and applies the erase list (USR-BAK-7, USR-BAK-8). The request of the call has the
// inputs of USR-BAK-6. The caller runs it in one transaction, and a failure ends that transaction with no change.
func restore(c *call, data []byte, most int) {
	if c.request.Kind != jsontext.Object {
		ops.Fail("field_type")
	}
	if code := check(c.request, restoreForm); code != "" {
		ops.Fail(code)
	}
	c.head = c.tx.Head()
	if c.head.Sequence != 0 || c.head.Writer != "" {
		ops.Fail("store_not_empty")
	}
	if len(data) > most {
		ops.Fail("backup_too_large")
	}
	s := checked(data)
	same := c.text("expected_store_id") == s.head.StoreID
	var listed []Erase
	for _, v := range c.list("erase_list") {
		same = same && textOf(v, "store_id") == s.head.StoreID
		listed = append(listed, eraseIn(v))
	}
	if !same {
		ops.Fail("store_mismatch")
	}
	c.head = s.head
	c.head.Generation = Generation{Number: max(s.head.Generation.Number, c.integer("newest_generation", 0)), ID: RandomID()}
	for _, e := range listed {
		c.head.Generation.Number = max(c.head.Generation.Number, e.Generation.Number)
		c.head.Sequence = max(c.head.Sequence, e.Sequence)
	}
	c.head.Generation.Number++      // step 8
	c.head.Sequence++               // step 9
	c.tx.SetHead(c.head)            // before the content, because a sealed form binds each content to the store
	for _, r := range s.revisions { // step 1
		c.tx.PutRevision(r)
	}
	for _, r := range s.requests {
		c.tx.PutRequest(r)
	}
	c.eraseListed(s.erases, listed)
	c.addErases(s.erases, listed)
}

func highestOf(list []Erase) map[string]int64 {
	out := map[string]int64{}
	for _, e := range list {
		out[e.Key] = max(out[e.Key], e.Revision)
	}
	return out
}

// eraseListed does the steps 2 to 6 of USR-BAK-8. `have` has the erase entries of the body.
func (c *call) eraseListed(have, listed []Erase) {
	done, last := highestOf(have), highestOf(listed)
	for key, number := range last {
		if done[key] >= number {
			delete(last, key)
		}
	}
	if len(last) == 0 {
		return
	}
	selected := c.walk(func(r Revision) bool { return r.Number <= last[r.Key] }, func(r Request) bool {
		return slices.ContainsFunc(r.Intent.Affects, func(key string) bool {
			later := r.Receipt != nil && slices.ContainsFunc(r.Receipt.Writes, func(w Change) bool { return w.Key == key && w.Revision > last[key] })
			return last[key] > 0 && !later
		})
	})
	short := map[string]bool{}
	for key, number := range last {
		if c.tx.Current(key) < number {
			short[key] = true
		}
	}
	c.remove(selected, short)
	for key := range short {
		c.tx.PutRevision(Revision{Key: key, Number: last[key], State: Erased})
	}
}

// addErases writes the entries of the body and then the new entries of the list (step 7 of USR-BAK-8).
func (c *call) addErases(have, listed []Erase) {
	seen, position := map[Erase]bool{}, map[int64]int64{}
	add := func(e Erase) {
		if seen[e] {
			return
		}
		seen[e] = true
		e.Position = position[e.Sequence]
		position[e.Sequence]++
		c.tx.AddErase(e)
	}
	for _, e := range have {
		add(e)
	}
	for _, e := range slices.SortedFunc(slices.Values(listed), func(a, b Erase) int {
		return cmp.Or(cmp.Compare(a.Sequence, b.Sequence), cmp.Compare(a.Generation.Number, b.Generation.Number),
			strings.Compare(a.Generation.ID, b.Generation.ID), strings.Compare(a.Key, b.Key), cmp.Compare(a.Revision, b.Revision))
	}) {
		add(e)
	}
}

// The values of a line. The form check passed, so each value has its type.

func generationIn(v jsontext.Value) Generation {
	g, _ := v.Get("generation")
	return Generation{Number: integerOf(g, "number", 0), ID: textOf(g, "id")}
}

func eraseIn(v jsontext.Value) Erase {
	return Erase{Key: textOf(v, "key"), Revision: integerOf(v, "revision", 0), Sequence: integerOf(v, "sequence", 0), Generation: generationIn(v)}
}

func revisionIn(v jsontext.Value) Revision {
	r := Revision{Key: textOf(v, "key"), Number: integerOf(v, "revision", 0), State: textOf(v, "state")}
	if r.State != Erased {
		r.Type, r.Value, r.Sources, r.Request = textOf(v, "type"), bytesOf(v, "value"), sourcesOf(v), textOf(v, "request")
	}
	return r
}

func changesIn(v jsontext.Value, name string) []Change {
	value, _ := v.Get(name)
	out := make([]Change, len(value.Arr))
	for i, x := range value.Arr {
		out[i] = Change{Key: textOf(x, "key"), Revision: integerOf(x, "revision", 0)}
	}
	return out
}

func requestIn(v jsontext.Value) Request {
	r := Request{Key: textOf(v, "request"), Number: integerOf(v, "number", 0), State: textOf(v, "state")}
	if i, _ := v.Get("intent"); i.Kind == jsontext.Object {
		affects, _ := i.Get("affects")
		r.Intent = &Intent{Type: textOf(i, "type"), Input: bytesOf(i, "input"), Affects: ops.Strings(affects), Sources: sourcesOf(i)}
	}
	if x, _ := v.Get("receipt"); x.Kind == jsontext.Object {
		r.Receipt = &Receipt{Type: textOf(x, "type"), Decision: bytesOf(x, "decision"), Sources: sourcesOf(x), Writes: changesIn(x, "writes"),
			Erases: changesIn(x, "erases"), Sequence: integerOf(x, "sequence", 0), Generation: generationIn(x)}
	}
	return r
}
