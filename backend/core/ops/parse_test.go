package ops_test

import (
	"context"
	"strings"
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// A deadline that passes before the parse of the request ends gives `deadline_exceeded` with the context of the request,
// and the operation does not start (NET-LIM-2, STS-ENV-1).
func TestDeadlineInTheParse(t *testing.T) {
	registry, ran := ops.NewRegistry(), 0
	registry.Handle("read", func(c *ops.Call) envelope.Envelope {
		ran++
		return c.Envelope("ok", nil, nil)
	})
	store := ops.New(ops.Writer, memstore.New(), registry)
	ctx, cancel := context.WithDeadline(context.Background(), store.Time().Add(-1))
	defer cancel()
	request := `{"ref":[` + strings.Repeat("1,", 20000) + `1],"context":"ctx-1"}`
	got := store.Call(ctx, jsontext.S("read"), []byte(request))
	if got.Status != "failed" || len(got.Reasons) != 1 || got.Reasons[0].Code != "deadline_exceeded" || len(got.Items) != 0 ||
		got.Context.Str != "ctx-1" || ran != 0 {
		t.Errorf("a parse after the deadline: %s, and the operation ran %d times", got.JSON(), ran)
	}
	if got := store.Call(context.Background(), jsontext.S("read"), []byte(request)); got.Status != "ok" || ran != 1 {
		t.Errorf("the same request with no deadline: %s", got.JSON())
	}
}
