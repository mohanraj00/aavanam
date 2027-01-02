// Package ops has the dispatch of the operation table (document 03), the storage interface, and the
// helpers that the operations share. The packages read, text, transfer and write add the operations to a
// Registry. Package ops has no operation of its own.
//
// An operation ends in one of two ways. It returns its envelope, or it stops with a panic that only the
// dispatch recovers: Fail for an outcome of the operation as a whole (STS-ENV-3 rule 1), and Raise for a
// storage fault. No panic and no storage message crosses Store.Call (STS-MAL-1).
package ops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/diagnostics"
)

// Role is the role of a store (BUN-IMP-5).
type Role string

// The roles of a store.
const (
	Writer Role = "writer"
	Device Role = "device"
	Output Role = "output"
)

// Sections has the names of the storage sections of a collection (PUB-SEC-1).
var Sections = []string{"serving", "evidence"}

// writes has the operations that a device store refuses (BUN-IMP-6).
var writes = map[string]bool{"put": true, "create_snapshot": true, "create_candidate": true, "publish": true}

// modeWrites has the additional operations that can write to the device or output file (BUN-RO-3).
var modeWrites = map[string]bool{"import": true, "open_context": true, "close_context": true,
	"execution_inputs": true, "build_inputs": true, "activate_set": true, "gc_collect": true,
	"declare_statement_root": true, "rotate_statement_keys": true}

// storeReads has the operations that read the store and its catalog, not a read context (LIF-ITM-4).
var storeReads = map[string]bool{"snapshot_changes": true, "item_history": true}

// needs has the capability that an operation needs (CTX-PRJ-1, IDX-PRF-4). An operation of a profile is
// available only in a store that declares the profile. For `search_text`, it has the capability of the default
// word rule (CRD-TXT-10), and Call.need gives the capability of a request.
var needs = func() map[string]string {
	out := map[string]string{}
	tables := []map[string][]string{Capabilities}
	for _, table := range ProfileCapabilities {
		tables = append(tables, table)
	}
	for _, table := range tables {
		for capability, operations := range table {
			if capability == TextV2 {
				continue
			}
			for _, operation := range operations {
				out[operation] = capability
			}
		}
	}
	return out
}()

// Known tells if the operation table has the operation as an operation of the base profile.
func Known(operation string) bool {
	_, ok := table[operation]
	return ok
}

// InReadBinding tells if the operation is an operation of the network read binding (NET-SCP-1).
func InReadBinding(operation string) bool { return readBinding[operation] }

// Permits tells if the row of the operation has the status `partial` (STS-ENV-3). The row can be a row of
// a profile (IDX-PRF-4).
func Permits(operation string) bool {
	if r, ok := profileTable[operation]; ok {
		return r.partial
	}
	return table[operation].partial
}

// Writes tells if a device store refuses the operation with `read_only_store` (BUN-IMP-6).
func Writes(operation string) bool { return writes[operation] }

// Operations returns the operations of the base profile in ascending order.
func Operations() []string {
	out := make([]string, 0, len(table))
	for operation := range table {
		out = append(out, operation)
	}
	sort.Strings(out)
	return out
}

// Handler is one operation. The request of the call is a JSON object.
type Handler func(c *Call) envelope.Envelope

// Indexer gets each descriptor and payload whose bytes are in the store after an update, in the update.
// It writes derived data, for example the tokens of a text payload (CRD-TXT-2).
type Indexer func(tx Tx, desc jsontext.Value, digest string, data []byte)

// Registry has the operations of a store.
type Registry struct {
	handlers map[string]Handler
	indexers []Indexer
}

// NewRegistry returns a registry with no operation.
func NewRegistry() *Registry { return &Registry{handlers: map[string]Handler{}} }

// Handle adds an operation. The operation has a row in the operation table or in the operation table of a
// profile, and only one handler. A store runs an operation of a profile only if it declares the profile.
func (r *Registry) Handle(operation string, h Handler) {
	_, base := table[operation]
	if _, profile := profileTable[operation]; !base && !profile {
		panic("ops: the operation table has no operation " + operation)
	}
	if _, ok := r.handlers[operation]; ok {
		panic("ops: the operation " + operation + " has two handlers")
	}
	r.handlers[operation] = h
}

// OnBytes adds an indexer.
func (r *Registry) OnBytes(f Indexer) { r.indexers = append(r.indexers, f) }

