package write

import (
	"sort"

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// isHead tells if the value is the reference of a head, or null for no head (PUB-CND-1).
func isHead(v jsontext.Value) bool { return v.Kind == jsontext.Null || ops.IsRef(v) }

// optional returns a reference as a JSON value: null for no reference.
func optional(ref string) jsontext.Value {
	if ref == "" {
		return jsontext.Value{}
	}
	return jsontext.S(ref)
}

// each returns one reason with the code for each reference.
func each(code string, refs []string) []envelope.Reason {
	out := make([]envelope.Reason, len(refs))
	for i, ref := range refs {
		out[i] = envelope.R(code, ref)
	}
	return out
}

// head returns the head of a collection, or "" for no head (PUB-HED-1).
func head(r ops.Reader, collection string) string {
	return r.Heads([]string{collection})[collection]
}

// isCondition is the form test of `expected_heads`. An empty object gives `field_count` (PUB-CND-6). The field
// is the first field of the request form, so this outcome comes before each `field_type`.
func isCondition(v jsontext.Value) bool {
	if v.Kind == jsontext.Object && len(v.Obj) == 0 {
		ops.Fail("field_count")
	}
	return ops.IsCondition(v)
}

// candidateOf returns a candidate record, with or without a condition. A `gc_collect` of an earlier release does
// not read a candidate with a condition, so it can remove the snapshot. Then the candidate is not in the catalog
// (MIG-STG-8).
func candidateOf(r ops.Reader, id string) (ops.ConditionalCandidate, bool) {
	if c, has := r.Candidate(id); has {
		return ops.ConditionalCandidate{Candidate: c}, true
	}
	if conditions, ok := r.(ops.Conditions); ok {
		if c, has := conditions.ConditionalCandidate(id); has {
			_, _, kept := r.Object(c.Snapshot)
			return c, kept
		}
	}
	return ops.ConditionalCandidate{}, false
}

// allCandidates returns each candidate of the catalog, with or without a condition.
func allCandidates(r ops.Reader) []ops.Candidate {
	out := r.Candidates()
	if conditions, ok := r.(ops.Conditions); ok {
		for _, c := range conditions.ConditionalCandidates() {
			out = append(out, c.Candidate)
		}
	}
	return out
}

// headsMoved tells if a head of the condition is not the current head of its collection (PUB-CND-8, PUB-HED-7).
func headsMoved(r ops.Reader, condition []ops.ExpectedHead) bool {
	if len(condition) == 0 {
		return false
	}
	names := make([]string, len(condition))
	for i, h := range condition {
		names[i] = h.Collection
	}
	heads := r.Heads(names)
	for _, h := range condition {
		if heads[h.Collection] != h.Head {
			return true
		}
	}
	return false
}

// collectionsOf returns the target collection and then each other collection of the condition.
func collectionsOf(target string, condition []ops.ExpectedHead) []string {
	out := []string{target}
	for _, h := range condition {
		if h.Collection != target {
			out = append(out, h.Collection)
		}
	}
	return out
}

// CreateCandidate is the operation `create_candidate` (PUB-CND-1 to PUB-CND-8). A candidate is a catalog
// record. The store does not run a check and does not read its outcome.
func CreateCandidate(c *ops.Call) envelope.Envelope {
	c.Strict([]ops.Field{ops.Opt("expected_heads", isCondition), ops.Req("snapshot", ops.IsRef), ops.Opt("checks", ops.ListOf(ops.IsRef, true)),
		ops.Req("policy", ops.IsStr), ops.Req("expected_head", isHead)}, []string{"checks"}, nil) // PUB-CND-1
	snapshot, _ := c.Request.Get("snapshot")
	list, _ := c.Request.Get("checks")
	policy, _ := c.Request.Get("policy")
	expected, _ := c.Request.Get("expected_head")
	conditionValue, conditional := c.Request.Get("expected_heads")
	condition := ops.HeadsOf(conditionValue)
	if _, keeps := c.S.(ops.Conditions); conditional && !keeps {
		ops.Fail("capability_unavailable") // the storage does not keep a condition
	}
	checks := ops.Strings(list)
	sort.Strings(checks)
	one := func(status string, reasons []envelope.Reason) envelope.Envelope {
		return c.Result([]envelope.Item{{Status: status, Reasons: reasons}})
	}

	var unknown, wrong []string
	for i, ref := range append([]string{snapshot.Str}, checks...) {
		kind := c.Kind(ref)
		switch {
		case kind == "":
			unknown = append(unknown, ref)
		case i == 0 && kind != "snapshot", i > 0 && kind != "check":
			wrong = append(wrong, ref)
		}
	}
	if len(unknown) > 0 { // PUB-CND-2 step 1
		return one("not_found", each("unknown_ref", unknown))
	}
	if len(wrong) > 0 { // step 2
		return one("unsupported", each("unsupported_target_kind", wrong))
	}
	if _, registered := c.Store.Policy(policy.Str); !registered { // step 3
		return one("unsupported", []envelope.Reason{envelope.R("unsupported_profile")})
	}
	closure := c.Closure(snapshot.Str)
	var outside []string
	for _, ref := range checks {
		desc, _ := c.Descriptor(ref)
		subject, _ := desc.Get("subject")
		if _, in := closure[subject.Str]; !in {
			outside = append(outside, ref)
		}
	}
	if len(outside) > 0 { // step 4
		return one("incompatible", each("check_outside_snapshot", outside))
	}

	record := []jsontext.Member{jsontext.M("format", jsontext.S("aavanam-candidate/v1")), jsontext.M("snapshot", snapshot),
		jsontext.M("checks", jsontext.Strings(checks)), jsontext.M("policy", policy), jsontext.M("expected_head", expected)} // PUB-CND-3
	if conditional {
		record = append(record, jsontext.M("expected_heads", conditionValue)) // PUB-CND-7
	}
	identity := canon.Revision(jsontext.O(record...))
	desc, _ := c.Descriptor(snapshot.Str)
	name, _ := desc.Get("collection")
	moved := ""
	c.S.Update(func(tx ops.Tx) {
		moved = ""
		tx.LockCollections(collectionsOf(name.Str, condition))
		if _, has := candidateOf(tx, identity); has { // step 5, PUB-CND-4
			return
		}
		if head(tx, name.Str) != expected.Str { // step 6
			moved = "head_moved"
			return
		}
		if headsMoved(tx, condition) { // step 7, PUB-CND-8
			moved = "other_head_moved"
			return
		}
		candidate := ops.Candidate{ID: identity, Snapshot: snapshot.Str, Collection: name.Str, Policy: policy.Str, ExpectedHead: expected.Str}
		if conditional {
			tx.(ops.ConditionsTx).PutConditionalCandidate(ops.ConditionalCandidate{Candidate: candidate, ExpectedHeads: condition})
			return
		}
		tx.PutCandidate(candidate)
	})
	if moved != "" {
		return one("incompatible", []envelope.Reason{envelope.R(moved)})
	}
	return c.Result([]envelope.Item{envelope.OK(jsontext.M("candidate", jsontext.S(identity)), jsontext.M("collection", name))})
}
