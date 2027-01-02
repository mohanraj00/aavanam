package read

import (
	"sort"

	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// staleMaxRefs is the default and the largest `max_refs` of `stale_inputs` (CHG-STL-1).
const staleMaxRefs = 10000

// isMaxRefs tells if a value is a correct `max_refs`: an integer from 1 to staleMaxRefs (CHG-STL-1).
func isMaxRefs(v jsontext.Value) bool {
	n, ok := v.Int()
	return ok && n >= 1 && n <= staleMaxRefs
}

// identity is the kind and the logical ID of an object (IDN-LOG-1).
type identity struct{ kind, logicalID string }

// StaleInputs is the operation `stale_inputs` (CHG-STL-1 to CHG-STL-8).
func StaleInputs(c *ops.Call) envelope.Envelope {
	c.Form("field_type", ops.Req("context", ops.IsStr), ops.Req("lock", ops.IsRef), ops.Opt("max_refs", isMaxRefs)) // CHG-STL-1
	maxRefs := int64(staleMaxRefs)
	if v, has := c.Request.Get("max_refs"); has {
		maxRefs = count(v)
	}
	rc := c.Context()
	lock := str(c.Request, "lock")
	desc, ok := c.Descriptor(lock) // a local output store also has the objects of its device store (BUN-IMP-8)
	if !ok {
		ops.FailWith("not_found", envelope.R("unknown_ref", lock)) // CHG-STL-2
	}
	var roots []string // CHG-STL-3
	switch str(desc, "kind") {
	case "execution-lock":
		roots = append([]string{str(desc, "binding_set")}, ops.Strings(field(desc, "context_inputs"))...)
	case "build-lock":
		roots = ops.Strings(field(desc, "inputs"))
	default:
		ops.FailWith("unsupported", envelope.R("unsupported_target_kind", lock))
	}
	covered := c.References(roots...)
	s := &stale{c: c, rc: rc}
	if s.hides(roots) {
		ops.FailWith("not_found", envelope.R("unknown_ref", lock)) // LYR-ISO-5
	}
	var missing []envelope.Reason
	for _, root := range sortedSet(roots) {
		if len(s.counterparts(root)) == 0 {
			missing = append(missing, envelope.R("not_in_context", root)) // CHG-STL-4
		}
	}
	if len(missing) > 0 && rc.Layer != "" { // LYR-ISO-5: a layered context gives the result of a hidden object
		ops.FailWith("not_found", envelope.R("unknown_ref", lock))
	}
	if len(missing) > 0 {
		ops.FailWith("not_found", missing...)
	}
	current := s.closure(roots)
	var refs []string
	byRef := map[string]envelope.Item{}
	revised := map[string]struct{}{}
	var total int64                       // the count of CHG-STL-8
	byIdentity := map[identity][]string{} // the members of the current closure by kind and logical ID, read one time
	for y := range current {
		s.check()
		if id, has := s.identity(y); has {
			byIdentity[id] = append(byIdentity[id], y)
		}
	}
	for x := range covered { // CHG-STL-6
		s.check()
		if _, in := current[x]; in {
			continue
		}
		var same []string
		if id, has := s.identity(x); has {
			same = byIdentity[id]
		}
		total += 1 + int64(len(same))
		if total > maxRefs { // CHG-STL-8: stop before the store copies the revisions and builds the rest of the items
			return result(c, rc, nil, true)
		}
		revisions := append([]string(nil), same...)
		refs = append(refs, x)
		if len(revisions) > 0 {
			sort.Strings(revisions)
			values := make([]jsontext.Value, len(revisions))
			for i, y := range revisions {
				values[i] = jsontext.S(y)
				revised[y] = struct{}{}
			}
			byRef[x] = item(m("ref", jsontext.S(x)), m("kind", jsontext.S(s.kind(x))), m("change", jsontext.S("revised")),
				m("revisions", jsontext.A(values)))
		} else {
			byRef[x] = item(m("ref", jsontext.S(x)), m("kind", jsontext.S(s.kind(x))), m("change", jsontext.S("removed")))
		}
	}
	for y := range current {
		s.check()
		_, before := covered[y]
		_, revision := revised[y]
		if !before && !revision {
			if total++; total > maxRefs { // CHG-STL-8
				return result(c, rc, nil, true)
			}
			refs = append(refs, y)
			byRef[y] = item(m("ref", jsontext.S(y)), m("kind", jsontext.S(s.kind(y))), m("change", jsontext.S("added")))
		}
	}
	sort.Strings(refs)
	items := make([]envelope.Item, len(refs))
	for i, ref := range refs {
		items[i] = byRef[ref]
	}
	return result(c, rc, items, false)
}

// stale has the reads of one `stale_inputs` call.
type stale struct {
	c       *ops.Call
	rc      *ops.ReadContext
	named   map[identity][]string // the members by kind and logical ID, read only when a counterpart needs them
	removed map[string]string     // the kind of each removed object (REL-RMV-5)
}

// checkContext stops the call with a storage fault if its context is cancelled or past its deadline. It is for
// work that does no storage read, because only a storage read sees the context.
func checkContext(c *ops.Call) {
	if err := c.Ctx.Err(); err != nil {
		ops.Raise(err)
	}
}

// check stops the comparison at the end of its context. The comparison can read only cached descriptors.
func (s *stale) check() { checkContext(s.c) }

// identity returns the kind and the logical ID of an object. A removed object has no descriptor, so it has
// no logical ID for CHG-STL-4 (REL-RMV-7).
func (s *stale) identity(ref string) (identity, bool) {
	desc, ok := s.c.Descriptor(ref)
	if !ok {
		return identity{}, false
	}
	logicalID, has := desc.Get("logical_id")
	if !has || logicalID.Kind != jsontext.String {
		return identity{}, false
	}
	return identity{str(desc, "kind"), logicalID.Str}, true
}

// counterparts returns the counterparts of an object in the read context, in ascending order (CHG-STL-4).
// The store does not select one of them (IDN-LOG-3).
func (s *stale) counterparts(ref string) []string {
	if s.rc.Has(ref) {
		return []string{ref}
	}
	id, ok := s.identity(ref)
	if !ok {
		return nil
	}
	if s.named == nil {
		s.named = map[identity][]string{}
		for _, member := range s.rc.Members() {
			if other, has := s.identity(member); has {
				s.named[other] = append(s.named[other], member)
			}
		}
	}
	return s.named[id]
}

// readers is the base and the scope of a layer (LYR-DEF-2).
type readers struct{ base, scope string }

func (s *stale) readersOf(layer string) readers {
	desc, _ := s.c.Descriptor(layer)
	return readers{str(desc, "base"), str(desc, "scope")}
}

// hides tells if the closure of the roots has a hidden object (LYR-ISO-5). The walk stops at a member and at
// an object that a snapshot or a layer of the same readers reaches, because the closure of such an object has
// no hidden object.
func (s *stale) hides(roots []string) bool {
	if !s.c.Store.Profiles[kinds.LayerProfile] { // LYR-PRF-1
		return false
	}
	seen := map[string]struct{}{}
	unreached := map[string]struct{}{}
	todo := append([]string(nil), roots...)
	for len(todo) > 0 {
		s.check()
		ref := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if _, done := seen[ref]; done {
			continue
		}
		seen[ref] = struct{}{}
		if s.rc.Has(ref) {
			continue
		}
		switch s.reach(ref, unreached) {
		case reachHidden:
			return true
		case reachNone:
			todo = append(todo, s.c.S.Targets(ref)...)
		}
	}
	return false
}

// reach tells which closures have an object that is not a member.
type reach int

const (
	reachNone   reach = iota // no snapshot and no layer
	reachShown               // a snapshot, or a layer with the readers of the layer of the context (LYR-ISO-6)
	reachHidden              // only other layers
)

// reach walks from an object to its sources, one level at a time, so a snapshot near the object stops the walk
// early. The set unreached keeps the objects with the value reachNone for the later walks of the call.
func (s *stale) reach(ref string, unreached map[string]struct{}) reach {
	other := false
	shows := func(layer string) bool {
		other = true
		return s.rc.Layer != "" && s.readersOf(layer) == s.readersOf(s.rc.Layer)
	}
	switch s.c.Kind(ref) { // the closure of a root has the root (KND-DEP-3)
	case "snapshot":
		return reachShown
	case "layer":
		if shows(ref) {
			return reachShown
		}
	}
	seen := map[string]struct{}{ref: {}}
	for level := []string{ref}; len(level) > 0; {
		if len(s.c.SourcesOf("snapshot", level)) > 0 {
			return reachShown
		}
		for _, layers := range s.c.SourcesOf("layer", level) {
			for _, layer := range layers {
				if shows(layer) {
					return reachShown
				}
			}
		}
		var next []string
		for _, target := range level {
			s.check()
			for _, source := range s.c.S.Sources(target) {
				_, done := seen[source]
				_, none := unreached[source]
				if !done && !none {
					seen[source] = struct{}{}
					next = append(next, source)
				}
			}
		}
		level = next
	}
	if other {
		return reachHidden
	}
	for r := range seen {
		unreached[r] = struct{}{}
	}
	return reachNone
}

// closure returns the current closure of the roots of a lock (CHG-STL-5).
func (s *stale) closure(roots []string) map[string]struct{} {
	current := map[string]struct{}{}
	queued := map[string]struct{}{}
	var todo []string
	for _, root := range roots { // rule 1
		for _, c := range s.counterparts(root) {
			current[c] = struct{}{}
			if _, done := queued[c]; !done {
				queued[c] = struct{}{}
				todo = append(todo, c)
			}
		}
	}
	seen := map[string]struct{}{}
	for len(todo) > 0 {
		s.check()
		ref := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		for _, target := range s.c.S.Targets(ref) {
			if _, done := seen[target]; done {
				continue
			}
			seen[target] = struct{}{}
			found := s.counterparts(target)
			next := found
			if len(found) == 0 {
				next = []string{target} // rule 3: the walk goes on through the target, which is not in the closure
			}
			for _, n := range next {
				if len(found) > 0 {
					current[n] = struct{}{} // rule 2
				}
				if _, done := queued[n]; !done {
					queued[n] = struct{}{}
					todo = append(todo, n)
				}
			}
		}
	}
	return current
}

// kind returns the kind of an object, or the kind of its removal record if the store removed it (REL-RMV-5).
func (s *stale) kind(ref string) string {
	if kind := s.c.Kind(ref); kind != "" {
		return kind
	}
	if s.removed == nil {
		s.removed = map[string]string{}
		for _, r := range s.c.S.Removals() {
			s.removed[r.Ref] = r.Kind
		}
	}
	return s.removed[ref]
}

// sortedSet returns the strings in ascending order, with no duplicate.
func sortedSet(values []string) []string {
	out := append([]string(nil), values...)
	sort.Strings(out)
	n := 0
	for i, v := range out {
		if i == 0 || v != out[n-1] {
			out[n] = v
			n++
		}
	}
	return out[:n]
}