// Indexers returns the indexers in the order of their registration.
func (r *Registry) Indexers() []Indexer { return r.indexers }

// Decision is the answer of a validator.
type Decision int

// The answers of a validator. NoAnswer is a validator that did not answer before its deadline (PUB-RCP-4).
const (
	Rejected Decision = iota
	Accepted
	NoAnswer
)

// Validator is the validator of an acceptance policy of the application (PUB-RCP-1). The activation is
// empty if the request has none (PUB-RCP-2). The store never runs a stored artifact: a validator is code
// of the host application.
type Validator func(ctx context.Context, candidate, receipt, activation string) Decision

// cacheLimit is the number of parsed descriptors that a store keeps.
const cacheLimit = 1 << 16

// DefaultDescriptorCacheBytes is the limit of the sum of canonical descriptor
// byte lengths kept in the parsed descriptor cache. It does not count the
// parsed representation, the storage driver's buffers or the work of a call.
const DefaultDescriptorCacheBytes = 64 << 20

// MemoLimit is the maximum total cost of the values in ReadContext.Memo across all contexts.
// Each value that the store keeps has a cost of at least 1.
const MemoLimit = 1 << 19

// memoKey names one value of ReadContext.Memo.
type memoKey struct{ context, name string }

type memoValue struct {
	value any
	cost  int
}

// Store is one store with one role and its operations.
type Store struct {
	Role    Role
	Storage Storage
	// Output is the local output store of a device store. An operation on the device store writes a lock
	// there (BUN-IMP-7). It is nil for each other role.
	Output *Store
	// Debug lets a panic that is not a failure or a storage fault continue, for tests.
	Debug bool
	// Clock is the store clock, for the time of a removal record (PRD-RMV-1, REL-RMV-5) and for the life of
	// a read context (CTX-LIF-2). Nil is the system clock.
	Clock func() time.Time
	// Profiles has the profiles that the store declares separately from the base profile (LYR-PRF-1,
	// IDX-PRF-1). The application sets it before the first call, and it does not change after that. A nil
	// set is a store of the base profile only.
	Profiles kinds.Profiles
	// VectorsCacheBytes is the limit of the bytes of `vectors` payloads that the store loads, uses and keeps in
	// memory for `semantic_search` (IDX-DEF-5). Zero is DefaultVectorsCacheBytes. A value less than
	// MinVectorsCacheBytes is MinVectorsCacheBytes. The application sets it before the first call. The limit
	// does not count the buffers of a storage driver during a read.
	VectorsCacheBytes int64
	// DescriptorCacheBytes limits the canonical descriptor bytes kept in the
	// parsed descriptor cache. Zero selects DefaultDescriptorCacheBytes. A
	// negative value disables the cache. Set it before the first call.
	DescriptorCacheBytes int64
	// Observer gets a diagnostic event for each call. Nil is no diagnostics. Set it before the first call. The
	// local output store of a device store has its own field. The observer does not change a result.
	Observer *diagnostics.Observer

	registry *Registry
	called   atomic.Bool // a gate or a section is declared before the first call (PUB-GAT-1, PUB-SEC-1)
	mu       sync.RWMutex
	policies map[string]HeadsValidator
	cache    map[string]*cachedDescriptor // descriptors do not change (IDN-CAN-1)
	memo     map[memoKey]memoValue        // the content of a context does not change (CTX-OPN-2)
	memoCost int
	epoch    int64 // the removal epoch of the storage at the last call, if the storage has one
	vectors  *vectorsCache

	cacheBytes int64        // the sum of the sizes in cache
	calls      atomic.Int64 // the number of the last call, for the use of a descriptor in cache

	checksMu sync.Mutex
	checks   map[string]*contextCheck // the check of each read context (CTX-CHK-5)
}

// New returns a store. The registry does not change after this call.
func New(role Role, storage Storage, registry *Registry) *Store {
	return &Store{Role: role, Storage: storage, registry: registry, policies: map[string]HeadsValidator{},
		cache: map[string]*cachedDescriptor{}, memo: map[memoKey]memoValue{}, vectors: newVectorsCache(),
		checks: map[string]*contextCheck{}}
}

// ReadOnly reports whether the backing store opened in read-only mode (BUN-RO-1).
func (s *Store) ReadOnly() bool {
	mode, ok := s.Storage.(interface{ ReadOnly() bool })
	return ok && mode.ReadOnly()
}

