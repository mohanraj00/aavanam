package synth

import (
	"context"
	"errors"
	"testing"

	"github.com/mohanraj00/aavanam/backend/conformance"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// The bench continues after a failed publication, if the store has it or not.
func TestSettlePublication(t *testing.T) {
	ctx := context.Background()
	store := ops.New(ops.Writer, memstore.New(), conformance.Registry())
	s, err := BuildS2(ctx, store, S2Shape{Overlays: 2, BaseUnits: 100, OverlayUnits: 3, BasePublications: 1, Interval: 1}, 1)
	if err != nil {
		t.Fatal(err)
	}
	version := 1
	publish := func() error {
		version++
		_, err := s.PublishNext(ctx, store, version)
		return err
	}
	// The store has no such report, so it refuses the publication.
	report, head := s.report, s.Scopes[0].Head
	s.report = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
	if publish() == nil {
		t.Fatal("a publication with an unknown report gave no error")
	}
	s.report = report
	if stored, err := s.SettlePublication(ctx, store); stored || err != nil || s.Scopes[0].Head != head {
		t.Fatalf("a publication that is not stored: %v %v", stored, err)
	}
	if err := publish(); err != nil {
		t.Fatal("after a publication that is not stored:", err)
	}
	// The answer of this one is lost, and the next one is refused with the old head.
	before := s.before
	s.failed = map[string]S2Scope{s.Scopes[0].Head: s.Scopes[0]}
	want := s.Scopes[0].Head
	s.Scopes[0] = before
	if publish() == nil {
		t.Fatal("a publication with an old head gave no error")
	}
	if stored, err := s.SettlePublication(ctx, store); !stored || err != nil || s.Scopes[0].Head != want {
		t.Fatalf("a stored publication: %v %v", stored, err)
	}
	if err := publish(); err != nil {
		t.Fatal("after a stored publication:", err)
	}
	// The store loses a confirmed publication and has the head of an earlier failed one again.
	s.failed = map[string]S2Scope{s.Scopes[0].Head: s.Scopes[0]}
	lost := s.Scopes[0]
	if err := publish(); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.failed[lost.Head]; ok {
		t.Fatal("a confirmed publication keeps an earlier failed one")
	}
	s.unsettled, s.before = true, S2Scope{}
	if _, err := s.SettlePublication(ctx, store); !errors.Is(err, ErrUnknownHead) {
		t.Fatalf("an unknown head: %v", err)
	}
}
