package ops

import (
	"context"
	"io"
	"slices"
	"sort"

	"github.com/mohanraj00/aavanam/backend/core/check"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
)

// Call is one call of an operation.
type Call struct {
	Ctx       context.Context
	Store     *Store
	S         Session
	Operation string
	Request   jsontext.Value // a JSON object from the Lenient reader: the operation checks each field
	Raw       io.Reader      // the raw bundle of an `import` in place of its request, or nil (BUN-RAW-4)

	removed     map[string]struct{} // the value of Removed for this call
	removedRead bool
	// epoch is the removal epoch of the storage at the start of the call. The call keeps a parsed
	// descriptor in the store only while the store has this epoch. Thus a call that read an object before a
	// removal does not put it back after the store dropped it (REL-RMV-7).
	epoch int64
	// synced tells that the storage of the call has a removal epoch (RemovalEpoch).
	synced bool
	// number is the position of the call in the order of the calls of the store. The descriptor cache uses it.
	number int64
	// swept tells that the call took out each descriptor that it can take out of the cache, and noRoom tells
	// that the cache then had no room for a descriptor of the call. The lock of the store protects both.
	swept, noRoom bool
}

// On returns a call of the same operation and request on a different store, for example on the local
// output store of a device store (BUN-IMP-7).
func (c *Call) On(store *Store) *Call {
	session := store.Storage.Session(c.Ctx)
	// The checks of the call read the store before this point. The second session gets the epoch of the
	// start of the call, so its update stops if a removal committed after those checks (LIF-GC-5).
	if carrier, has := session.(RemovalSeen); has && c.synced {
		carrier.SeeRemovalEpoch(c.epoch)
	}
	return &Call{Ctx: c.Ctx, Store: store, S: session, Operation: c.Operation, Request: c.Request, epoch: c.epoch, synced: c.synced, number: store.calls.Add(1)}
}

// DescriptorIn returns the normal descriptor of a reference from a reader, for example from an update. A stored
// descriptor that does not agree with its reference stops the call with `descriptor_mismatch` (CTX-CHK-2).
func DescriptorIn(r Reader, ref string) (jsontext.Value, bool) {
	value, _, ok := readDescriptor(r, ref)
	return value, ok
}

func readDescriptor(r Reader, ref string) (jsontext.Value, int64, bool) {
	_, text, ok := r.Object(ref)
	if !ok {
		return jsontext.Value{}, 0, false
	}
	return Stored(ref, text), int64(len(text)), true
}

// Descriptor returns the normal descriptor of a reference in the store. The caller does not change it. The
// store keeps only descriptors that agree with their reference (CTX-CHK-1).
func (c *Call) Descriptor(ref string) (jsontext.Value, bool) {
	s := c.Store
	s.mu.RLock()
	value, ok := c.cached(ref)
	s.mu.RUnlock()
	if ok {
		return value, true
	}
	value, size, ok := readDescriptor(c.S, ref)
	if !ok {
		return jsontext.Value{}, false
	}
	s.mu.Lock()
	if s.epoch == c.epoch {
		c.keepDescriptor(ref, value, size)
	}
	s.mu.Unlock()
	return value, true
}

// Kind returns the kind of an object in the store. An object that is not in the store gives "".
func (c *Call) Kind(ref string) string {
	desc, ok := c.Descriptor(ref)
	if !ok {
		return ""
	}
	return check.Kind(desc)
}

// Env returns the view of the store for the checks of package check.
func (c *Call) Env() check.Env {
	return check.Env{Lookup: c.Descriptor, Data: c.S.Blob}
}

// Preload tries to keep the descriptors of a list for later calls of Descriptor.
// It reads bounded parts and stops if the cache has no room for this call. A
// later Descriptor call reads a descriptor that the cache did not keep.
func (c *Call) Preload(refs []string) {
	if _, ok := c.S.(BatchReader); !ok {
		return
	}
	for start := 0; start < len(refs); start += descriptorPreloadPart {
		if c.descriptorCacheFull() {
			return
		}
		if err := c.Ctx.Err(); err != nil {
			Raise(err)
		}
		c.DescriptorBatch(refs[start:min(start+descriptorPreloadPart, len(refs))])
	}
}

