package ops

import (
	"context"
	"errors"
	"sort"

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
)

// ExpectedHead is one collection of a condition and its expected head. An empty head is no head (PUB-CND-6).
type ExpectedHead struct {
	Collection string
	Head       string
}

// ConditionalCandidate is a candidate with a condition on the heads of other collections (PUB-CND-6).
type ConditionalCandidate struct {
	Candidate
	// ExpectedHeads has one or more entries, in ascending order of the collection name.
	ExpectedHeads []ExpectedHead
}

// Conditions is an optional part of a Reader: the candidates with a condition and the required names.
// Reader.Candidate and Reader.Candidates do not give such a candidate. Thus code that does not know a
// condition cannot publish the candidate without the comparison of the heads (MIG-STG-8).
//
// A storage that wraps a different storage gives the two optional parts of that storage too.
type Conditions interface {
	// ConditionalCandidate returns a candidate with a condition.
	ConditionalCandidate(id string) (ConditionalCandidate, bool)
	// ConditionalCandidates returns each candidate with a condition, in ascending order of the identity.
	ConditionalCandidates() []ConditionalCandidate
	// RequiredHeads returns the required names of a target collection, in ascending order (PUB-REQ-1).
	RequiredHeads(collection string) []string
}

// ConditionsTx is the optional part of a Tx that writes the records of Conditions. A storage with Conditions
// in its Session has ConditionsTx in its Tx.
//
// Tx.Publish of such a storage calls ConditionRequired if the target collection has required names and the
// candidate has no condition. Thus a caller that does not see the optional parts cannot publish it.
type ConditionsTx interface {
	Conditions
	PutConditionalCandidate(c ConditionalCandidate)
	// DeleteConditionalCandidates removes each candidate of the list that has a condition (LIF-GC-5).
	DeleteConditionalCandidates(ids []string)
	// DeclareRequiredHeads adds the names to the required names of a target collection (PUB-REQ-2).
	DeclareRequiredHeads(collection string, names []string)
}

// ConditionRequired stops an update with the reason `condition_required` (PUB-REQ-3). It does not return.
func ConditionRequired() {
	FailWith("incompatible", envelope.R("condition_required"))
}

// ConditionText returns the canonical JSON text of a condition, the form of PUB-CND-7.
func ConditionText(heads []ExpectedHead) []byte {
	return canon.Canonical(ConditionValue(heads))
}

// ConditionValue returns a condition as a JSON value.
func ConditionValue(heads []ExpectedHead) jsontext.Value {
	members := make([]jsontext.Member, len(heads))
	for i, h := range heads {
		value := jsontext.Value{}
		if h.Head != "" {
			value = jsontext.S(h.Head)
		}
		members[i] = jsontext.M(h.Collection, value)
	}
	return jsontext.O(members...)
}

// ParseCondition reads the text of ConditionText. A text of a different form gives an error.
func ParseCondition(text []byte) ([]ExpectedHead, error) {
	value, formError := jsontext.Parse(text, jsontext.Strict)
	if formError != nil || !IsCondition(value) || len(value.Obj) == 0 {
		return nil, errors.New("the stored condition of a candidate has a wrong form")
	}
	return HeadsOf(value), nil
}

// IsCondition tells if the value has the form of a condition: each key agrees with I-JSON, and each value is a
// reference or null. An empty object has the form (PUB-CND-6).
func IsCondition(v jsontext.Value) bool {
	if v.Kind != jsontext.Object {
		return false
	}
	for _, m := range v.Obj {
		if !jsontext.ValidString(m.Key) || m.Val.Kind != jsontext.Null && !IsRef(m.Val) {
			return false
		}
	}
	return true
}

// HeadsOf returns the entries of a condition value, in ascending order of the collection name.
func HeadsOf(v jsontext.Value) []ExpectedHead {
	out := make([]ExpectedHead, len(v.Obj))
	for i, m := range v.Obj {
		out[i] = ExpectedHead{Collection: m.Key, Head: m.Val.Str}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Collection < out[j].Collection })
	return out
}

// HeadsValidator is a validator that knows the condition of a candidate (PUB-RCP-5). The condition maps each
// collection name to the expected head, or to "" for no head. It is nil for a candidate without a condition.
// If the validator accepts a candidate with a condition, it also returns the heads that it read, in the same
// form. For a candidate without a condition it returns nil.
type HeadsValidator func(ctx context.Context, candidate, receipt, activation string, condition map[string]string) (Decision, map[string]string)

// AcceptHeads registers the validator of an acceptance policy that knows a condition (PUB-RCP-1, PUB-RCP-5).
// It replaces a validator of Accept for the same policy.
func (s *Store) AcceptHeads(policy string, validate HeadsValidator) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.policies[policy] = validate
}

// HeadsPolicy returns the validator of a policy in the form of HeadsValidator. A validator of Accept does not
// know a condition, so it returns no heads.
func (s *Store) HeadsPolicy(policy string) (HeadsValidator, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.policies[policy]
	return v, ok
}

// RequireHeads declares the required names of the condition of each candidate of a target collection
// (PUB-REQ-1). The store keeps each name for its life, and a later declaration adds names (PUB-REQ-2). The
// declaration is configuration, so it comes before the first call.
func (s *Store) RequireHeads(ctx context.Context, collection string, names []string) error {
	if s.called.Load() {
		return errors.New("declare the required names before the first call (PUB-REQ-1)")
	}
	if len(names) == 0 {
		return errors.New("a declaration of required names has one or more names (PUB-REQ-1)")
	}
	for _, name := range names {
		if name == collection {
			return errors.New("a required name is the name of a different collection (PUB-REQ-1)")
		}
	}
	return s.configure(ctx, func(tx Tx) error {
		conditions, ok := tx.(ConditionsTx)
		if !ok {
			return errors.New("the storage does not keep required names (PUB-REQ-2)")
		}
		tx.LockCollections([]string{collection}) // the lock of the atomic step of `publish`, as for a gate
		conditions.DeclareRequiredHeads(collection, names)
		return nil
	})
}
