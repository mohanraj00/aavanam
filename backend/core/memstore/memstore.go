// Package memstore is a storage in memory, for tests and for the conformance driver. It keeps nothing
// after the process ends.
//
// This package is exported only for the use of the module reference of this project. It is experimental,
// and the Go promise of a v1 tag does not apply to it (docs/COMPATIBILITY.md).
package memstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/diagnostics"
)

type object struct {
	kind       string
	text       []byte
	collection string // the collection of a snapshot, or the base collection of a layer
}

type producerKey struct{ producer, key string }

type logKey struct{ producer, log string }

type state struct {
	advance    bool // the update removed content: its commit increments the removal epoch
	objects    map[string]object
	targets    map[string][]string
	sources    map[string]map[string]struct{}
	snapshots  map[string]int // the number of snapshots of each collection
	layers     map[string]int // the number of layers of each base collection (LYR-DEF-5)
	blobs      map[string][]byte
	deferred   map[string]map[string]struct{} // digest, then ref
	heads      map[string]string
	sections   map[string]string
	gates      map[string]struct{}
	candidates map[string]ops.Candidate
	// conditional has the candidates with a condition, and required has the required names of each target
	// collection. An update replaces an inner set, and it does not change it.
	conditional map[string]ops.ConditionalCandidate
	required    map[string]map[string]struct{}
	published   map[string]struct{}
	log         []ops.Publication
	contexts    map[string]ops.ContextRecord
	members     map[string]map[string]struct{}
	producer    map[producerKey][]byte
	removals    map[string][]ops.Removal
	entries     map[logKey][]ops.Entry
	gone        []ops.RemovalRecord    // the removal records of the Evidence section (REL-RMV-5)
	imports     [][]string             // the roots of each `ok` import of a device store (BUN-RMV-4)
	active      *activeSet             // the active set of a device store, or nil (BUN-SET-1)
	trust       map[string]string      // the trust state of a device store, by its part (SGN-KEY-1)
	requires    map[string]requirement // the requirement record of a device store: the entry of each statement digest (SGN-SET-5)
	tokens      map[string][]uint64    // derived: the different word tokens of a text digest, in ascending order
	words       map[string]*[]uint64   // derived: the same for aavanam/text/v2. Nil is a digest with the words of `tokens`
	tables      map[string]*table      // derived: the columns and the rows of a table digest
}

// table is one entry of the row cache (ops.RowCache).
type table struct {
	columns []string
	rows    [][]byte
}

func newState() *state {
	return &state{
		objects: map[string]object{}, targets: map[string][]string{}, sources: map[string]map[string]struct{}{},
		snapshots: map[string]int{}, layers: map[string]int{}, blobs: map[string][]byte{}, deferred: map[string]map[string]struct{}{},
		heads: map[string]string{}, sections: map[string]string{}, gates: map[string]struct{}{},
		conditional: map[string]ops.ConditionalCandidate{}, required: map[string]map[string]struct{}{},
		candidates: map[string]ops.Candidate{}, published: map[string]struct{}{}, contexts: map[string]ops.ContextRecord{},
		members: map[string]map[string]struct{}{}, producer: map[producerKey][]byte{}, removals: map[string][]ops.Removal{},
		entries: map[logKey][]ops.Entry{}, tokens: map[string][]uint64{}, words: map[string]*[]uint64{}, tables: map[string]*table{}, trust: map[string]string{},
		requires: map[string]requirement{},
	}
}

// Store is one store in memory. A local output store reads the content of its device store (BUN-IMP-8).
type Store struct {
	mu     sync.RWMutex
	st     *state
	device *Store
	output *Store // the local output store of a device store, or nil
	// epoch is the number of updates of this store that removed content (ops.RemovalEpoch).
	epoch atomic.Int64
}

// removals returns the removal epoch that a call of the store reads. A local output store reads the
// objects of its device store (BUN-IMP-8), and a removal changes only the device store, so the two stores
// have the epoch of the device store.
func (s *Store) removals() *atomic.Int64 {
	if s.device != nil {
		return &s.device.epoch
	}
	return &s.epoch
}

// seen has the removal epoch at the start of a call.
type seen struct {
	known bool
	epoch int64
}

// New returns an empty store.
func New() *Store { return &Store{st: newState()} }

// Output returns an empty local output store of a device store. A device store has one local output
// store (BUN-IMP-5), so the application calls it one time.
func (s *Store) Output() *Store {
	out := &Store{st: newState(), device: s}
	s.mu.Lock()
	s.output = out
	s.mu.Unlock()
	return out
}

// Reset removes each record of the store.
func (s *Store) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.st = newState()
}

// Session returns the store for one call. The context gives the deadline of the call.
func (s *Store) Session(ctx context.Context) ops.Session {
	work := diagnostics.WorkOf(ctx)
	work.MeasuresLock()
	return session{s, &seen{}, work, ctx}
}

// session reads with the read lock of the store. An update has the write lock for all of its work.
type session struct {
	s    *Store
	seen *seen // the removal epoch at the start of the call
	work *diagnostics.Work
	ctx  context.Context
}

// live stops a call whose context ended. A lock has no deadline of its own, so a call can wait for an update until its
// context is at its end. It must then read and write nothing (STS-MAL-2).
func (v session) live() {
	if err := v.ctx.Err(); err != nil {
		ops.Raise(err)
	}
}

// rlock takes the read lock of a store. If the lock is not free, it measures the wait, and the call stops if its context
// ended in the wait.
func (v session) rlock(s *Store) {
	if s.mu.TryRLock() {
		return
	}
	wait := v.work.Now()
	s.mu.RLock()
	v.work.LockWait(wait)
	if err := v.ctx.Err(); err != nil {
		s.mu.RUnlock()
		ops.Raise(err)
	}
}