// EachDescriptor calls each for the references of a list, in the order of the list, with what Descriptor gives. It reads
// the descriptors in parts and uses the values of a part also if the cache has no room for them. Thus an operation that
// needs each descriptor of a large list makes one read for each part, and not one for each descriptor.
func (c *Call) EachDescriptor(refs []string, each func(ref string, desc jsontext.Value, ok bool)) {
	_, batched := c.S.(BatchReader)
	var kept [descriptorPreloadPart]jsontext.Value
	var has [descriptorPreloadPart]bool
	for start := 0; start < len(refs); start += descriptorPreloadPart {
		if err := c.Ctx.Err(); err != nil {
			Raise(err)
		}
		part := refs[start:min(start+descriptorPreloadPart, len(refs))]
		var absent []string
		c.Store.mu.RLock()
		for n, ref := range part {
			if kept[n], has[n] = c.cached(ref); !has[n] {
				absent = append(absent, ref)
			}
		}
		c.Store.mu.RUnlock()
		var values map[string]jsontext.Value
		if batched && len(absent) > 0 {
			values = c.DescriptorBatch(absent)
		}
		for n, ref := range part {
			desc, ok := kept[n], has[n]
			if !ok {
				desc, ok = values[ref]
			}
			if !ok { // absent, or not equal to its reference: Descriptor gives the outcome (CTX-CHK-2)
				desc, ok = c.Descriptor(ref)
			}
			each(ref, desc, ok)
		}
	}
}

// Deferred returns each descriptor of a list that a deferred record names (BUN-IMP-12).
func (c *Call) Deferred(refs []string) map[string]bool {
	if batch, ok := c.S.(BatchReader); ok {
		return batch.Deferred(refs)
	}
	out := map[string]bool{}
	for _, ref := range refs {
		if c.S.HasDeferred(ref) {
			out[ref] = true
		}
	}
	return out
}

// Blob returns the bytes of a payload of a descriptor. If the descriptor has a deferred record, the bytes
// are available only after its deferred checks pass (BUN-IMP-12). Bytes that fail a check, or whose check
// is not complete, use the read rules of absent bytes.
func (c *Call) Blob(digest, ref string) ([]byte, bool) {
	data, ok := c.S.Blob(digest)
	if !ok {
		return nil, false
	}
	return c.checked(data, ref, c.S.HasDeferred(ref))
}

// Blobs returns the bytes of each digest of a list that the store has, with no deferred check. A storage
// with BatchReader gives them in one read. The caller applies Checked to the bytes of a descriptor.
func (c *Call) Blobs(digests []string) map[string][]byte {
	if batch, ok := c.S.(BatchReader); ok {
		return batch.Blobs(digests)
	}
	out := make(map[string][]byte, len(digests))
	for _, digest := range digests {
		if data, ok := c.S.Blob(digest); ok {
			out[digest] = data
		}
	}
	return out
}

// HasBlobs returns each digest of a list whose bytes the store has, with no deferred check. A storage with
// BlobPresence reads no bytes.
func (c *Call) HasBlobs(digests []string) map[string]bool {
	if presence, ok := c.S.(BlobPresence); ok {
		return presence.HasBlobs(digests)
	}
	out := make(map[string]bool, len(digests))
	for _, digest := range digests {
		if _, ok := c.S.Blob(digest); ok {
			out[digest] = true
		}
	}
	return out
}

// Checked is the second part of Blob, for bytes that the caller read with Blobs: it applies the deferred
// checks of a descriptor to bytes that the store has (BUN-IMP-12). `deferred` tells if the descriptor has
// a deferred record, for example from Deferred.
func (c *Call) Checked(data []byte, ref string, deferred bool) ([]byte, bool) {
	return c.checked(data, ref, deferred)
}

// checked applies the deferred checks of a descriptor to bytes that the store has (BUN-IMP-12).
func (c *Call) checked(data []byte, ref string, deferred bool) ([]byte, bool) {
	if !deferred {
		return data, true
	}
	desc, _ := c.Descriptor(ref)
	env := c.Env()
	if env.Payloads(desc) != nil || env.Content(desc) != nil {
		return nil, false
	}
	return data, true
}

