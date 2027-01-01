package user

import (
	"bytes"
	"slices"

	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// write is one entry of `writes` or of `erases`. An entry of `erases` has only the key and the expected revision.
type write struct {
	key      string
	expected int64
	kind     string
	value    []byte
	sources  []Source
}

func (w write) change() Change { return Change{Key: w.key, Revision: w.expected + 1} }

func changes(list []write) []Change {
	out := make([]Change, len(list))
	for i, w := range list {
		out[i] = w.change()
	}
	return out
}

// commit does the steps of USR-CMT-3 in their order, and then the actions of USR-CMT-6. The dispatch did step 1.
func commit(c *call) result {
	c.hold()
	key, stored := c.text("request"), c.text("intent") == "stored"
	receipt := Receipt{Type: c.text("type"), Decision: c.bytes("decision"), Sources: sourcesOf(c.request)}
	var written, erased []write
	for _, v := range c.list("writes") {
		written = append(written, write{key: textOf(v, "key"), expected: integerOf(v, "expected", 0), kind: textOf(v, "type"),
			value: bytesOf(v, "value"), sources: sourcesOf(v)})
	}
	for _, v := range c.list("erases") {
		erased = append(erased, write{key: textOf(v, "key"), expected: integerOf(v, "expected", 0)})
	}
	receipt.Writes, receipt.Erases = changes(written), changes(erased)

	found, has := c.tx.Request(key)
	switch {
	case has && found.State == Erased:
		ops.Fail("request_erased")
	case has && found.Receipt != nil:
		if stored != (found.Intent != nil) || !c.sameCommit(*found.Receipt, receipt, written) {
			ops.Fail("request_conflict")
		}
		return commitDone(found, true) // USR-CMT-4
	case has && !stored:
		ops.Fail("request_conflict")
	case !has && stored:
		ops.Fail("intent_missing")
	}
	named := map[string]bool{}
	for _, w := range append(written[:len(written):len(written)], erased...) {
		if named[w.key] {
			ops.Fail("repeated_key")
		}
		named[w.key] = true
	}
	for _, w := range append(written[:len(written):len(written)], erased...) {
		if c.tx.Current(w.key) != w.expected {
			ops.Fail("revision_moved") // USR-CMT-5
		}
	}
	c.checkSources(receipt.Sources, nil, "")
	earlier := map[string]int64{}
	for _, w := range written {
		c.checkSources(w.sources, earlier, key)
		earlier[w.key] = w.expected + 1
	}
	var selected map[Source]bool
	if len(erased) > 0 {
		selected = c.selectErase(key, receipt, written, erased)
	}
	c.checkSeals(int64(len(written)) + 1) // one for each value and one for the receipt
	c.remove(selected, named)

	c.head.Sequence++
	c.tx.SetHead(c.head)
	for _, w := range written {
		c.tx.PutRevision(Revision{Key: w.key, Number: w.expected + 1, State: Live, Type: w.kind, Value: w.value, Sources: w.sources,
			Request: key})
	}
	for i, w := range erased {
		c.tx.PutRevision(Revision{Key: w.key, Number: w.expected + 1, State: Erased})
		c.tx.AddErase(Erase{Key: w.key, Revision: w.expected + 1, Sequence: c.head.Sequence, Position: int64(i), Generation: c.head.Generation})
	}
	receipt.Sequence, receipt.Generation = c.head.Sequence, c.head.Generation
	done := Request{Key: key, Number: found.Number, State: Committed, Intent: found.Intent, Receipt: &receipt}
	c.tx.PutRequest(done)
	return commitDone(done, false)
}

func commitDone(r Request, repeated bool) result {
	return done([]envelope.Item{envelope.OK(append(requestFields(r), jsontext.M("repeated", jsontext.B(repeated)))...)})
}

// sameCommit compares a call with the commit that wrote the receipt (USR-CMT-4). The values of its writes are in the
// revisions. They are live, because an erase of one of them also erases the request.
func (c *call) sameCommit(old, given Receipt, written []write) bool {
	if old.Type != given.Type || !bytes.Equal(old.Decision, given.Decision) || !sameSet(old.Sources, given.Sources) ||
		!sameList(old.Writes, given.Writes) || !sameList(old.Erases, given.Erases) {
		return false
	}
	for _, w := range written {
		r, _ := c.tx.Revision(w.key, w.expected+1)
		if r.Type != w.kind || !bytes.Equal(r.Value, w.value) || !sameSet(r.Sources, w.sources) {
			return false
		}
	}
	return true
}

func sameList(a, b []Change) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// selectErase selects the content that the declared links connect to the keys of `erases`, and checks that the commit does
// not use it (USR-ERS-2, USR-ERS-5).
func (c *call) selectErase(own string, receipt Receipt, written, erased []write) map[Source]bool {
	gone := map[string]bool{}
	for _, w := range erased {
		gone[w.key] = true
	}
	selected := c.walk(func(r Revision) bool { return gone[r.Key] }, func(r Request) bool {
		return slices.ContainsFunc(r.Intent.Affects, func(key string) bool { return gone[key] })
	})
	used := append([]Source{{Request: own}}, receipt.Sources...)
	for _, w := range written {
		for _, s := range w.sources {
			if s.Request != own { // a source that names the request of the commit has the same check
				used = append(used, s)
			}
		}
	}
	for _, s := range used {
		if selected[s] {
			ops.Fail("source_erased") // USR-ERS-5
		}
	}
	return selected
}

// remove removes the selected content (USR-ERS-3). `named` has the keys that get a new revision from the caller.
func (c *call) remove(selected map[Source]bool, named map[string]bool) {
	current := map[string]int64{}
	for s := range selected {
		if s.Request == "" && !named[s.Key] && c.tx.Current(s.Key) == s.Revision {
			current[s.Key] = s.Revision
		}
	}
	for s := range selected {
		if s.Request != "" {
			number, _, _ := c.state(s)
			c.tx.PutRequest(Request{Key: s.Request, Number: number, State: Erased})
		} else {
			c.tx.PutRevision(Revision{Key: s.Key, Number: s.Revision, State: Erased})
		}
	}
	for key, number := range current { // a decision from before the erase gives `revision_moved` (USR-ERS-4)
		c.tx.PutRevision(Revision{Key: key, Number: number + 1, State: Erased})
	}
}

// walk selects the content of USR-ERS-2. A Source names each selected revision and each selected request. `revision`
// tells if the walk starts from a live revision, and `request` tells if it starts from a request with an intent.
func (c *call) walk(revision func(Revision) bool, request func(Request) bool) map[Source]bool {
	links := map[Source][]Source{} // the content that goes with each content
	var todo []Source
	from := func(target Source, list []Source) {
		for _, s := range list {
			links[s] = append(links[s], target)
		}
	}
	c.tx.LiveLinks(func(r Revision) {
		at := Source{Key: r.Key, Revision: r.Number}
		links[at] = append(links[at], Source{Request: r.Request}) // step 3
		from(at, r.Sources)
		if revision(r) {
			todo = append(todo, at)
		}
	}, func(r Request) {
		at := Source{Request: r.Key}
		if r.Intent != nil {
			from(at, r.Intent.Sources)
			if request(r) {
				todo = append(todo, at)
			}
		}
		if r.Receipt != nil {
			from(at, r.Receipt.Sources)
		}
	})
	selected := map[Source]bool{}
	for len(todo) > 0 {
		at := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if !selected[at] {
			selected[at] = true
			todo = append(todo, links[at]...)
		}
	}
	return selected
}