// Accept registers the validator of an acceptance policy (PUB-RCP-1).
func (s *Store) Accept(policy string, validate Validator) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.policies[policy] = func(ctx context.Context, candidate, receipt, activation string, _ map[string]string) (Decision, map[string]string) {
		return validate(ctx, candidate, receipt, activation), nil
	}
}

// Policy returns the validator of a policy. The result has no condition, so it does not accept with the heads
// of a condition. `publish` uses HeadsPolicy.
func (s *Store) Policy(policy string) (Validator, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.policies[policy]
	if !ok {
		return nil, false
	}
	return func(ctx context.Context, candidate, receipt, activation string) Decision {
		decision, heads := v(ctx, candidate, receipt, activation, nil)
		if decision == Accepted && len(heads) > 0 {
			return Rejected
		}
		return decision
	}, true
}

// Time returns the time of the store clock.
func (s *Store) Time() time.Time {
	if s.Clock != nil {
		return s.Clock()
	}
	return time.Now()
}

// Now returns the UTC time of the store clock in the form `YYYY-MM-DDTHH:MM:SSZ` (PRD-RMV-1, REL-RMV-5).
func (s *Store) Now() string { return s.Time().UTC().Format("2006-01-02T15:04:05Z") }

// Millis returns the time of the store clock in milliseconds from 1970-01-01T00:00:00Z (CTX-LIF-2).
func (s *Store) Millis() int64 { return s.Time().UnixMilli() }

// Forget drops the parsed descriptor of each reference of the list, and the vectors cache. `remove` and
// `gc_collect` call it for each object that they remove, so no later call reads a removed descriptor
// (REL-RMV-7) or removed bytes (REL-RMV-4).
func (s *Store) Forget(refs []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ref := range refs {
		if entry, ok := s.cache[ref]; ok {
			s.cacheBytes -= entry.size
			delete(s.cache, ref)
		}
	}
	s.vectors.drop(s.epoch)
}

// flush drops each parsed descriptor and each value of ReadContext.Memo.
func (s *Store) flush() {
	s.cache, s.memo, s.memoCost = map[string]*cachedDescriptor{}, map[memoKey]memoValue{}, 0
	s.cacheBytes = 0
}

// sync reads the removal epoch of a storage that has one (RemovalEpoch), and returns it. If the epoch
// changed after the last call, an update removed content, so the store drops what it kept in memory.
func (s *Store) sync(session Session) (epoch int64, has bool) {
	source, ok := session.(RemovalEpoch)
	if !ok {
		return 0, false
	}
	epoch = source.RemovalEpoch()
	s.mu.Lock()
	defer s.mu.Unlock()
	if epoch != s.epoch {
		s.flush()
		s.epoch = epoch
		s.vectors.drop(epoch)
	}
	return epoch, true
}

// Supports tells if the operation has a row with more than `unsupported` for this store: a row of the
// operation table of document 03, or a row of a profile that the store declares (IDX-PRF-4, RSV-LST-4).
func (s *Store) Supports(operation string) bool {
	if r, ok := profileTable[operation]; ok && s.Profiles[r.profile] {
		return true
	}
	return Known(operation)
}

// Capabilities returns the capability table of the store: the table of CTX-PRJ-1 and the rows of each
// profile that the store declares (IDX-PRF-4). The caller does not change the result.
func (s *Store) Capabilities() map[string][]string {
	if len(s.Profiles) == 0 {
		return Capabilities
	}
	out := make(map[string][]string, len(Capabilities)+1)
	for capability, operations := range Capabilities {
		out[capability] = operations
	}
	for profile := range s.Profiles {
		for capability, operations := range ProfileCapabilities[profile] {
			out[capability] = operations
		}
	}
	return out
}

// Handles tells if the store has the operation.
func (s *Store) Handles(operation string) bool {
	_, ok := s.registry.handlers[operation]
	return ok
}

// Stopped returns the envelope of a call that did not complete, with one reason: the status of the code, no
// items, and the context of the request if the request names one (STS-ENV-3 rule 1). A binding uses it for
// a call that its deadline or result limit stopped (NET-LIM-2, NET-LIM-3).
func (s *Store) Stopped(operation string, request []byte, code string) envelope.Envelope {
	failure := envelope.Fail(code)
	return envelope.Envelope{Status: failure.Status, Reasons: failure.Reasons, Operation: jsontext.S(operation),
		Context: echoOf(operation, request), HasItems: true, Fields: empty(operation)}
}

