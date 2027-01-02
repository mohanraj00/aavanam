package ops

import (
	"github.com/mohanraj00/aavanam/backend/core/check"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/diagnostics"
)

// listings has the listing operations: the store checks the stored descriptors of a read context before the
// first one (CTX-CHK-3). Call.Context makes the check, except for `export`, which has two read contexts.
var listings = map[string]bool{
	"query_data": true, "search": true, "context_bundle": true, "evidence": true, "coverage": true, "observations": true,
	"render": true, "impact": true, "stale_inputs": true, "stale_inputs_many": true, "list_items": true, "search_text": true, "semantic_search": true,
}

// mismatch is the reason of a stored descriptor that does not agree with its reference (CTX-CHK-1).
const mismatch = "descriptor_mismatch"

// checkBatch is the number of descriptors that the check of a read context reads at one time.
const checkBatch = 512

// checksLimit is the number of outcomes that starts the removal of the outcomes of ended contexts.
const checksLimit = 1024

// contextCheck is the check of one read context (CTX-CHK-5). `done` closes when the check ends. If the check did
// not complete, it has no outcome.
type contextCheck struct {
	done      chan struct{}
	completed bool
	agrees    bool
}

// Intact runs a function that reads stored descriptors. It returns false if a descriptor does not agree with
// its reference, so that an item can have the reason of its own descriptor (CRD-READ-6).
func Intact(read func()) (ok bool) {
	defer func() {
		if p := recover(); p != nil {
			failure, isFailure := p.(*envelope.Failure)
			if !isFailure || len(failure.Reasons) != 1 || failure.Reasons[0].Code != mismatch {
				panic(p)
			}
			ok = false
		}
	}()
	read()
	return true
}

// StillOpen stops the call with `context_expired` if the context ended while the call ran, by an update or at the
// end of its life (CTX-LIF-2). Then an absent member is a removed object, and not a damaged store.
func (rc *ReadContext) StillOpen() { rc.call.openRecord(rc.ID) }

// Check makes the check of the stored descriptors of the read context, one time for each context while the
// store is open (CTX-CHK-3, CTX-CHK-5). If the check fails, it stops the call with `descriptor_mismatch`. Calls
// that need the check at the same time wait for one check, each one with its own deadline.
func (rc *ReadContext) Check() {
	s := rc.call.Store
	for {
		s.checksMu.Lock()
		current, found := s.checks[rc.ID]
		if !found {
			current = &contextCheck{done: make(chan struct{})}
			s.checks[rc.ID] = current
		}
		s.checksMu.Unlock()
		if !found {
			rc.runCheck(current)
		}
		rc.await(current)
		if !current.completed {
			continue // the call that made the check stopped, so this call makes it
		}
		if !current.agrees {
			Fail(mismatch)
		}
		return
	}
}

// await waits for the end of a check. The wait for the check of a different call is a lock wait of this call.
func (rc *ReadContext) await(current *contextCheck) {
	c := rc.call
	work := diagnostics.WorkOf(c.Ctx)
	defer work.LockWait(work.Now())
	select {
	case <-current.done:
	case <-c.Ctx.Done():
		Raise(c.Ctx.Err())
	}
}

// runCheck makes the check. A panic, for example of a deadline, removes the check, so it has no outcome.
func (rc *ReadContext) runCheck(current *contextCheck) {
	s := rc.call.Store
	defer func() {
		if !current.completed {
			s.checksMu.Lock()
			if s.checks[rc.ID] == current {
				delete(s.checks, rc.ID)
			}
			s.checksMu.Unlock()
		}
		close(current.done)
	}()
	rc.call.dropEnded()
	agrees := false
	Intact(func() { agrees = rc.agrees() })
	rc.StillOpen() // also after a check that passes: a context that ended has no outcome
	current.agrees, current.completed = agrees, true
}

// dropEnded removes outcomes of read contexts that a different call or a different process ended. Above
// checksLimit outcomes, each new check looks at two others. Thus the number of the outcomes of ended contexts
// stays near the number of the open contexts, and no call looks at each outcome.
func (c *Call) dropEnded() {
	s := c.Store
	var some []string
	s.checksMu.Lock()
	if len(s.checks) > checksLimit {
		for id := range s.checks { // a random order
			if some = append(some, id); len(some) == 2 {
				break
			}
		}
	}
	s.checksMu.Unlock()
	for _, id := range some {
		if record, ok := c.S.Context(id); !ok || (record.Expires != 0 && s.Millis() >= record.Expires) {
			s.DropCheck(id)
		}
	}
}

// DropCheck removes the outcome of the check of a context that ended (CTX-CHK-5).
func (s *Store) DropCheck(id string) {
	s.checksMu.Lock()
	defer s.checksMu.Unlock()
	delete(s.checks, id)
}

// agrees tells if each member has a descriptor that agrees with its reference, and if each root and each
// reference of a member is a member, a removed object or an object that a layer replaces (CTX-CHK-3).
func (rc *ReadContext) agrees() bool {
	c := rc.call
	members := rc.Members()
	in := make(map[string]struct{}, len(members))
	for _, ref := range members {
		in[ref] = struct{}{}
	}
	outside := map[string]struct{}{} // the references that name no member
	note := func(ref string) {
		if _, ok := in[ref]; !ok {
			outside[ref] = struct{}{}
		}
	}
	for _, ref := range rc.Roots {
		note(ref)
	}
	for _, ref := range rc.Indexes {
		note(ref)
	}
	if rc.Layer != "" {
		note(rc.Layer)
	}
	for start := 0; start < len(members); start += checkBatch {
		if err := c.Ctx.Err(); err != nil {
			Raise(err)
		}
		complete := true
		c.EachDescriptor(members[start:min(start+checkBatch, len(members))], func(_ string, desc jsontext.Value, ok bool) {
			complete = complete && ok
			for _, r := range check.References(desc) {
				note(r.Ref)
			}
		})
		if !complete {
			return false
		}
	}
	if len(outside) == 0 {
		return true
	}
	excluded := rc.Excluded()
	todo := make([]string, 0, len(outside))
	for ref := range outside {
		todo = append(todo, ref)
	}
	for len(todo) > 0 {
		ref := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if _, out := excluded[ref]; out {
			continue
		}
		if !c.S.HasRemoval(ref) {
			return false
		}
		for _, target := range c.S.Targets(ref) { // REL-RMV-8: the kept `refs` of a removed object
			_, member := in[target]
			if _, seen := outside[target]; !member && !seen {
				outside[target] = struct{}{}
				todo = append(todo, target)
			}
		}
	}
	return true
}

// Stored returns the value of the stored text of a descriptor, for an operation that reads the text. A text that
// does not agree with its reference stops the call with `descriptor_mismatch` (CTX-CHK-2).
func Stored(ref string, text []byte) jsontext.Value {
	value, ok := stored(ref, text)
	if !ok {
		Fail(mismatch)
	}
	return value
}

// stored returns the value of the stored text of a descriptor. A text whose digest is not the reference gives
// false (CTX-CHK-1). The store wrote the canonical form, so the digest of the text is the revision (IDN-CAN-2).
func stored(ref string, text []byte) (jsontext.Value, bool) {
	if jsontext.Digest(text) != ref {
		return jsontext.Value{}, false
	}
	value, err := jsontext.Parse(text, jsontext.Strict)
	if err != nil {
		Raise(err)
	}
	return value, true
}