// ClosureIn returns the roots and each reference that their references reach (KND-DEP-3), from a reader.
// The walk follows the kept `refs` of a removed object, so the result can have a reference that names no
// object of the store (REL-RMV-8).
func ClosureIn(r Reader, roots []string) map[string]struct{} {
	seen := make(map[string]struct{}, len(roots))
	todo := append([]string(nil), roots...)
	for _, root := range roots {
		seen[root] = struct{}{}
	}
	for len(todo) > 0 {
		ref := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		for _, target := range r.Targets(ref) {
			if _, ok := seen[target]; !ok {
				seen[target] = struct{}{}
				todo = append(todo, target)
			}
		}
	}
	return seen
}

// References returns the roots and each reference that their references reach (KND-DEP-3). The result has
// the removed objects of the closure also, as references (REL-RMV-8). A storage with ClosureIndex gives the
// closure of each root in one read.
func (c *Call) References(roots ...string) map[string]struct{} {
	index, ok := c.S.(ClosureIndex)
	if !ok {
		return ClosureIn(c.S, roots)
	}
	seen := make(map[string]struct{}, len(roots))
	for _, root := range roots {
		if _, done := seen[root]; done {
			continue // the root is in the closure of an earlier root, and its closure is too
		}
		for _, member := range index.Closure(root) {
			seen[member] = struct{}{}
		}
	}
	return seen
}

// Closure returns the roots and each object that their references reach (KND-DEP-3), without the removed
// objects (REL-RMV-8). An object that a root reaches only through a removed object is in the result.
func (c *Call) Closure(roots ...string) map[string]struct{} {
	seen := c.References(roots...)
	for ref := range c.Removed() {
		delete(seen, ref)
	}
	return seen
}

// RemovedOf returns each reference of the list that Removed has. A storage with RemovedReader gives them without the
// full list.
func (c *Call) RemovedOf(refs []string) map[string]bool {
	if reader, ok := c.S.(RemovedReader); ok && !c.removedRead && c.Store.Role == Writer {
		return reader.RemovedOf(refs)
	}
	out := map[string]bool{}
	removed := c.Removed()
	for _, ref := range refs {
		if _, gone := removed[ref]; gone {
			out[ref] = true
		}
	}
	return out
}

// HasRemoved tells if Removed has a reference. A storage with RemovedReader answers without the full list.
func (c *Call) HasRemoved() bool {
	if reader, ok := c.S.(RemovedReader); ok && !c.removedRead && c.Store.Role == Writer {
		return reader.HasRemoved()
	}
	return len(c.Removed()) > 0
}

// Removed returns the references that name a removed object: a removal record has the reference, and the
// store does not have the object (REL-RMV-7). Only a writer store has removal records (REL-RMV-1). The call
// reads the list one time. The caller does not change the result.
func (c *Call) Removed() map[string]struct{} {
	if !c.removedRead {
		c.removed, c.removedRead = nil, true
		if c.Store.Role == Writer {
			refs := c.S.RemovedRefs()
			c.removed = make(map[string]struct{}, len(refs))
			for _, ref := range refs {
				c.removed[ref] = struct{}{}
			}
		}
	}
	return c.removed
}

// Outside returns one reason for each object in the closure of the roots that a bundle or a lock of the
// read context cannot have, in the ascending order of the references (REL-RMV-10, REL-RMV-13). A removed
// object gives `removed`. An object that the context reported in `removed`, and that a later `put` added
// again, gives the reason of an object that is not in the context (CTX-OPN-4, LYR-ISO-2).
//
// The storage keeps the closure of each root of a context without the objects that a removal took before
// the open (REL-RMV-8), and each root of the list is a member. Thus an object of the closure that the store
// has and that the storage does not keep for the context is an object of the second case. Only an object
// with a removal record can be in one of the two cases, and only a writer store has removal records
// (REL-RMV-1).
func (rc *ReadContext) Outside(roots ...string) []envelope.Reason {
	c := rc.call
	if c.Store.Role != Writer {
		return nil
	}
	records := c.S.Removals()
	if len(records) == 0 {
		return nil
	}
	closure, removed := c.References(roots...), c.Removed()
	outside := "not_in_context"
	if rc.Layer != "" {
		outside = "unknown_ref"
	}
	codes := map[string]string{} // one reason for a reference with more than one removal record
	for _, record := range records {
		if _, in := closure[record.Ref]; !in {
			continue
		}
		if _, gone := removed[record.Ref]; gone {
			codes[record.Ref] = "removed"
		} else if !c.S.IsMember(rc.ID, record.Ref) {
			codes[record.Ref] = outside
		}
	}
	refs := make([]string, 0, len(codes))
	for ref := range codes {
		refs = append(refs, ref)
	}
	sort.Strings(refs)
	out := make([]envelope.Reason, len(refs))
	for n, ref := range refs {
		out[n] = envelope.R(codes[ref], ref)
	}
	return out
}

