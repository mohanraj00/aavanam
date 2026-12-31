package synth

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"slices"

	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

const (
	S2Base          = "base"
	S2ArtifactBytes = 256
	S2Group         = "g0"
	s2Schema        = `{"fields":["key","group","value"]}`
)

// S2Shape gives the dimensions of the publication history.
type S2Shape struct {
	Overlays         int `json:"overlays"`
	BaseUnits        int `json:"base_units"`
	OverlayUnits     int `json:"overlay_units"`
	BasePublications int `json:"base_publications"`
	Interval         int `json:"interval"`
}

var S2 = S2Shape{Overlays: 1000, BaseUnits: 100, OverlayUnits: 3, BasePublications: 365, Interval: 10}

func (s S2Shape) Validate() error {
	switch {
	case s.Overlays < 1:
		return fmt.Errorf("S2 needs at least one overlay")
	case s.BaseUnits < 100 || s.BaseUnits%100 != 0:
		return fmt.Errorf("S2 base units must be a positive multiple of 100")
	case s.OverlayUnits < 3:
		return fmt.Errorf("S2 needs at least three units per overlay")
	case s.Interval < 1 || s.BasePublications < s.Interval:
		return fmt.Errorf("S2 needs a positive interval and at least one full interval")
	}
	return nil
}

type S2Summary struct {
	Shape               S2Shape `json:"dimensions"`
	Full                bool    `json:"full_s2"`
	Seed                uint64  `json:"seed"`
	BasePublications    int     `json:"base_publications"`
	OverlayPublications int     `json:"overlay_publications"`
	Descriptors         int     `json:"descriptors"`
	PayloadBytes        int64   `json:"payload_bytes"`
	Digest              string  `json:"request_digest"`
}

// S2Store keeps the current state of the base and each scope.
type S2Store struct {
	Shape                    S2Shape
	BaseHead                 string
	Scopes                   []S2Scope // In the seeded order of the reads.
	base                     []s2Unit
	store                    *Store
	schema, approval, report string
	baseTable                S2Table
	basePublications         int
	overlayPublications      int
	before                   S2Scope            // the first scope before the last PublishNext
	unsettled                bool               // the last PublishNext failed and has no known outcome
	failed                   map[string]S2Scope // each failed publication, by its head
}

type S2Scope struct {
	Name, Head, Layer string
	Table             S2Table
	units             []s2Unit
}

type S2Table struct {
	Ref, FirstValue string
}

type s2Unit struct {
	unit, metadata, artifact, digest string
}

// S2View describes the request and the expected results of one context.
type S2View struct {
	Open                          map[string]any
	Roots, Matches, SelectedUnits []string
	Tables                        []S2Table
	Artifact, ArtifactDigest      string
}

func (s *S2Store) View(scope S2Scope, layered bool) S2View {
	view := S2View{
		Open:          map[string]any{"heads": []string{S2Base}},
		Roots:         []string{s.BaseHead, scope.Layer},
		Matches:       []string{s.base[1].artifact},
		SelectedUnits: []string{s.base[1].unit},
		Tables:        []S2Table{scope.Table},
		Artifact:      scope.units[0].artifact, ArtifactDigest: scope.units[0].digest,
	}
	if layered {
		// LYR-OPN-1: the layer has exactly one base head.
		view.Open["layer"] = map[string]string{"ref": scope.Layer, "scope": scope.Name}
	} else {
		view.Open["heads"] = []string{S2Base, scope.Name}
		view.Roots[1] = scope.Head
		view.Matches = append(view.Matches, s.base[0].artifact)
		view.SelectedUnits = append(view.SelectedUnits, s.base[0].unit)
		view.Tables = append(view.Tables, s.baseTable)
	}
	// Slot 1 is the same unit in the base and the overlay.
	for i, unit := range scope.units {
		if i != 1 {
			view.Matches = append(view.Matches, unit.artifact)
			view.SelectedUnits = append(view.SelectedUnits, unit.unit)
		}
	}
	slices.Sort(view.Matches)
	slices.Sort(view.SelectedUnits)
	return view
}

func S2Filter() map[string]any {
	return map[string]any{"equals": map[string]any{"band": Band}}
}

func (s *S2Store) Summary() S2Summary {
	return S2Summary{
		Shape: s.Shape, Full: s.Shape == S2, Seed: s.store.Seed,
		BasePublications:    s.basePublications,
		OverlayPublications: s.overlayPublications,
		Descriptors:         s.store.Descriptors, PayloadBytes: s.store.PayloadBytes,
		Digest: hex.EncodeToString(s.store.digest.Sum(nil)),
	}
}