// echoOf returns the context of a request, if the request names one, for the envelope of a failure
// (LIF-ITM-4). A store read has no read context.
func echoOf(operation string, request []byte) jsontext.Value {
	id, has, formError := jsontext.ParseMember(request, jsontext.Lenient, "context")
	if formError != nil || !has {
		return jsontext.Value{}
	}
	return echo(operation, jsontext.O(jsontext.M("context", id)))
}

func echo(operation string, request jsontext.Value) jsontext.Value {
	if id, ok := request.Get("context"); ok && id.Kind == jsontext.String && !storeReads[operation] {
		return id
	}
	return jsontext.Value{}
}

// Indexers returns the indexers of the registry of the store.
func (s *Store) Indexers() []Indexer { return s.registry.indexers }

// refused is the panic of a declaration that the store does not accept.
type refused struct{ err error }

// configure runs one declaration as one update. A refused declaration or a storage fault gives an error,
// and the update does not commit.
func (s *Store) configure(ctx context.Context, fn func(tx Tx) error) (err error) {
	defer func() {
		switch p := recover().(type) {
		case nil:
		case refused:
			err = p.err
		case *Fault:
			err = p
		default:
			panic(p)
		}
	}()
	s.Storage.Session(ctx).Update(func(tx Tx) {
		if e := fn(tx); e != nil {
			panic(refused{e})
		}
	})
	return nil
}

// Gate declares a gated collection (PUB-GAT-1). The store keeps the declaration for its life (PUB-GAT-2).
// The declaration is configuration, so it comes before the first call.
func (s *Store) Gate(ctx context.Context, collection string) error {
	if s.called.Load() {
		return errors.New("declare a gated collection before the first call (PUB-GAT-1)")
	}
	return s.configure(ctx, func(tx Tx) error {
		// The atomic step of a `publish` has this lock when it applies the gate check (PUB-GAT-3). Thus a
		// declaration ends before that step starts or after it ends, never between its check and its commit.
		tx.LockCollections([]string{collection})
		tx.DeclareGate(collection)
		return nil
	})
}

// Section declares the storage section of a collection (PUB-SEC-1). The store keeps it for its life. The
// declaration fails, and the store does not change, if the collection has a different section or a
// snapshot (PUB-SEC-2), or if it is the base collection of a layer (LYR-DEF-5).
func (s *Store) Section(ctx context.Context, collection, section string) error {
	switch {
	case section != Sections[0] && section != Sections[1]:
		return fmt.Errorf("%q is not a section name (PUB-SEC-1)", section)
	case s.Role != Writer:
		return errors.New("only a writer store has sections (PUB-SEC-1)")
	case s.called.Load():
		return errors.New("declare a section before the first call (PUB-SEC-1)")
	}
	return s.configure(ctx, func(tx Tx) error {
		tx.LockCollections([]string{collection}) // atomic with a snapshot write of a different open (PUB-SEC-2)
		declared, has := tx.Section(collection)
		switch {
		case has && declared != section:
			return fmt.Errorf("the collection already has the section %s (PUB-SEC-2)", declared)
		case has:
			return nil
		case tx.HasSnapshot(collection):
			return errors.New("the collection already has a snapshot (PUB-SEC-2)")
		case tx.HasLayer(collection):
			return errors.New("the collection is already the base of a layer (LYR-DEF-5)")
		}
		tx.DeclareSection(collection, section)
		return nil
	})
}

// empty returns the added fields of a result that did not complete (STS-ENV-3 rule 1, RND-DOC-3).
func empty(operation string) []jsontext.Member {
	if operation != "render" {
		return nil
	}
	return []jsontext.Member{jsontext.M("document", jsontext.Value{}), jsontext.M("document_id", jsontext.Value{})}
}

// attempts is the number of times that the dispatch runs one call that a removal of a different call
// stopped (ErrRemoved).
const attempts = 4

// Call returns the envelope of one call. The operation is the JSON value that names it. The request is
// JSON text that no decoder changed (NET-TRN-2). The order of the checks is the order of STS-MAL-5.
func (s *Store) Call(ctx context.Context, operation jsontext.Value, request []byte) envelope.Envelope {
	return s.run(ctx, operation, request, nil)
}