// Forget drops what the call and its store keep in memory for each reference of the list, after an update
// of the call removed the objects (REL-RMV-7).
func (c *Call) Forget(refs []string) {
	c.Store.Forget(refs)
	c.removed, c.removedRead = nil, false
}

// Sorted returns the members of a set in ascending order.
func Sorted(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for member := range set {
		out = append(out, member)
	}
	sort.Strings(out)
	return out
}

// ReadContext is the read context of a call (CTX-OPN-3).
type ReadContext struct {
	ID string
	// Roots has the resolved roots of the context. A layered context has one root, its base snapshot
	// (LYR-OPN-3).
	Roots []string
	// Layer is the layer of a layered context (LYR-PRE-2), or "" for a read context with no layer.
	Layer string
	// Indexes has the indexes of `indexes` of a layered context (IDX-LAY-3). They are members.
	Indexes      []string
	Capabilities []string
	call         *Call
	excluded     map[string]struct{} // the value of Excluded for this call
}

// Has tells if an object is a member of the read context (CTX-VIW-1, LYR-PRE-2).
func (rc *ReadContext) Has(ref string) bool {
	if !rc.call.S.IsMember(rc.ID, ref) {
		return false
	}
	if rc.Layer == "" {
		return true
	}
	_, out := rc.Excluded()[ref]
	return !out
}

// Members returns the members of the read context, in ascending order. The caller does not change it.
func (rc *ReadContext) Members() []string {
	return rc.Memo("members", func() (any, int) {
		members := rc.call.S.Members(rc.ID)
		if rc.Layer == "" {
			return members, len(members)
		}
		excluded := rc.Excluded()
		kept := make([]string, 0, len(members))
		for _, ref := range members {
			if _, out := excluded[ref]; !out {
				kept = append(kept, ref)
			}
		}
		return kept, len(kept)
	}).([]string)
}

// HasEach returns each reference of the list that names a member of the read context, as Has does. A storage
// with SelectiveReader gives them in one read.
func (rc *ReadContext) HasEach(refs []string) map[string]bool {
	var out map[string]bool
	if selective, ok := rc.call.S.(SelectiveReader); ok {
		out = selective.MembersOf(rc.ID, refs)
	} else {
		out = make(map[string]bool, len(refs))
		for _, ref := range refs {
			if rc.call.S.IsMember(rc.ID, ref) {
				out[ref] = true
			}
		}
	}
	if rc.Layer != "" {
		excluded := rc.Excluded()
		for ref := range out { // the list can be much shorter than the excluded objects
			if _, has := excluded[ref]; has {
				delete(out, ref)
			}
		}
	}
	return out
}

// SourcesOf returns, for each reference of the list, the objects of one kind that are members of the read context, as
// Has decides, and whose `refs` have the reference. With a storage that has KindSourceReader, the work does not
// increase with the sources outside the context that the operation would only discard.
func (rc *ReadContext) SourcesOf(kind string, refs []string) map[string][]string {
	var out map[string][]string
	keep := func(string) bool { return true }
	if reader, ok := rc.call.S.(KindSourceReader); ok {
		out = reader.MemberSourcesOf(rc.ID, kind, refs)
		if rc.Layer != "" {
			excluded := rc.Excluded()
			keep = func(ref string) bool { _, has := excluded[ref]; return !has }
		}
	} else {
		out = rc.call.SourcesOf(kind, refs)
		var all []string
		for _, sources := range out {
			all = append(all, sources...)
		}
		members := rc.HasEach(all)
		keep = func(ref string) bool { return members[ref] }
	}
	for ref, sources := range out {
		if sources = slices.DeleteFunc(sources, func(source string) bool { return !keep(source) }); len(sources) > 0 {
			out[ref] = sources
		} else {
			delete(out, ref)
		}
	}
	return out
}

