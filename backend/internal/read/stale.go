package read

import (
	"maps"
	"sort"

	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/internal/budget"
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
	maxRefs := option(c, "max_refs", staleMaxRefs)
	rc := c.Context()
	s := &stale{c: c, rc: rc, unreached: map[string]struct{}{}}
	out := s.compare(str(c.Request, "lock"), maxRefs)
	if out.above {
		return result(c, rc, nil, true) // CHG-STL-8
	}
	if out.status != "ok" {
		ops.FailWith(out.status, out.reasons...)
	}
	items := make([]envelope.Item, len(out.differences))
	for i, fields := range out.differences {
		items[i] = item(fields...)
	}
	return result(c, rc, items, false)
}

// isMaxTotalRefs tells if a value is a correct `max_total_refs` (CHG-BAT-1).
func isMaxTotalRefs(v jsontext.Value) bool {
	n, ok := v.Int()
	return ok && n >= 1 && n <= ops.StaleManyMaxTotalRefs
}

// staleMemoRefs limits the references that the locks of one call keep for the later locks.
const staleMemoRefs = 1 << 17

// staleManyPart is the number of locks whose descriptors one read gets.
const staleManyPart = 128

// StaleInputsMany is the operation `stale_inputs_many` (CHG-BAT-1 to CHG-BAT-5).
func StaleInputsMany(c *ops.Call) envelope.Envelope {
	c.Form("field_type", ops.Req("context", ops.IsStr), ops.Req("locks", ops.IsRefs), ops.Opt("max_refs", isMaxRefs),
		ops.Opt("max_total_refs", isMaxTotalRefs)) // CHG-BAT-1
	maxRefs, maxTotal := option(c, "max_refs", staleMaxRefs), option(c, "max_total_refs", ops.StaleManyMaxTotalRefs)
	rc := c.Context()
	locks := ops.Strings(field(c.Request, "locks"))
	if len(locks) > ops.StaleManyMaxLocks {
		ops.Fail("incomplete_result") // CHG-BAT-4 limit 1
	}
	type made struct {
		item  envelope.Item
		count int64
	}
	s := newShared(c, rc, staleMemoRefs)
	done := make(map[string]made, len(locks))
	items := make([]envelope.Item, 0, len(locks))
	b := budget.Of(c.Ctx)
	var total int64
	for n, lock := range locks {
		s.check()
		if n%staleManyPart == 0 {
			c.Preload(locks[n:min(n+staleManyPart, len(locks))])
		}
		one, has := done[lock]
		if !has {
			out := s.compareNext(lock, maxRefs)
			one = made{item: lockItem(lock, out), count: out.count}
			done[lock] = one
		}
		if total += one.count; total > maxTotal {
			ops.Fail("incomplete_result") // CHG-BAT-4 limit 2: no part of the items
		}
		b.Item(one.item) // NET-LIM-3: also before the store makes the other items
		items = append(items, one.item)
	}
	return result(c, rc, items, false)
}

// lockItem returns the item of one lock (CHG-BAT-2, CHG-BAT-3).
func lockItem(lock string, out comparison) envelope.Item {
	if out.status != "ok" {
		return envelope.Item{Status: out.status, Reasons: out.reasons, Fields: []jsontext.Member{m("ref", jsontext.S(lock))}}
	}
	closure := "unchanged"
	differences := make([]jsontext.Value, len(out.differences))
	for i, fields := range out.differences {
		closure = "changed"
		differences[i] = jsontext.O(fields...)
	}
	return item(m("ref", jsontext.S(lock)), m("closure", jsontext.S(closure)), m("differences", jsontext.A(differences)))
}

// option returns an optional integer of the request, or its default.
func option(c *ops.Call, name string, otherwise int64) int64 {
	if v, has := c.Request.Get(name); has {
		return count(v)
	}
	return otherwise
}

// comparison is the outcome of one lock. Each difference has the fields of its item (CHG-STL-6).
type comparison struct {
	status      string
	reasons     []envelope.Reason
	differences [][]jsontext.Member
	count       int64 // the count of CHG-STL-8 of an `ok` outcome, or the references in the reasons (CHG-BAT-4)
	above       bool  // the count is above `max_refs` (CHG-STL-8)
}

func refusal(status string, reasons ...envelope.Reason) comparison {
	out := comparison{status: status, reasons: reasons}
	for _, reason := range reasons {
		out.count += int64(len(reason.Refs))
	}
	return out
}

// aboveMaxRefs is the outcome of CHG-STL-8.
func aboveMaxRefs() comparison {
	return comparison{status: "failed", reasons: []envelope.Reason{envelope.R("incomplete_result")}, above: true}
}