// ImportRaw is the operation `import` with a raw bundle in place of its request (BUN-RAW-4). The store
// reads the manifest line, then one payload at a time.
func (s *Store) ImportRaw(ctx context.Context, raw io.Reader) envelope.Envelope {
	return s.run(ctx, jsontext.S("import"), nil, raw)
}

// run is the dispatch of one call, with the diagnostic event of the call.
func (s *Store) run(ctx context.Context, operation jsontext.Value, request []byte, raw io.Reader) envelope.Envelope {
	if s.Observer == nil {
		return s.dispatch(ctx, operation, request, raw)
	}
	name, _ := operation.Text()
	attempt := s.Observer.Start(diagnostics.OperationLayer, name)
	outcome := diagnostics.NewOutcome(diagnostics.Failed, "storage_error") // a panic of Debug
	defer func() { attempt.End(outcome) }()
	work := &diagnostics.Work{}
	out := s.dispatch(diagnostics.WithWork(ctx, work), operation, request, raw)
	outcome = diagnostics.OutcomeOf(ctx, out)
	if raw == nil {
		outcome.RequestBytes = int64(len(request))
	}
	work.Measure(&outcome)
	return out
}

func (s *Store) dispatch(ctx context.Context, operation jsontext.Value, request []byte, raw io.Reader) (out envelope.Envelope) {
	name, isName := operation.Text()
	if !isName {
		return envelope.New(jsontext.Value{}, "unsupported", envelope.R("unsupported_operation"))
	}
	if profile, reserved := Reserved[name]; reserved && !s.Supports(name) { // RSV-RSP-1, RSV-LST-4
		return envelope.New(operation, "unsupported", envelope.Reason{Code: "reserved_profile", Capabilities: []string{profile}})
	}
	if !s.Supports(name) {
		return envelope.New(operation, "unsupported", envelope.R("unsupported_operation"))
	}
	s.called.Store(true)
	for attempt := 1; ; attempt++ {
		// A removal that committed after the start of the call stops the update of the call (ErrRemoved).
		// The update did not write, so the dispatch runs the call again on the content that the store has now.
		// The store reads a raw bundle only one time, so a call with a raw bundle does not run again.
		if out, again := s.once(ctx, name, operation, request, raw, raw == nil && attempt < attempts); !again {
			return out
		}
	}
}

// once runs one call one time. `again` tells that a removal stopped the call and that the caller can run
// it again. `retry` permits that outcome.
func (s *Store) once(ctx context.Context, name string, operation jsontext.Value, request []byte, raw io.Reader, retry bool) (out envelope.Envelope, again bool) {
	handler := s.registry.handlers[name]
	// The envelope of a failure has the context of the request, if the request names one (LIF-ITM-4).
	value, formError := jsontext.O(), (*jsontext.FormError)(nil)
	if raw == nil {
		var err error
		if value, formError, err = jsontext.ParseUntil(request, jsontext.Lenient, ctx.Err); err != nil { // NET-LIM-2
			failure := FaultFailure(&Fault{Err: err})
			return envelope.Envelope{Status: failure.Status, Reasons: failure.Reasons, Operation: operation,
				Context: echoOf(name, request), HasItems: true, Fields: empty(name)}, false
		}
	}
	context := jsontext.Value{}
	if formError == nil {
		context = echo(name, value)
	}
	var call *Call
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		var failure *envelope.Failure
		switch v := p.(type) {
		case *envelope.Failure:
			failure = v
		case *Fault:
			if retry && errors.Is(v.Err, ErrRemoved) {
				again = true
				return
			}
			failure = FaultFailure(v)
		default:
			if s.Debug {
				panic(p)
			}
			failure = envelope.Fail("storage_error") // STS-MAL-1: no raw failure crosses the API
		}
		out = envelope.Envelope{Status: failure.Status, Reasons: failure.Reasons, Operation: operation, Context: context,
			HasItems: true, Fields: empty(name)}
		if call != nil {
			out = s.marked(call, out)
		}
	}()
	switch {
	case s.Role == Device && writes[name]:
		Fail("read_only_store") // BUN-IMP-6: after STS-MAL-5, before the request
	case strings.HasPrefix(name, "producer_") && s.Role != Writer:
		Fail("producer_section_absent") // PRD-SEC-1: after STS-MAL-5, before the request
	case (name == "remove" || name == "removals") && s.Role != Writer, name == "gc_collect" && s.Role == Output,
		(name == "activate_set" || name == "active_set") && s.Role != Device:
		Fail("unsupported_role") // REL-RMV-1, LIF-GC-1, BUN-SET-1: after STS-MAL-5, before the request
	case trustOperations[name] && s.Role != Device:
		Fail("unsupported_role") // SGN-PRF-4: after STS-MAL-5, before the request
	case handler == nil:
		Fail("unsupported_operation") // a store that does not have each operation of the base profile
	case (writes[name] || modeWrites[name]) && s.ReadOnly():
		Fail("read_only_mode") // BUN-RO-3: after the role checks, before request validation
	}
	if formError != nil {
		Fail(formError.Codes...) // NET-TRN-2
	}
	if value.Kind != jsontext.Object {
		Fail("field_type")
	}
	session := s.Storage.Session(ctx)
	epoch, synced := s.sync(session)
	call = &Call{Ctx: ctx, Store: s, S: session, Operation: name, Request: value, Raw: raw, epoch: epoch, synced: synced, number: s.calls.Add(1)}
	return s.marked(call, handler(call)), false
}