// SourcesOf returns, for each reference of the list, the objects of one kind whose `refs` have the reference.
// A storage with SelectiveReader gives them in one read.
func (c *Call) SourcesOf(kind string, refs []string) map[string][]string {
	if selective, ok := c.S.(SelectiveReader); ok {
		return selective.SourcesOf(kind, refs)
	}
	out := map[string][]string{}
	for _, ref := range refs {
		for _, source := range c.S.Sources(ref) {
			if c.Kind(source) == kind {
				out[ref] = append(out[ref], source)
			}
		}
	}
	return out
}

// View returns the base snapshot and the layer of a layered context (LYR-LCK-1), or nil.
func (rc *ReadContext) View() []string {
	if rc.Layer == "" {
		return nil
	}
	return []string{rc.Roots[0], rc.Layer}
}

// Excluded returns the objects that the storage keeps for a layered context and that are not members of
// it. The storage keeps the closure of the base snapshot and the closure of the layer. It also keeps the
// closure of each index of the context, which adds only the index: its snapshot is the base snapshot
// (IDX-LAY-2). The members are the objects of LYR-PRE-2 and the indexes (IDX-LAY-3). Thus the result has
// each replaced member (LYR-PRE-1) and each object that only a replaced member reaches. A read context
// with no layer has no such object.
func (rc *ReadContext) Excluded() map[string]struct{} {
	if rc.Layer == "" {
		return nil
	}
	if rc.excluded == nil {
		rc.excluded = rc.Memo("excluded", func() (any, int) {
			c := rc.call
			out := c.unreached(rc.Roots[0], rc.Layer, rc, func(ref string) bool { return c.S.IsMember(rc.ID, ref) })
			return out, len(out)
		}).(map[string]struct{})
	}
	return rc.excluded
}

// Unreached returns the objects in the closure of a base snapshot and of a layer that are not members of
// their layered context (LYR-PRE-2). `stored` tells if an object is in one of the two closures.
//
// A layer member replaces a base member with the same kind and the same `logical_id` (LYR-PRE-1). An
// object is a member if a reference path from a kept member or from a layer member reaches it, and the
// path has no replaced member. An object that is not in the closure of a replaced member has no path with
// a replaced member, so it is a member. Thus the walk reads only the closures of the replaced members.
func (c *Call) Unreached(base, layer string, stored func(ref string) bool) map[string]struct{} {
	return c.unreached(base, layer, nil, stored)
}

func (c *Call) unreached(base, layer string, rc *ReadContext, stored func(string) bool) map[string]struct{} {
	type key struct{ kind, id string }
	baseMembers, layerMembers := c.S.Targets(base), c.S.Targets(layer)
	c.Preload(append(append([]string(nil), baseMembers...), layerMembers...))
	keyOf := func(ref string) (key, bool) {
		desc, _ := c.Descriptor(ref)
		id, has := desc.Get("logical_id")
		return key{check.Kind(desc), id.Str}, has // a member without a logical ID replaces no member
	}
	given := make(map[string]struct{}, len(layerMembers))
	keys := map[key]struct{}{}
	for _, ref := range layerMembers {
		given[ref] = struct{}{}
		if k, has := keyOf(ref); has {
			keys[k] = struct{}{}
		}
	}
	replaced := map[string]struct{}{}
	var roots []string
	for _, ref := range baseMembers {
		if _, isLayerMember := given[ref]; isLayerMember {
			continue
		}
		if k, has := keyOf(ref); has {
			if _, found := keys[k]; found {
				replaced[ref] = struct{}{}
				roots = append(roots, ref)
			}
		}
	}
	if len(replaced) == 0 {
		return map[string]struct{}{}
	}
	// Each reference that can have a path with a replaced member. The set has the removed objects of these
	// closures also, as references: a path goes through the kept `refs` of a removed object (REL-RMV-8). Thus
	// the result does not change when a later `put` adds a removed object again (REL-RMV-13).
	doubt := c.References(roots...)
	// A removed source can still start a path through its kept references (REL-RMV-8).
	// Read the closures of the base and layer only if a removal record can start a path.
	var all map[string]struct{}
	inClosure := func(ref string) bool {
		if all == nil {
			all = c.References(base, layer)
		}
		_, in := all[ref]
		return in
	}
	kept := make(map[string]struct{}, len(baseMembers))
	for _, ref := range baseMembers {
		kept[ref] = struct{}{}
	}
	// The start of the walk: each object in doubt that is a kept member or a layer member, or that an
	// object with no doubt refers to. That object is a member, as the comment of this function shows.
	reached := map[string]struct{}{}
	var todo []string
	var candidates []string
	for ref := range doubt {
		if _, out := replaced[ref]; out {
			continue
		}
		_, isKept := kept[ref]
		_, isGiven := given[ref]
		if isKept || isGiven {
			todo = append(todo, ref)
		} else {
			candidates = append(candidates, ref)
		}
	}
	eligible := func(source string) bool {
		_, inDoubt := doubt[source]
		return !inDoubt && source != base && source != layer
	}
	todo = append(todo, c.sourceStarts(rc, candidates, stored, eligible, inClosure)...)
	for _, ref := range todo {
		reached[ref] = struct{}{}
	}
	for len(todo) > 0 {
		ref := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		for _, target := range c.S.Targets(ref) {
			if _, out := replaced[target]; out {
				continue
			}
			if _, seen := reached[target]; !seen {
				reached[target] = struct{}{}
				todo = append(todo, target)
			}
		}
	}
	out := map[string]struct{}{}
	for ref := range doubt {
		if _, ok := reached[ref]; !ok && ref != base && ref != layer {
			out[ref] = struct{}{}
		}
	}
	return out
}

