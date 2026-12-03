package transfer

import (
	"slices"

	"github.com/mohanraj00/aavanam/backend/core/check"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// isSetID is the test of the field `set_id`: a string with one or more characters (BUN-SET-2).
func isSetID(v jsontext.Value) bool { return ops.IsText(v) && v.Str != "" }

// setOutcome applies the checks of BUN-SET-3 to one root. It returns a refused item, or false if the root
// passes each check.
func setOutcome(c *ops.Call, root string) (envelope.Item, bool) {
	switch kind := c.Kind(root); {
	case kind == "":
		return envelope.Refused([]string{"unknown_ref"}, root), true
	case kind == "knowledge-unit", kind == "snapshot", kind == "retrieval-index" && c.Store.Profiles[kinds.IndexProfile]:
	default:
		return envelope.Refused([]string{"unsupported_target_kind"}, root), true // the roots of CTX-OPN-1
	}
	for member := range c.Closure(root) { // KND-DEP-3: each object of the closure is in the store
		desc, ok := c.Descriptor(member)
		if !ok {
			return envelope.Refused([]string{"payload_missing"}, root), true
		}
		for _, p := range check.Payloads(desc) {
			if _, ok := c.Blob(p.Digest, member); !ok { // BUN-IMP-12
				return envelope.Refused([]string{"payload_missing"}, root), true
			}
		}
	}
	return envelope.Item{}, false
}

// activeSet returns the record of the active set of the storage of the call.
func activeSet(c *ops.Call) ops.ActiveSetReader {
	record, ok := c.S.(ops.ActiveSetReader)
	if !ok {
		ops.Fail("unsupported_operation") // a storage with no record of the active set
	}
	return record
}

// ActivateSet is the operation `activate_set` (BUN-SET-2 to BUN-SET-4). The checks read the session. If
// a `gc_collect` removes content after the checks, the update stops before its write, and the dispatch runs
// the call again (ops.ErrRemoved). Thus the checks and the write are one transaction of the store.
func ActivateSet(c *ops.Call) envelope.Envelope {
	activeSet(c)
	c.Strict([]ops.Field{ops.Req("set_id", isSetID), ops.Req("roots", ops.ListOf(ops.IsRef, false))},
		[]string{"roots"}, []string{"roots"}) // BUN-SET-2
	id, _ := c.Request.Get("set_id")
	requested, _ := c.Request.Get("roots")
	roots := ops.Strings(requested)
	var outcomes []envelope.Item
	for _, root := range roots {
		if outcome, refused := setOutcome(c, root); refused {
			outcomes = append(outcomes, outcome)
		}
	}
	if len(outcomes) > 0 { // rule 6 of STS-ENV-3, with no items
		status, reasons := envelope.FirstStatus(outcomes)
		ops.FailWith(status, reasons...)
	}
	c.S.Update(func(tx ops.Tx) {
		record, ok := tx.(ops.ActiveSetWriter)
		if !ok {
			ops.Fail("unsupported_operation")
		}
		if declaresSigned(c) {
			requirementCheck(tx, roots) // SGN-SET-3: in the transaction of BUN-SET-4
		}
		if old, oldRoots, has := record.ActiveSet(); has && old == id.Str && slices.Equal(oldRoots, roots) {
			return // BUN-SET-4: the store does not change
		}
		record.PutActiveSet(id.Str, roots)
	})
	items := make([]envelope.Item, len(roots))
	for n, root := range roots {
		items[n] = envelope.Ref(root)
	}
	return c.Envelope("ok", nil, items)
}

// requirementCheck is the check of SGN-SET-3. If a root of the set has a required root that is not in the
// set, the call stops with status `incompatible` and one reason `requirement_missing` for each such root, in
// the order of the roots. The refs of a reason are the root, then its missing required roots in ascending
// order. The update then makes no change.
func requirementCheck(tx ops.Tx, roots []string) {
	record, ok := tx.(ops.Requirements)
	if !ok {
		ops.Raise(errNoRequirements)
	}
	given := make(map[string]bool, len(roots))
	for _, root := range roots {
		given[root] = true
	}
	var reasons []envelope.Reason
	for _, root := range roots {
		refs := []string{root}
		for _, required := range record.Required(root) { // ascending order
			if !given[required] {
				refs = append(refs, required)
			}
		}
		if len(refs) > 1 {
			reasons = append(reasons, envelope.Reason{Code: "requirement_missing", Refs: refs})
		}
	}
	if len(reasons) > 0 {
		ops.FailWith("incompatible", reasons...)
	}
}

// ActiveSet is the operation `active_set` (BUN-SET-5).
func ActiveSet(c *ops.Call) envelope.Envelope {
	record := activeSet(c)
	c.Strict(nil, nil, nil)
	id, roots, ok := record.ActiveSet()
	value := jsontext.Value{} // null: the store has no active set
	if ok {
		value = jsontext.S(id)
	}
	items := make([]envelope.Item, len(roots))
	for n, root := range roots {
		items[n] = envelope.Ref(root)
	}
	e := c.Envelope("ok", nil, items)
	e.Fields = append(e.Fields, jsontext.M("set_id", value))
	return e
}