// BuildS2 writes the history in publication order. Each interval ends with one publication per scope.
func BuildS2(ctx context.Context, store *ops.Store, shape S2Shape, seed uint64) (*S2Store, error) {
	if err := shape.Validate(); err != nil {
		return nil, err
	}
	if store.Profiles == nil {
		store.Profiles = make(kinds.Profiles)
	}
	store.Profiles[kinds.LayerProfile] = true
	s := &S2Store{Shape: shape, Scopes: make([]S2Scope, shape.Overlays), base: make([]s2Unit, shape.BaseUnits),
		store: &Store{Seed: seed, digest: sha256.New(), vocab: vocabulary()}}
	if err := store.Section(ctx, S2Base, "serving"); err != nil {
		return nil, err
	}
	for i := range s.Scopes {
		name := fmt.Sprintf("o%06d", i)
		s.Scopes[i].Name = name
		if err := store.Section(ctx, name, "serving"); err != nil {
			return nil, err
		}
		if err := store.Gate(ctx, name); err != nil {
			return nil, err
		}
	}
	store.Accept(Policy, func(context.Context, string, string, string) ops.Decision { return ops.Accepted })

	w := &writer{ctx: ctx, store: store, s: s.store}
	s.schema = w.putOne(desc{value: map[string]any{"kind": "schema", "schema_profile": "sample/schema/v1"},
		payload: []byte(s2Schema), media: "application/json"})
	s.approval = w.putOne(s2Receipt("sample-approver", "approved\n"))
	s.report = w.putOne(s2Receipt("sample-runner", "passed\n"))
	s.baseTable = s.writeTable(w, 0)
	for i := range s.base {
		s.base[i] = s.writeUnit(w, S2Base, i, 1, s.baseTable.Ref)
	}
	if w.err != nil {
		return nil, w.err
	}
	// Keep base slot 1 in all snapshots. Select the changed slots from a seeded order.
	rng := rand.New(rand.NewPCG(seed, 0))
	changes := rng.Perm(shape.BaseUnits - 1)
	changedPerPublication := shape.BaseUnits / 100
	for version := 1; version <= shape.BasePublications; version++ {
		if version > 1 {
			start := (version - 2) * changedPerPublication
			for j := range changedPerPublication {
				i := changes[(start+j)%len(changes)]
				if i >= 1 {
					i++
				}
				s.base[i] = s.writeUnit(w, S2Base, i, version, s.baseTable.Ref)
			}
		}
		s.BaseHead, _ = s.publish(w, S2Base, s.BaseHead, version, s.base)
		if w.err != nil {
			return nil, fmt.Errorf("base publication %d: %w", version, w.err)
		}
		s.basePublications++
		if version%shape.Interval == 0 {
			for i := range s.Scopes {
				if err := s.publishOverlay(w, i, version/shape.Interval); err != nil {
					return nil, fmt.Errorf("overlay %s at base publication %d: %w", s.Scopes[i].Name, version, err)
				}
			}
		}
	}
	shuffle := rand.New(rand.NewPCG(seed, 1))
	shuffle.Shuffle(len(s.Scopes), func(i, j int) { s.Scopes[i], s.Scopes[j] = s.Scopes[j], s.Scopes[i] })
	return s, nil
}

// PublishOverlay writes the extra publication for the first scope in the seeded order.
func (s *S2Store) PublishOverlay(ctx context.Context, store *ops.Store) error {
	version := s.Shape.BasePublications/s.Shape.Interval + 1
	return s.publishOverlay(&writer{ctx: ctx, store: store, s: s.store}, 0, version)
}

func (s *S2Store) publishOverlay(w *writer, i, version int) error {
	scope := &s.Scopes[i]
	if version == 1 {
		scope.Table = s.writeTable(w, uint64(i)+1)
		scope.units = make([]s2Unit, s.Shape.OverlayUnits)
	}
	for j := range scope.units {
		if j == 1 {
			scope.units[j] = s.base[1]
		} else {
			scope.units[j] = s.writeUnit(w, scope.Name, j, version, scope.Table.Ref)
		}
	}
	scope.Head, scope.Layer = s.publish(w, scope.Name, scope.Head, version, scope.units)
	if w.err == nil {
		s.overlayPublications++
	}
	return w.err
}

func (s *S2Store) writeTable(w *writer, index uint64) S2Table {
	rng := rand.New(rand.NewPCG(s.store.Seed, index))
	first := fmt.Sprintf("%016x%016x", index, rng.Uint64())
	payload := fmt.Appendf(nil, `{"columns":["key","group","value"],"key":["key"],"rows":[["k0","g0","%s"],["k1","g1","%016x"],["k2","g0","%016x"]]}`,
		first, rng.Uint64(), rng.Uint64())
	ref := w.putOne(desc{value: map[string]any{"kind": "data-resource", "data_profile": "aavanam/table/v1",
		"schema": s.schema}, payload: payload, media: "application/json"})
	return S2Table{Ref: ref, FirstValue: first}
}