func (c *Call) sourceStarts(rc *ReadContext, refs []string, stored, eligible, inClosure func(string) bool) []string {
	var starts []string
	if len(refs) == 0 {
		return starts
	}
	if batch, ok := c.S.(ContextSourceReader); ok && rc != nil {
		members := batch.MemberSources(rc.ID, refs)
		var pending []string
		for _, ref := range refs {
			if slices.ContainsFunc(members[ref], eligible) {
				starts = append(starts, ref)
			} else if c.Store.Role == Writer {
				pending = append(pending, ref)
			}
		}
		if len(pending) > 0 {
			removed := batch.RemovalSources(rc.ID, pending)
			for _, ref := range pending {
				if slices.ContainsFunc(removed[ref], func(source string) bool { return eligible(source) && inClosure(source) }) {
					starts = append(starts, ref)
				}
			}
		}
		return starts
	}
	for _, ref := range refs {
		for _, source := range c.S.Sources(ref) {
			if eligible(source) && (stored(source) || c.Store.Role == Writer && c.S.HasRemoval(source) && inClosure(source)) {
				starts = append(starts, ref)
				break
			}
		}
	}
	return starts
}

// Memo returns a value that is a function of the content of the read context, for example a list of its
// members. The content of a context does not change (CTX-OPN-2), and a descriptor does not change
// (IDN-CAN-1). Thus the store keeps the value for the next call with the context, and `build` runs only
// if the store does not have the value. `build` returns the value and its cost: the number of references
// that the value keeps. The caller does not change the value.
func (rc *ReadContext) Memo(name string, build func() (value any, cost int)) any {
	s := rc.call.Store
	key := memoKey{rc.ID, name}
	s.mu.RLock()
	entry, ok := s.memo[key]
	s.mu.RUnlock()
	if ok {
		return entry.value
	}
	value, cost := build()
	if cost == 0 {
		cost = 1
	}
	s.mu.Lock()
	if _, ok := s.memo[key]; !ok && s.epoch == rc.call.epoch && cost >= 0 && cost <= MemoLimit {
		if s.memoCost+cost > MemoLimit {
			for oldKey, old := range s.memo {
				delete(s.memo, oldKey)
				s.memoCost -= old.cost
				if s.memoCost+cost <= MemoLimit {
					break
				}
			}
		}
		s.memo[key] = memoValue{value, cost}
		s.memoCost += cost
	}
	s.mu.Unlock()
	return value
}

// Locate returns the reason code of a reference that is not in the read context, or "" (QRY-GET-2, CTX-OPN-4).
// A layered context gives `unknown_ref` also for an object that the store has, so the reason does not
// show that the store has an object of a different scope (LYR-ISO-2).
func (rc *ReadContext) Locate(ref string) string {
	if rc.Has(ref) {
		return ""
	}
	if rc.Layer == "" {
		if _, _, ok := rc.call.S.Object(ref); ok { // a damaged descriptor is also in the store
			return "not_in_context"
		}
	}
	return "unknown_ref"
}