// marked gives the reason `removed` in place of `unknown_ref` and `not_in_context` for a reference that
// names a removed object (REL-RMV-7). Only a writer store has removal records (REL-RMV-1). In a layered
// context, the reason stays `unknown_ref` (LYR-ISO-2). A failure of the read of the removal records is a
// storage fault of the call.
func (s *Store) marked(c *Call, e envelope.Envelope) (out envelope.Envelope) {
	if s.Role != Writer {
		return e
	}
	candidate := func(r envelope.Reason) bool {
		return (r.Code == "unknown_ref" || r.Code == "not_in_context") && len(r.Refs) > 0
	}
	var refs []string
	for _, r := range e.Reasons {
		if candidate(r) {
			refs = append(refs, r.Refs...)
		}
	}
	for _, i := range e.Items {
		for _, r := range i.Reasons {
			if candidate(r) {
				refs = append(refs, r.Refs...)
			}
		}
	}
	if len(refs) == 0 {
		return e
	}
	defer func() {
		switch p := recover().(type) {
		case nil:
		case *Fault:
			failure := FaultFailure(p)
			out = envelope.Envelope{Status: failure.Status, Reasons: failure.Reasons, Operation: e.Operation, Context: e.Context,
				HasItems: true, Fields: empty(c.Operation)}
		default:
			panic(p)
		}
	}()
	removed := c.RemovedOf(refs)
	if len(removed) == 0 {
		return e
	}
	if id, ok := c.Request.Get("context"); ok && id.Kind == jsontext.String {
		if record, kept := c.S.Context(id.Str); kept && c.layered(record) {
			return e
		}
	}
	change := func(reasons []envelope.Reason) []envelope.Reason {
		var changed []envelope.Reason
		for n, r := range reasons {
			if !candidate(r) {
				continue
			}
			all := true
			for _, ref := range r.Refs {
				if !removed[ref] {
					all = false
					break
				}
			}
			if all {
				if changed == nil { // the reasons of an item can be the reasons of the envelope also
					changed = append([]envelope.Reason(nil), reasons...)
				}
				changed[n].Code = "removed"
			}
		}
		if changed == nil {
			return reasons
		}
		return changed
	}
	e.Reasons = change(e.Reasons)
	if len(e.Items) > 0 {
		items := append([]envelope.Item(nil), e.Items...)
		for n := range items {
			items[n].Reasons = change(items[n].Reasons)
		}
		e.Items = items
	}
	return e
}

// FaultFailure returns the failure of a storage fault: `deadline_exceeded` for a deadline, and
// `storage_error` for each other fault. The message of the storage does not cross the API (STS-MAL-1).
func FaultFailure(f *Fault) *envelope.Failure {
	if errors.Is(f.Err, context.DeadlineExceeded) {
		return envelope.Fail("deadline_exceeded")
	}
	return envelope.Fail("storage_error")
}

// Fail stops the operation with a failure of the operation as a whole: one reason for each code, and the
// status of the first code (STS-ENV-3 rule 1). It does not return.
func Fail(codes ...string) { panic(envelope.Fail(codes...)) }

// FailWith stops the operation with the given status and reasons. It does not return.
func FailWith(status string, reasons ...envelope.Reason) {
	panic(&envelope.Failure{Status: status, Reasons: reasons})
}