// RemovalEpoch returns the removal epoch of the store (ops.RemovalEpoch). The session keeps it: an update
// of the session that finds a different epoch stops before its first write (ops.ErrRemoved).
func (v session) RemovalEpoch() int64 {
	epoch := v.s.removals().Load()
	v.seen.known, v.seen.epoch = true, epoch
	return epoch
}

// SeeRemovalEpoch gives the session the epoch that a call read at its start (ops.RemovalSeen).
func (v session) SeeRemovalEpoch(epoch int64) { v.seen.known, v.seen.epoch = true, epoch }

func (v session) Update(fn func(tx ops.Tx)) {
	if v.s.device != nil { // the order is always the device store, then the output store
		v.rlock(v.s.device)
		defer v.s.device.mu.RUnlock()
	}
	wait := v.work.Now()
	v.s.mu.Lock()
	v.work.LockWait(wait)
	defer v.s.mu.Unlock()
	v.live()
	// The checks of the call read the store before this update had the lock. If an update removed content
	// after the start of the call, the dispatch runs the call again (REL-RMV-4, LIF-GC-5).
	if v.seen.known && v.s.removals().Load() != v.seen.epoch {
		ops.Raise(ops.ErrRemoved)
	}
	st := v.s.st
	before := *st // the lists and the single values. The undo record has the entries of the maps.
	work := tx{view{v.s, st}, &undo{}}
	done := false
	defer func() {
		if !done { // fn did not return: give back the state of before the update
			work.undo.run()
			*st = before
		}
	}()
	fn(work)
	v.live()
	if st.advance {
		st.advance = false
		v.s.removals().Add(1)
	}
	done = true // the commit
}

// undo has one function for each change of a map entry, in the order of the changes.
type undo struct{ steps []func() }

// run restores each changed entry, the last change first.
func (u *undo) run() {
	for i := len(u.steps) - 1; i >= 0; i-- {
		u.steps[i]()
	}
}

// keep records the entry of a key before a change.
func keep[K comparable, V any](u *undo, m map[K]V, key K) {
	old, had := m[key]
	u.steps = append(u.steps, func() {
		if had {
			m[key] = old
		} else {
			delete(m, key)
		}
	})
}

// change sets one entry of a map of the state. An update changes a map only with change and remove.
func change[K comparable, V any](u *undo, m map[K]V, key K, value V) {
	keep(u, m, key)
	m[key] = value
}

// remove deletes one entry of a map of the state.
func remove[K comparable, V any](u *undo, m map[K]V, key K) {
	if _, had := m[key]; had {
		keep(u, m, key)
		delete(m, key)
	}
}