// compare compares one lock with the read context (CHG-STL-2 to CHG-STL-8).
func (s *stale) compare(lock string, maxRefs int64) comparison {
	c, rc := s.c, s.rc
	desc, ok := c.Descriptor(lock) // a local output store also has the objects of its device store (BUN-IMP-8)
	if !ok {
		return refusal("not_found", envelope.R("unknown_ref", lock)) // CHG-STL-2
	}
	var roots []string // CHG-STL-3
	switch str(desc, "kind") {
	case "execution-lock":
		roots = append([]string{str(desc, "binding_set")}, ops.Strings(field(desc, "context_inputs"))...)
	case "build-lock":
		roots = ops.Strings(field(desc, "inputs"))
	default:
		return refusal("unsupported", envelope.R("unsupported_target_kind", lock))
	}
	covered := s.covered(roots)
	if s.hides(roots) {
		return refusal("not_found", envelope.R("unknown_ref", lock)) // LYR-ISO-5
	}
	var missing []envelope.Reason
	for _, root := range sortedSet(roots) {
		if len(s.counterparts(root)) == 0 {
			missing = append(missing, envelope.R("not_in_context", root)) // CHG-STL-4
		}
	}
	if len(missing) > 0 && rc.Layer != "" { // LYR-ISO-5: a layered context gives the result of a hidden object
		return refusal("not_found", envelope.R("unknown_ref", lock))
	}
	if len(missing) > 0 {
		return refusal("not_found", missing...)
	}
	current := s.closure(roots)
	var refs []string
	byRef := map[string][]jsontext.Member{}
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
			return aboveMaxRefs()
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
			byRef[x] = append(difference(x, s.kind(x), "revised"), m("revisions", jsontext.A(values)))
		} else {
			byRef[x] = difference(x, s.kind(x), "removed")
		}
	}
	for y := range current {
		s.check()
		_, before := covered[y]
		_, revision := revised[y]
		if !before && !revision {
			if total++; total > maxRefs { // CHG-STL-8
				return aboveMaxRefs()
			}
			refs = append(refs, y)
			byRef[y] = difference(y, s.kind(y), "added")
		}
	}
	sort.Strings(refs)
	differences := make([][]jsontext.Member, len(refs))
	for i, ref := range refs {
		differences[i] = byRef[ref]
	}
	return comparison{status: "ok", differences: differences, count: total}
}

// difference returns the fields that each item of CHG-STL-6 has.
func difference(ref, kind, change string) []jsontext.Member {
	return []jsontext.Member{m("ref", jsontext.S(ref)), m("kind", jsontext.S(kind)), m("change", jsontext.S(change))}
}

// stale has the reads of one call. The locks of one `stale_inputs_many` call share them.
type stale struct {
	c       *ops.Call
	rc      *ops.ReadContext
	named   map[identity][]string // the members by kind and logical ID, read only when a counterpart needs them
	removed map[string]string     // the kind of each removed object (REL-RMV-5)
	// unreached keeps the objects with the value reachNone for the later walks of the call
	unreached map[string]struct{}
	// kept and same keep the `refs` and the counterparts of each object that the call read. They are nil for a call with
	// one lock, which reads the covered closure in one read.
	kept, same map[string][]string
	clear      map[string]struct{} // the objects of the closures of earlier locks with no hidden object (LYR-ISO-5)
	// size is the number of references in the four maps, limit is its limit for a call with many locks, and full tells
	// that `kept` or `same` had no room for a list.
	size, limit int
	full        bool
}

// newShared returns the reads of a call with many locks. The locks share at most `limit` references.
func newShared(c *ops.Call, rc *ops.ReadContext, limit int) *stale {
	s := &stale{c: c, rc: rc, limit: limit}
	s.forget()
	return s
}

// forget drops what the earlier locks keep. The store reads it again if a later lock needs it, so no outcome changes.
func (s *stale) forget() {
	s.kept, s.same, s.unreached, s.clear = map[string][]string{}, map[string][]string{}, map[string]struct{}{}, nil
	s.size, s.full = 0, false
}

// compareNext compares the next lock of a call with many locks. Before a lock, the call keeps `limit` references or
// less. Thus the memory of a call does not grow with the sum of the closures of its locks.
func (s *stale) compareNext(lock string, maxRefs int64) comparison {
	if s.full || s.size > s.limit {
		s.forget()
	}
	return s.compare(lock, maxRefs)
}

// keep puts a list into `kept` or `same` if the limit has room for it.
func (s *stale) keep(memo map[string][]string, ref string, out []string) {
	switch cost := 1 + len(out); {
	case memo == nil:
	case s.size+cost > s.limit:
		s.full = true
	default:
		s.size += cost
		memo[ref] = out
	}
}

// targets returns the `refs` of an object (KND-DEP-2).
func (s *stale) targets(ref string) []string {
	if s.kept == nil {
		return s.c.S.Targets(ref)
	}
	out, has := s.kept[ref]
	if !has {
		out = s.c.S.Targets(ref)
		s.keep(s.kept, ref, out)
	}
	return out
}

// covered returns the covered closure of the roots of a lock (CHG-STL-3).
func (s *stale) covered(roots []string) map[string]struct{} {
	if s.kept == nil {
		return s.c.References(roots...)
	}
	seen := map[string]struct{}{}
	todo := append([]string(nil), roots...)
	for len(todo) > 0 {
		s.check()
		ref := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if _, done := seen[ref]; !done {
			seen[ref] = struct{}{}
			todo = append(todo, s.targets(ref)...)
		}
	}
	return seen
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
	out, has := s.same[ref]
	if !has {
		out = s.findCounterparts(ref)
		s.keep(s.same, ref, out)
	}
	return out
}

func (s *stale) findCounterparts(ref string) []string {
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
	todo := append([]string(nil), roots...)
	for len(todo) > 0 {
		s.check()
		ref := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		_, done := seen[ref]
		_, shown := s.clear[ref]
		if done || shown {
			continue
		}
		seen[ref] = struct{}{}
		if s.rc.Has(ref) {
			continue
		}
		switch s.reach(ref) {
		case reachHidden:
			return true
		case reachNone:
			todo = append(todo, s.targets(ref)...)
		}
	}
	s.size += len(seen)
	if s.clear == nil {
		s.clear = seen
	} else {
		maps.Copy(s.clear, seen)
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
// early.
func (s *stale) reach(ref string) reach {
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
				_, none := s.unreached[source]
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
	s.size += len(seen)
	for r := range seen {
		s.unreached[r] = struct{}{}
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
		for _, target := range s.targets(ref) {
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