// Context returns the read context that the request names (CTX-OPN-3). A field `context` that is not a
// string gives `field_type`. A context that the store does not keep, or whose declared life ended at the
// time of the store clock, gives `context_expired` (CTX-LIF-2, CTX-LIF-5). If the
// operation of the call needs a capability that the context does not have, the result is
// `capability_unavailable` (CTX-PRJ-4).
func (c *Call) Context() *ReadContext {
	id, _ := c.Request.Get("context")
	if id.Kind != jsontext.String {
		Fail("field_type")
	}
	rc := c.Open(id.Str)
	if capability, ok := c.need(); ok && !contains(rc.Capabilities, capability) {
		FailWith("unsupported", envelope.Reason{Code: "capability_unavailable", Capabilities: []string{capability}})
	}
	if listings[c.Operation] {
		rc.Check() // CTX-CHK-4
	}
	return rc
}

// need returns the capability that the call needs in its read context (CTX-PRJ-1, CRD-TXT-8 step 5).
func (c *Call) need() (string, bool) {
	if c.Operation == "search_text" {
		if rule, ok := c.Request.Get("word_rule"); ok {
			return rule.Str, true
		}
	}
	capability, ok := needs[c.Operation]
	return capability, ok
}

// openRecord returns the record of an open read context. An identity of a context that ended, also by the end of
// its declared life, stops the call with `context_expired` (CTX-LIF-2, CTX-LIF-5).
func (c *Call) openRecord(id string) ContextRecord {
	record, ok := c.S.Context(id)
	if !ok || (record.Expires != 0 && c.Store.Millis() >= record.Expires) {
		Fail("context_expired")
	}
	return record
}

// Open returns the open read context with an identity, with no check of a capability and of the stored
// descriptors. For example, `export` opens its base context (BUN-DLT-1).
func (c *Call) Open(id string) *ReadContext {
	record := c.openRecord(id)
	rc := &ReadContext{ID: id, Roots: record.Roots, Capabilities: record.Capabilities, call: c}
	if c.layered(record) {
		rc.Roots, rc.Layer, rc.Indexes = record.Roots[:1:1], record.Roots[1], record.Roots[2:]
	}
	return rc
}

// layered tells if a record is the record of a layered context: the base snapshot, the layer (LYR-OPN-3),
// and then each index of `indexes` (IDX-LAY-1). Only a layered context has a root of kind `layer`:
// `open_context` refuses that kind as a root (CTX-OPN-1).
func (c *Call) layered(record ContextRecord) bool {
	if len(record.Roots) < 2 {
		return false
	}
	c.Store.mu.RLock()
	desc, ok := c.cached(record.Roots[1])
	c.Store.mu.RUnlock()
	if ok {
		return check.Kind(desc) == "layer"
	}
	kind, _, _ := c.S.Object(record.Roots[1]) // a damaged root does not stop the read of a different member (CRD-READ-6)
	return kind == "layer"
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// Envelope returns an envelope of the operation of the call with an item list.
func (c *Call) Envelope(status string, reasons []envelope.Reason, items []envelope.Item) envelope.Envelope {
	return envelope.Envelope{Status: status, Reasons: reasons, Operation: jsontext.S(c.Operation), HasItems: true, Items: items}
}

// Result returns the envelope of the items of a complete read or write, with the status of rules 4 to 6 of
// STS-ENV-3.
func (c *Call) Result(items []envelope.Item) envelope.Envelope {
	status, reasons := envelope.Summary(items, Permits(c.Operation))
	return c.Envelope(status, reasons, items)
}

// Bounded returns the envelope of the items of an operation that a declared bound stopped (STS-ENV-3 rules
// 2 and 3).
func (c *Call) Bounded(items []envelope.Item) envelope.Envelope {
	ok, bad := 0, 0
	for _, i := range items {
		if i.Status == "ok" {
			ok++
		} else {
			bad++
		}
	}
	if ok == 0 || !Permits(c.Operation) {
		return c.Envelope("failed", []envelope.Reason{{Code: "incomplete_result"}}, nil)
	}
	reasons := []envelope.Reason{{Code: "bounds_reached"}}
	if bad > 0 {
		reasons = append(reasons, envelope.Reason{Code: "items_not_ok"})
	}
	return c.Envelope("partial", reasons, items)
}