func copyMap[K comparable, V any](m map[K]V) map[K]V {
	out := make(map[K]V, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	return out
}

// tx is one update. It changes the state in place, under the write lock of the store. It shares each inner
// map, each list and each byte sequence with the readers of before, so it makes a new one before a change.
// The sets of `sources` are the exception. A set can have an entry for each snapshot of the store, and no
// reader keeps one after it gives back the lock. Thus an update changes a set in place, with an undo step.
type tx struct {
	view
	undo *undo
}

func (t tx) LockCollections([]string) {} // an update has the write lock of the store

// LockRemoval has no effect: an update has the write lock of the store (ops.RemovalGate).
func (t tx) LockRemoval() {}

// AdvanceEpoch increments the removal epoch when the update commits (ops.RemovalGate).
func (t tx) AdvanceEpoch() { t.st.advance = true }

func (t tx) LockDigests([]string) {}

func (t tx) PutObject(o ops.Object) {
	if _, _, ok := t.Object(o.Ref); ok {
		return // the store has the descriptor, or its device store has it (IDN-CAN-3, BUN-IMP-8)
	}
	// A removal keeps the `refs` of an object, so a second write of a removed descriptor finds them (REL-RMV-11).
	change(t.undo, t.st.objects, o.Ref, object{o.Kind, append([]byte(nil), o.Text...), o.Collection})
	change(t.undo, t.st.targets, o.Ref, append([]string(nil), o.Targets...))
	sort.Strings(t.st.targets[o.Ref])
	for _, target := range o.Targets {
		if t.st.sources[target] == nil {
			change(t.undo, t.st.sources, target, map[string]struct{}{})
		}
		change(t.undo, t.st.sources[target], o.Ref, struct{}{})
	}
	switch o.Kind {
	case "snapshot":
		change(t.undo, t.st.snapshots, o.Collection, t.st.snapshots[o.Collection]+1)
	case "layer":
		change(t.undo, t.st.layers, o.Collection, t.st.layers[o.Collection]+1)
	}
}

func (t tx) PutBlob(digest string, data []byte) {
	if _, ok := t.Blob(digest); !ok {
		change(t.undo, t.st.blobs, digest, append([]byte(nil), data...))
	}
}

func (t tx) ClearDeferred(digest string) { remove(t.undo, t.st.deferred, digest) }

func (t tx) PutDeferred(digest, ref string) {
	set := copyMap(t.st.deferred[digest])
	set[ref] = struct{}{}
	change(t.undo, t.st.deferred, digest, set)
}

func (t tx) DeclareGate(collection string) { change(t.undo, t.st.gates, collection, struct{}{}) }

func (t tx) DeclareSection(collection, section string) {
	change(t.undo, t.st.sections, collection, section)
}

func (t tx) PutCandidate(c ops.Candidate) {
	if _, ok := t.st.candidates[c.ID]; !ok {
		change(t.undo, t.st.candidates, c.ID, c)
	}
}

// PutConditionalCandidate adds a candidate with a condition (ops.ConditionsTx).
func (t tx) PutConditionalCandidate(c ops.ConditionalCandidate) {
	if _, ok := t.st.conditional[c.ID]; !ok {
		c.ExpectedHeads = append([]ops.ExpectedHead(nil), c.ExpectedHeads...)
		change(t.undo, t.st.conditional, c.ID, c)
	}
}

// DeleteConditionalCandidates removes candidates with a condition (ops.ConditionsTx).
func (t tx) DeleteConditionalCandidates(ids []string) {
	for _, id := range ids {
		remove(t.undo, t.st.conditional, id)
	}
}

// DeclareRequiredHeads adds required names of a target collection (ops.ConditionsTx).
func (t tx) DeclareRequiredHeads(collection string, names []string) {
	set := copyMap(t.st.required[collection])
	for _, name := range names {
		set[name] = struct{}{}
	}
	change(t.undo, t.st.required, collection, set)
}

func (t tx) Publish(p ops.Publication) {
	if _, conditional := t.st.conditional[p.Candidate]; !conditional && len(t.st.required[p.Collection]) > 0 {
		ops.ConditionRequired()
	}
	change(t.undo, t.st.heads, p.Collection, p.Head)
	change(t.undo, t.st.published, p.Candidate, struct{}{})
	t.st.log = append(t.st.log, p)
}

// PutContext adds a read context with the closure of its roots as its content, without the removed objects
// (CTX-OPN-2, REL-RMV-8).
func (t tx) PutContext(id string, record ops.ContextRecord) {
	members := ops.ClosureIn(t, record.Roots)
	for _, r := range t.st.gone {
		if _, ok := t.st.objects[r.Ref]; !ok {
			delete(members, r.Ref)
		}
	}
	change(t.undo, t.st.contexts, id, record)
	change(t.undo, t.st.members, id, members)
}

func (t tx) DeleteContexts(ids []string) {
	for _, id := range ids {
		remove(t.undo, t.st.contexts, id)
		remove(t.undo, t.st.members, id)
	}
}

// DeleteObjects removes the descriptors. The entries of `targets` and `sources` stay (REL-RMV-8).
func (t tx) DeleteObjects(refs []string) {
	for _, ref := range refs {
		o, ok := t.st.objects[ref]
		if !ok {
			continue
		}
		switch o.kind {
		case "snapshot":
			change(t.undo, t.st.snapshots, o.collection, t.st.snapshots[o.collection]-1)
		case "layer":
			change(t.undo, t.st.layers, o.collection, t.st.layers[o.collection]-1)
		}
		remove(t.undo, t.st.objects, ref)
	}
}

func (t tx) DeleteEdges(sources []string) {
	for _, ref := range sources {
		for _, target := range t.st.targets[ref] {
			remove(t.undo, t.st.sources[target], ref)
			if len(t.st.sources[target]) == 0 {
				remove(t.undo, t.st.sources, target)
			}
		}
		remove(t.undo, t.st.targets, ref)
	}
}

func (t tx) DeleteDeferred(refs []string) {
	for digest, waiting := range t.st.deferred {
		var set map[string]struct{}
		for _, ref := range refs {
			if _, ok := waiting[ref]; ok {
				if set == nil {
					set = copyMap(waiting)
				}
				delete(set, ref)
			}
		}
		switch {
		case set == nil:
		case len(set) == 0:
			remove(t.undo, t.st.deferred, digest)
		default:
			change(t.undo, t.st.deferred, digest, set)
		}
	}
}

// DeleteBlobs removes the bytes, the tokens and the table of each digest.
func (t tx) DeleteBlobs(digests []string) {
	for _, digest := range digests {
		remove(t.undo, t.st.blobs, digest)
		remove(t.undo, t.st.tokens, digest)
		remove(t.undo, t.st.words, digest)
		remove(t.undo, t.st.tables, digest)
	}
}

func (t tx) DeleteCandidates(ids []string) {
	for _, id := range ids {
		remove(t.undo, t.st.candidates, id)
	}
}

func (t tx) PutRemoval(r ops.RemovalRecord) { t.st.gone = append(t.st.gone, r) }

// activeSet is the record of the active set (BUN-SET-1). A record does not change after an update makes it.
type activeSet struct {
	id    string
	roots []string
}

// PutActiveSet makes the set ID and the roots the active set (ops.ActiveSetWriter).
func (t tx) PutActiveSet(id string, roots []string) {
	t.st.active = &activeSet{id: id, roots: append([]string(nil), roots...)}
}

// ActiveSet returns the set ID and the roots of the active set (ops.ActiveSetReader).
func (v view) ActiveSet() (string, []string, bool) {
	if v.st.active == nil {
		return "", nil, false
	}
	return v.st.active.id, append([]string(nil), v.st.active.roots...), true
}

// PutTrust sets one part of the trust state (ops.TrustUpdate). Only a device store gets this call (SGN-PRF-4).
func (t tx) PutTrust(part, value string) { change(t.undo, t.st.trust, part, value) }

// requirement is one entry of the requirement record: the roots and the required roots of a statement, each
// one time in ascending order (SGN-SET-5). The record has the pair of each root with each required root.
type requirement struct{ roots, required []string }

// PutRequired adds the roots and the required roots to the entry of a statement digest (ops.RequirementWriter,
// SGN-SET-5). The lists of the entry are new lists, so the state of before the update does not change.
func (t tx) PutRequired(statement string, roots, required []string) {
	e := t.st.requires[statement]
	change(t.undo, t.st.requires, statement, requirement{union(e.roots, roots), union(e.required, required)})
}

// DeleteRequired removes each root of the list from each entry, then each entry with no root
// (ops.RequirementWriter, SGN-SET-2, SGN-SET-5).
func (t tx) DeleteRequired(roots []string) {
	removed := make(map[string]bool, len(roots))
	for _, r := range roots {
		removed[r] = true
	}
	for statement, e := range t.st.requires {
		kept := slices.DeleteFunc(slices.Clone(e.roots), func(r string) bool { return removed[r] })
		switch {
		case len(kept) == 0:
			remove(t.undo, t.st.requires, statement)
		case len(kept) < len(e.roots):
			change(t.undo, t.st.requires, statement, requirement{kept, e.required})
		}
	}
}

// Required returns the required roots of the pairs of a root, in ascending order (ops.Requirements).
func (v view) Required(root string) []string {
	var out []string
	for _, e := range v.st.requires {
		if _, has := slices.BinarySearch(e.roots, root); has {
			out = union(out, e.required)
		}
	}
	return out
}

// PutImport adds the record of one import (ops.ImportLog).
func (t tx) PutImport(roots []string) {
	t.st.imports = append(t.st.imports, append([]string(nil), roots...))
}

// Output returns a reader of the local output store (ops.OutputView). The update has the write lock of the
// device store, and each read and each update of the local output store takes the read lock of the device
// store first. Thus the local output store does not change until the update ends.
func (t tx) Output() (ops.Reader, bool) {
	if t.s.output == nil {
		return nil, false
	}
	return view{t.s.output, t.s.output.st}, true
}

// tokenValue returns the number of a token of package text: the letter `t` and 16 hexadecimal digits.
func tokenValue(token string) uint64 {
	if len(token) != 17 {
		ops.Raise(fmt.Errorf("the token %q does not have 17 characters", token))
	}
	value, err := strconv.ParseUint(token[1:], 16, 64)
	if err != nil {
		ops.Raise(err)
	}
	return value
}

// PutTextTokens records the different tokens of a digest (ops.TextIndex).
func (t tx) PutTextTokens(digest string, tokens []string) {
	if t.TextIndexed(digest) {
		return
	}
	change(t.undo, t.st.tokens, digest, tokenSet(tokens))
}

// PutWordTokens records the different tokens of a digest under `aavanam/text/v2` (ops.WordIndex).
func (t tx) PutWordTokens(digest string, tokens []string, same bool) {
	if _, ok := t.wordsOf(digest); ok {
		return
	}
	var set *[]uint64
	if !same {
		values := tokenSet(tokens)
		set = &values
	}
	change(t.undo, t.st.words, digest, set)
}

// tokenSet returns the different values of the tokens, in ascending order.
func tokenSet(tokens []string) []uint64 {
	set := make([]uint64, 0, len(tokens))
	for _, token := range tokens {
		set = append(set, tokenValue(token))
	}
	slices.Sort(set)
	return slices.Clip(slices.Compact(set))
}

// PutTable records the columns and the rows of a table (ops.RowCache).
func (t tx) PutTable(digest string, columns []string, rows [][]byte) {
	if _, _, ok := t.TableHead(digest); ok {
		return
	}
	entry := &table{columns: append([]string(nil), columns...), rows: make([][]byte, len(rows))}
	for i, row := range rows {
		entry.rows[i] = append([]byte(nil), row...)
	}
	change(t.undo, t.st.tables, digest, entry)
}

func (t tx) PutProducerObject(producer, key string, data []byte) {
	change(t.undo, t.st.producer, producerKey{producer, key}, append([]byte(nil), data...))
}

func (t tx) DeleteProducerObject(producer, key string) {
	remove(t.undo, t.st.producer, producerKey{producer, key})
}

func (t tx) PutProducerRemoval(producer string, r ops.Removal) {
	old := t.st.removals[producer]
	change(t.undo, t.st.removals, producer, append(old[:len(old):len(old)], r))
}

func (t tx) PutProducerEntry(producer, log string, e ops.Entry) {
	k := logKey{producer, log}
	old := t.st.entries[k]
	e.Data = append([]byte(nil), e.Data...)
	change(t.undo, t.st.entries, k, append(old[:len(old):len(old)], e))
}

func (v session) read() (view, func()) {
	if v.s.device != nil {
		v.rlock(v.s.device)
	}
	locked := false
	defer func() {
		if !locked && v.s.device != nil { // the second lock stopped the call
			v.s.device.mu.RUnlock()
		}
	}()
	v.rlock(v.s)
	locked = true
	return view{v.s, v.s.st}, func() {
		v.s.mu.RUnlock()
		if v.s.device != nil {
			v.s.device.mu.RUnlock()
		}
	}
}

// view reads one state with no lock. The caller has the lock.
type view struct {
	s  *Store
	st *state
}

func (v view) below() (view, bool) {
	if v.s.device == nil {
		return view{}, false
	}
	return view{v.s.device, v.s.device.st}, true
}

func keys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func union(a, b []string) []string {
	set := map[string]struct{}{}
	for _, list := range [][]string{a, b} {
		for _, x := range list {
			set[x] = struct{}{}
		}
	}
	return keys(set)
}

func (v view) Object(ref string) (string, []byte, bool) {
	if o, ok := v.st.objects[ref]; ok {
		return o.kind, o.text, true
	}
	if d, ok := v.below(); ok {
		return d.Object(ref)
	}
	return "", nil, false
}

func (v view) Targets(ref string) []string {
	out := v.st.targets[ref]
	if d, ok := v.below(); ok {
		return union(out, d.Targets(ref))
	}
	return append([]string(nil), out...)
}

func (v view) Sources(ref string) []string {
	out := keys(v.st.sources[ref])
	if d, ok := v.below(); ok {
		return union(out, d.Sources(ref))
	}
	return out
}

func (v view) Blob(digest string) ([]byte, bool) {
	if data, ok := v.st.blobs[digest]; ok {
		return data, true
	}
	if d, ok := v.below(); ok {
		return d.Blob(digest)
	}
	return nil, false
}

func (v view) HasDeferred(ref string) bool {
	for _, refs := range v.st.deferred {
		if _, ok := refs[ref]; ok {
			return true
		}
	}
	d, ok := v.below()
	return ok && d.HasDeferred(ref)
}

func (v view) DeferredRefs(digest string) []string {
	out := keys(v.st.deferred[digest])
	if d, ok := v.below(); ok {
		return union(out, d.DeferredRefs(digest))
	}
	return out
}

func (v view) HasSnapshot(collection string) bool { return v.st.snapshots[collection] > 0 }

func (v view) HasLayer(collection string) bool { return v.st.layers[collection] > 0 }

func (v view) Heads(collections []string) map[string]string {
	out := map[string]string{}
	for _, c := range collections {
		if head, ok := v.st.heads[c]; ok {
			out[c] = head
		}
	}
	return out
}

func (v view) Section(collection string) (string, bool) {
	section, ok := v.st.sections[collection]
	return section, ok
}

func (v view) Gated(collection string) bool {
	_, ok := v.st.gates[collection]
	return ok
}

func (v view) Candidate(id string) (ops.Candidate, bool) {
	c, ok := v.st.candidates[id]
	return c, ok
}

// ConditionalCandidate returns a candidate with a condition (ops.Conditions).
func (v view) ConditionalCandidate(id string) (ops.ConditionalCandidate, bool) {
	c, ok := v.st.conditional[id]
	return c, ok
}

// ConditionalCandidates returns each candidate with a condition (ops.Conditions).
func (v view) ConditionalCandidates() []ops.ConditionalCandidate {
	out := make([]ops.ConditionalCandidate, 0, len(v.st.conditional))
	for _, c := range v.st.conditional {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// RequiredHeads returns the required names of a target collection (ops.Conditions).
func (v view) RequiredHeads(collection string) []string {
	return ops.Sorted(v.st.required[collection])
}

func (v view) Published(candidate string) bool {
	_, ok := v.st.published[candidate]
	return ok
}

func (v view) Publications(collection string) []ops.Publication {
	var out []ops.Publication
	for _, p := range v.st.log {
		if p.Collection == collection {
			out = append(out, p)
		}
	}
	return out
}

func (v view) Context(id string) (ops.ContextRecord, bool) {
	record, ok := v.st.contexts[id]
	return record, ok
}

func (v view) IsMember(context, ref string) bool {
	_, ok := v.st.members[context][ref]
	return ok
}

func (v view) sourcePairs(refs []string, keep func(string) bool) map[string][]string {
	out := map[string][]string{}
	for _, ref := range refs {
		if _, seen := out[ref]; seen {
			continue
		}
		var sources []string
		for source := range v.st.sources[ref] {
			if keep(source) {
				sources = append(sources, source)
			}
		}
		if d, ok := v.below(); ok {
			for source := range d.st.sources[ref] {
				if _, seen := v.st.sources[ref][source]; !seen && keep(source) {
					sources = append(sources, source)
				}
			}
		}
		if len(sources) > 0 {
			slices.Sort(sources)
			out[ref] = sources
		}
	}
	return out
}

func (v view) MemberSources(context string, refs []string) map[string][]string {
	return v.sourcePairs(refs, func(source string) bool { return v.IsMember(context, source) })
}

func (v view) RemovalSources(context string, refs []string) map[string][]string {
	if len(v.st.gone) == 0 || len(refs) == 0 {
		return nil
	}
	removed := make(map[string]bool, len(v.st.gone))
	for _, record := range v.st.gone {
		removed[record.Ref] = true
	}
	var closure map[string]struct{}
	return v.sourcePairs(refs, func(source string) bool {
		if !removed[source] {
			return false
		}
		if closure == nil {
			closure = ops.ClosureIn(v, v.st.contexts[context].Roots)
		}
		_, in := closure[source]
		return in
	})
}

func (v view) Members(context string) []string { return keys(v.st.members[context]) }

func (v view) ContextsWith(ref string) []string {
	var out []string
	for id, members := range v.st.members {
		if _, ok := members[ref]; ok {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func (v view) OpenRoots(now int64) []string {
	set := map[string]struct{}{}
	for _, record := range v.st.contexts {
		if record.Expires == 0 || record.Expires > now {
			for _, root := range record.Roots {
				set[root] = struct{}{}
			}
		}
	}
	return keys(set)
}

func (v view) EndedContexts(now int64) []string {
	var out []string
	for id, record := range v.st.contexts {
		if record.Expires != 0 && record.Expires <= now {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func (v view) Removals() []ops.RemovalRecord { return append([]ops.RemovalRecord(nil), v.st.gone...) }

func (v view) HasRemoval(ref string) bool {
	for _, r := range v.st.gone {
		if r.Ref == ref {
			return true
		}
	}
	return false
}

func (v view) RemovedRefs() []string {
	set := map[string]struct{}{}
	for _, r := range v.st.gone {
		if _, ok := v.st.objects[r.Ref]; !ok {
			set[r.Ref] = struct{}{}
		}
	}
	return keys(set)
}

// RemovedOf and HasRemoved are ops.RemovedReader.
func (v view) RemovedOf(refs []string) map[string]bool {
	asked := make(map[string]struct{}, len(refs))
	for _, ref := range refs {
		asked[ref] = struct{}{}
	}
	out := map[string]bool{}
	for _, r := range v.st.gone {
		if _, ok := asked[r.Ref]; ok {
			if _, has := v.st.objects[r.Ref]; !has {
				out[r.Ref] = true
			}
		}
	}
	return out
}

func (v view) HasRemoved() bool {
	for _, r := range v.st.gone {
		if _, ok := v.st.objects[r.Ref]; !ok {
			return true
		}
	}
	return false
}

// OwnObjects gives the objects of this store only, not those of its device store.
func (v view) OwnObjects() []ops.Listed {
	out := make([]ops.Listed, 0, len(v.st.objects))
	for ref, o := range v.st.objects {
		out = append(out, ops.Listed{Ref: ref, Kind: o.kind})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ref < out[j].Ref })
	return out
}

func (v view) OwnBlobs() []string {
	out := make([]string, 0, len(v.st.blobs))
	for digest := range v.st.blobs {
		out = append(out, digest)
	}
	sort.Strings(out)
	return out
}

func (v view) Naming(digest string) []string {
	var out []string
	for ref, o := range v.st.objects {
		if bytes.Contains(o.text, []byte(digest)) {
			out = append(out, ref)
		}
	}
	sort.Strings(out)
	return out
}

func (v view) AllHeads() map[string]string { return copyMap(v.st.heads) }

func (v view) Candidates() []ops.Candidate {
	out := make([]ops.Candidate, 0, len(v.st.candidates))
	for _, c := range v.st.candidates {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Trust returns each part of the trust state, from the one state of the view (ops.TrustState). A local
// output store gives the trust state of its device store (SGN-PRF-4).
func (v view) Trust() map[string]string {
	if device, ok := v.below(); ok {
		return device.Trust()
	}
	return copyMap(v.st.trust)
}

// ImportRoots returns each root of each recorded import (ops.ImportLog).
func (v view) ImportRoots() []string {
	set := map[string]struct{}{}
	for _, roots := range v.st.imports {
		for _, root := range roots {
			set[root] = struct{}{}
		}
	}
	return keys(set)
}

// TextIndexed tells if the store, or its device store, has the tokens of a digest.
func (v view) TextIndexed(digest string) bool {
	if _, ok := v.st.tokens[digest]; ok {
		return true
	}
	d, ok := v.below()
	return ok && d.TextIndexed(digest)
}

func (v view) tokensOf(digest string) ([]uint64, bool) {
	if set, ok := v.st.tokens[digest]; ok {
		return set, true
	}
	if d, ok := v.below(); ok {
		return d.tokensOf(digest)
	}
	return nil, false
}

// TextCandidates gives each indexed digest of the list that has each token (ops.TextIndex). The index
// keeps no word order, so a digest with the words in a different order is a candidate too.
func (v view) TextCandidates(tokens, digests []string) (candidates, unindexed []string) {
	return candidatesIn(v.tokensOf, tokens, digests)
}

// WordIndexed tells if the store, or its device store, has the tokens of a digest under `aavanam/text/v2`.
func (v view) WordIndexed(digest string) bool {
	_, ok := v.wordTokensOf(digest)
	return ok
}

// WordCandidates is TextCandidates for `aavanam/text/v2` (ops.WordIndex).
func (v view) WordCandidates(tokens, digests []string) (candidates, unindexed []string) {
	return candidatesIn(v.wordTokensOf, tokens, digests)
}

// wordsOf returns the entry of a digest in `words`.
func (v view) wordsOf(digest string) (*[]uint64, bool) {
	if set, ok := v.st.words[digest]; ok {
		return set, true
	}
	if d, ok := v.below(); ok {
		return d.wordsOf(digest)
	}
	return nil, false
}

func (v view) wordTokensOf(digest string) ([]uint64, bool) {
	set, ok := v.wordsOf(digest)
	if ok && set != nil {
		return *set, true
	}
	if !ok {
		return nil, false
	}
	return v.tokensOf(digest)
}

func candidatesIn(tokensOf func(string) ([]uint64, bool), tokens, digests []string) (candidates, unindexed []string) {
	want := make([]uint64, len(tokens))
	for i, token := range tokens {
		want[i] = tokenValue(token)
	}
	for _, digest := range digests {
		set, ok := tokensOf(digest)
		if !ok {
			unindexed = append(unindexed, digest)
			continue
		}
		all := true
		for _, token := range want {
			if _, found := slices.BinarySearch(set, token); !found {
				all = false
				break
			}
		}
		if all {
			candidates = append(candidates, digest)
		}
	}
	return candidates, unindexed
}

func (v view) tableOf(digest string) (*table, bool) {
	if entry, ok := v.st.tables[digest]; ok {
		return entry, true
	}
	if d, ok := v.below(); ok {
		return d.tableOf(digest)
	}
	return nil, false
}

func (v view) TableHead(digest string) ([]string, int, bool) {
	entry, ok := v.tableOf(digest)
	if !ok {
		return nil, 0, false
	}
	return append([]string(nil), entry.columns...), len(entry.rows), true
}

func (v view) TableRow(digest string, index int) ([]byte, bool) {
	entry, ok := v.tableOf(digest)
	if !ok || index < 0 || index >= len(entry.rows) {
		return nil, false
	}
	return entry.rows[index], true
}

func (v view) TableRows(digest string) [][]byte {
	entry, _ := v.tableOf(digest)
	if entry == nil {
		return nil
	}
	return entry.rows[:len(entry.rows):len(entry.rows)]
}

func (v view) ProducerObject(producer, key string) ([]byte, bool) {
	data, ok := v.st.producer[producerKey{producer, key}]
	return data, ok
}

func (v view) ProducerRemoved(producer, key string) bool {
	for _, r := range v.st.removals[producer] {
		if r.Key == key {
			return true
		}
	}
	return false
}

func (v view) ProducerRemovals(producer string) []ops.Removal {
	return append([]ops.Removal(nil), v.st.removals[producer]...)
}

func (v view) ProducerEntries(producer, log string) []ops.Entry {
	return append([]ops.Entry(nil), v.st.entries[logKey{producer, log}]...)
}

// The session of a call has the lists of a producer (PRD-LST-1, PRD-LST-2).
var _ ops.ProducerListing = session{}
var _ ops.ContextSourceReader = session{}

func (v view) ProducerKeys(producer string) []ops.ProducerObject {
	var out []ops.ProducerObject
	for k, data := range v.st.producer {
		if k.producer == producer {
			out = append(out, ops.ProducerObject{Key: k.key, Size: int64(len(data))})
		}
	}
	return out
}

func (v view) ProducerLogs(producer string) []ops.ProducerLog {
	var out []ops.ProducerLog
	for k, entries := range v.st.entries {
		if k.producer == producer && len(entries) > 0 {
			out = append(out, ops.ProducerLog{Name: k.log, Entries: int64(len(entries))})
		}
	}
	return out
}

// The reads of a session take the lock for one read.

func (v session) Object(ref string) (string, []byte, bool) {
	r, done := v.read()
	defer done()
	return r.Object(ref)
}

func (v session) Targets(ref string) []string {
	r, done := v.read()
	defer done()
	return r.Targets(ref)
}

func (v session) Sources(ref string) []string {
	r, done := v.read()
	defer done()
	return r.Sources(ref)
}

func (v session) Blob(digest string) ([]byte, bool) {
	r, done := v.read()
	defer done()
	return r.Blob(digest)
}

func (v session) HasDeferred(ref string) bool {
	r, done := v.read()
	defer done()
	return r.HasDeferred(ref)
}

func (v session) DeferredRefs(digest string) []string {
	r, done := v.read()
	defer done()
	return r.DeferredRefs(digest)
}

func (v session) HasSnapshot(collection string) bool {
	r, done := v.read()
	defer done()
	return r.HasSnapshot(collection)
}

func (v session) HasLayer(collection string) bool {
	r, done := v.read()
	defer done()
	return r.HasLayer(collection)
}

func (v session) Heads(collections []string) map[string]string {
	r, done := v.read()
	defer done()
	return r.Heads(collections)
}

func (v session) Section(collection string) (string, bool) {
	r, done := v.read()
	defer done()
	return r.Section(collection)
}

func (v session) Gated(collection string) bool {
	r, done := v.read()
	defer done()
	return r.Gated(collection)
}

func (v session) ConditionalCandidate(id string) (ops.ConditionalCandidate, bool) {
	r, done := v.read()
	defer done()
	return r.ConditionalCandidate(id)
}

func (v session) ConditionalCandidates() []ops.ConditionalCandidate {
	r, done := v.read()
	defer done()
	return r.ConditionalCandidates()
}

func (v session) RequiredHeads(collection string) []string {
	r, done := v.read()
	defer done()
	return r.RequiredHeads(collection)
}

func (v session) Candidate(id string) (ops.Candidate, bool) {
	r, done := v.read()
	defer done()
	return r.Candidate(id)
}

func (v session) Published(candidate string) bool {
	r, done := v.read()
	defer done()
	return r.Published(candidate)
}

func (v session) Publications(collection string) []ops.Publication {
	r, done := v.read()
	defer done()
	return r.Publications(collection)
}

func (v session) Context(id string) (ops.ContextRecord, bool) {
	r, done := v.read()
	defer done()
	return r.Context(id)
}

func (v session) IsMember(context, ref string) bool {
	r, done := v.read()
	defer done()
	return r.IsMember(context, ref)
}

func (v session) MemberSources(context string, refs []string) map[string][]string {
	r, done := v.read()
	defer done()
	return r.MemberSources(context, refs)
}

func (v session) RemovalSources(context string, refs []string) map[string][]string {
	r, done := v.read()
	defer done()
	return r.RemovalSources(context, refs)
}

func (v session) Members(context string) []string {
	r, done := v.read()
	defer done()
	return r.Members(context)
}

func (v session) ContextsWith(ref string) []string {
	r, done := v.read()
	defer done()
	return r.ContextsWith(ref)
}

func (v session) OpenRoots(now int64) []string {
	r, done := v.read()
	defer done()
	return r.OpenRoots(now)
}

func (v session) EndedContexts(now int64) []string {
	r, done := v.read()
	defer done()
	return r.EndedContexts(now)
}

func (v session) Removals() []ops.RemovalRecord {
	r, done := v.read()
	defer done()
	return r.Removals()
}

func (v session) HasRemoval(ref string) bool {
	r, done := v.read()
	defer done()
	return r.HasRemoval(ref)
}

func (v session) RemovedOf(refs []string) map[string]bool {
	r, done := v.read()
	defer done()
	return r.RemovedOf(refs)
}

func (v session) HasRemoved() bool {
	r, done := v.read()
	defer done()
	return r.HasRemoved()
}

func (v session) RemovedRefs() []string {
	r, done := v.read()
	defer done()
	return r.RemovedRefs()
}

func (v session) OwnObjects() []ops.Listed {
	r, done := v.read()
	defer done()
	return r.OwnObjects()
}

func (v session) OwnBlobs() []string {
	r, done := v.read()
	defer done()
	return r.OwnBlobs()
}

func (v session) Naming(digest string) []string {
	r, done := v.read()
	defer done()
	return r.Naming(digest)
}

func (v session) Required(root string) []string {
	r, done := v.read()
	defer done()
	return r.Required(root)
}

func (v session) ActiveSet() (string, []string, bool) {
	r, done := v.read()
	defer done()
	return r.ActiveSet()
}

// Trust returns each part of the trust state from one state of the store (ops.TrustState). The import checks
// read it through the session with one call (SGN-IMP-1).
func (v session) Trust() map[string]string {
	r, done := v.read()
	defer done()
	return r.Trust()
}

func (v session) AllHeads() map[string]string {
	r, done := v.read()
	defer done()
	return r.AllHeads()
}

func (v session) Candidates() []ops.Candidate {
	r, done := v.read()
	defer done()
	return r.Candidates()
}

func (v session) TextIndexed(digest string) bool {
	r, done := v.read()
	defer done()
	return r.TextIndexed(digest)
}

func (v session) TextCandidates(tokens, digests []string) (candidates, unindexed []string) {
	r, done := v.read()
	defer done()
	return r.TextCandidates(tokens, digests)
}

// PutTextTokens has an effect only in an update.
func (v session) PutTextTokens(string, []string) {}

func (v session) WordIndexed(digest string) bool {
	r, done := v.read()
	defer done()
	return r.WordIndexed(digest)
}

func (v session) WordCandidates(tokens, digests []string) (candidates, unindexed []string) {
	r, done := v.read()
	defer done()
	return r.WordCandidates(tokens, digests)
}

// PutWordTokens has an effect only in an update.
func (v session) PutWordTokens(string, []string, bool) {}

func (v session) TableHead(digest string) ([]string, int, bool) {
	r, done := v.read()
	defer done()
	return r.TableHead(digest)
}

func (v session) TableRow(digest string, index int) ([]byte, bool) {
	r, done := v.read()
	defer done()
	return r.TableRow(digest, index)
}

func (v session) TableRows(digest string) [][]byte {
	r, done := v.read()
	defer done()
	return r.TableRows(digest)
}

// PutTable has an effect only in an update.
func (v session) PutTable(string, []string, [][]byte) {}

func (v session) ProducerObject(producer, key string) ([]byte, bool) {
	r, done := v.read()
	defer done()
	return r.ProducerObject(producer, key)
}

func (v session) ProducerRemoved(producer, key string) bool {
	r, done := v.read()
	defer done()
	return r.ProducerRemoved(producer, key)
}

func (v session) ProducerRemovals(producer string) []ops.Removal {
	r, done := v.read()
	defer done()
	return r.ProducerRemovals(producer)
}

func (v session) ProducerEntries(producer, log string) []ops.Entry {
	r, done := v.read()
	defer done()
	return r.ProducerEntries(producer, log)
}

func (v session) ProducerKeys(producer string) []ops.ProducerObject {
	r, done := v.read()
	defer done()
	return r.ProducerKeys(producer)
}

func (v session) ProducerLogs(producer string) []ops.ProducerLog {
	r, done := v.read()
	defer done()
	return r.ProducerLogs(producer)
}

// Fingerprint returns a digest of the content, the catalog, the producer records, the removal records and
// the active set of the store, and of its trust state (SGN-KEY-1) and its requirement record (SGN-SET-5). It does not include the read contexts, the
// gates, the sections or the import records. Two equal stores have equal fingerprints.
func (s *Store) Fingerprint() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.st
	var lines []string
	add := func(table string, parts ...any) { lines = append(lines, fmt.Sprintf("%s:%q", table, parts)) }
	for ref, o := range st.objects {
		add("objects", ref, o.kind, o.text)
	}
	for digest, data := range st.blobs {
		add("blobs", digest, sha256.Sum256(data), len(data))
	}
	for digest, refs := range st.deferred {
		for ref := range refs {
			add("deferred", digest, ref)
		}
	}
	for _, c := range st.candidates {
		add("candidates", c)
	}
	for _, c := range st.conditional {
		add("conditional_candidates", c)
	}
	for collection, head := range st.heads {
		add("heads", collection, head)
	}
	if st.active != nil {
		add("active_set", st.active.id, st.active.roots)
	}
	for n, p := range st.log {
		add("publications", n, p)
	}
	for k, data := range st.producer {
		add("producer_objects", k.producer, k.key, data)
	}
	for k, entries := range st.entries {
		for _, e := range entries {
			add("producer_entries", k.producer, k.log, e.Sequence, e.Data)
		}
	}
	for producer, removals := range st.removals {
		for _, r := range removals {
			add("producer_removals", producer, r)
		}
	}
	for _, r := range st.gone {
		add("removals", r)
	}
	for part, value := range st.trust {
		add("trust", part, value)
	}
	for statement, e := range st.requires {
		for _, root := range e.roots {
			add("requirement_roots", statement, root)
		}
		for _, required := range e.required {
			add("required_roots", statement, required)
		}
	}
	sort.Strings(lines)
	h := sha256.New()
	for _, line := range lines {
		h.Write([]byte(line))
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
}
