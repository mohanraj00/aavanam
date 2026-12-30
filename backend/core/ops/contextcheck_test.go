package ops_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// The store does not keep the outcomes of the checks of ended contexts without a limit (CTX-CHK-5). A different
// open of the storage ends each context here, so the store gets no message.
func TestOutcomesOfEndedContexts(t *testing.T) {
	registry := ops.NewRegistry()
	registry.Handle("list_items", func(c *ops.Call) envelope.Envelope { c.Context(); return c.Result(nil) })
	mem := memstore.New()
	s := ops.New(ops.Writer, mem, registry)
	text := []byte(`{"kind":"source"}`)
	ref := jsontext.Digest(text)
	update := func(fn func(tx ops.Tx)) { mem.Session(context.Background()).Update(fn) }
	update(func(tx ops.Tx) { tx.PutObject(ops.Object{Ref: ref, Kind: "source", Text: text}) })
	for n := range 10000 {
		id := fmt.Sprintf("ctx-%d", n)
		update(func(tx ops.Tx) { tx.PutContext(id, ops.ContextRecord{Roots: []string{ref}}) })
		if e := s.Call(context.Background(), jsontext.S("list_items"), []byte(`{"context":"`+id+`"}`)); e.Status != "ok" {
			t.Fatalf("context %d: %s %v", n, e.Status, e.Reasons)
		}
		if n%100 != 0 { // 100 contexts stay open
			update(func(tx ops.Tx) { tx.DeleteContexts([]string{id}) })
		}
	}
	if got := s.Checks(); got > 1100 {
		t.Errorf("the store keeps %d outcomes for 100 open contexts", got)
	}
}