func (s *S2Store) writeUnit(w *writer, collection string, slot, version int, table string) s2Unit {
	// CTX-SKW-1: the bound artifacts and tables have no logical ID.
	// LYR-PRE-1: the unit at slot 0 of each overlay uses the base unit's logical ID.
	id := fmt.Sprintf("%s-u%06d", collection, slot)
	if slot == 0 {
		id = S2Base + "-u000000"
	}
	band := "b1"
	if collection != S2Base || slot < 2 {
		band = Band
	}
	header := fmt.Sprintf("item %s %d %d\n", collection, slot, version)
	if band == Band || slot == 2 {
		header = Query + " " + header
	}
	// The header identifies the payload. The seed supplies the words that fill it.
	key := sha256.Sum256([]byte(header))
	rng := rand.New(rand.NewPCG(s.store.Seed, binary.LittleEndian.Uint64(key[:])))
	payload := s.store.text(rng, header, S2ArtifactBytes, false)
	artifact := w.putOne(desc{value: map[string]any{"kind": "artifact", "artifact_type": "sample/document/v1"},
		payload: payload, media: "text/plain"})
	bindings := map[string]string{"text": artifact}
	if slot == 0 {
		bindings["table"] = table
	}
	binding := w.putOne(desc{value: map[string]any{"kind": "binding-set", "bindings": bindings}})
	unit := w.putOne(desc{value: map[string]any{"kind": "knowledge-unit", "logical_id": id, "binding_set": binding}})
	metadata := w.putOne(desc{value: map[string]any{"kind": "overlay", "subject": unit, "origin": "sample-producer",
		"values": map[string]string{"band": band}}})
	return s2Unit{unit: unit, metadata: metadata, artifact: artifact, digest: digestOf(payload)}
}

func s2Receipt(producer, text string) desc {
	return desc{value: map[string]any{"kind": "receipt", "producer": producer}, payload: []byte(text), media: "text/plain"}
}

func (s *S2Store) publish(w *writer, collection, previous string, version int, units []s2Unit) (head, layer string) {
	roots, metadata := make([]string, len(units)), make([]string, len(units))
	for i, unit := range units {
		roots[i], metadata[i] = unit.unit, unit.metadata
	}
	set := w.putOne(desc{value: map[string]any{"kind": "overlay-set", "logical_id": collection + "-metadata", "members": metadata}})
	receipt := w.putOne(s2Receipt("sample-producer", receiptText(collection, version)))
	snapshot := map[string]any{"collection": collection, "units": roots, "overlay_sets": []string{set}}
	head = w.ref("create_snapshot", "ref", snapshot)
	if w.err == nil {
		snapshot["kind"] = "snapshot"
		w.err = checkS2Revision(head, desc{value: snapshot})
	}
	var expected any
	if previous != "" {
		expected = previous
	}
	candidate := w.ref("create_candidate", "candidate", map[string]any{
		"snapshot": head, "checks": []string{}, "policy": Policy, "expected_head": expected,
	})
	request := map[string]any{"candidate": candidate, "receipt": receipt}
	if collection != S2Base {
		// PUB-ACT-3: the lock covers the snapshot members, and no snapshot.
		lock := w.putOne(desc{value: map[string]any{"kind": "build-lock", "inputs": append(slices.Clone(roots), set),
			"consumer": "sample-consumer", "completeness": "sample/declared/v1"}})
		activation := map[string]any{"kind": "activation", "candidate": candidate, "partition": collection,
			"lock": lock, "approval": s.approval, "report": s.report, "effective_from": "2000-01-01",
			"request_key": receiptText(collection, version), "producer": "sample-producer", "runner": "sample-runner",
			"approver": "sample-approver"}
		if previous != "" {
			activation["base"] = previous
		}
		request["activation"] = w.putOne(desc{value: activation})
		// LYR-DEF-3: publish the snapshot and keep a layer with the same members.
		layer = w.putOne(desc{value: map[string]any{"kind": "layer", "base": S2Base, "scope": collection,
			"units": roots, "overlay_sets": []string{set}}})
	}
	items := w.call("publish", request)
	if w.err == nil && (len(items) != 1 || items[0]["head"] != head || items[0]["disposition"] != "published") {
		w.err = fmt.Errorf("publish did not set a new head %s", head)
	}
	s.store.Descriptors++ // The snapshot.
	return head, layer
}

func (w *writer) putOne(d desc) string {
	refs := w.put([]desc{d})
	if w.err != nil {
		return ""
	}
	if len(refs) != 1 || refs[0] == "" {
		w.err = fmt.Errorf("put did not give one reference")
		return ""
	}
	if w.err = checkS2Revision(refs[0], d); w.err != nil {
		return ""
	}
	return refs[0]
}

func (w *writer) ref(operation, field string, request any) string {
	items := w.call(operation, request)
	if w.err != nil {
		return ""
	}
	if len(items) == 1 {
		if ref, ok := items[0][field].(string); ok && ref != "" {
			return ref
		}
	}
	w.err = fmt.Errorf("%s did not give one %s", operation, field)
	return ""
}
