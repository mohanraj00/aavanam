package budget

import (
	"context"
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
)

func TestItem(t *testing.T) {
	i := envelope.Item{
		Status: "not_found",
		Reasons: []envelope.Reason{
			{Code: "not_in_context", Refs: []string{"one", "two"}, Capabilities: []string{"a", "b"}},
			{Code: "unknown_ref"},
		},
		Fields: []jsontext.Member{
			jsontext.M("text", jsontext.S("a\nb")),
			jsontext.M("values", jsontext.A([]jsontext.Value{
				jsontext.N(1.25), jsontext.B(true), jsontext.B(false), {},
				jsontext.O(jsontext.M("list", jsontext.Strings([]string{"one", "two"}))),
			})),
		},
	}
	// The store can shorten the first reason. Counting the newline as one byte is also safe.
	smaller := i
	smaller.Reasons = append([]envelope.Reason(nil), i.Reasons...)
	smaller.Reasons[0].Code = "removed"
	smaller.Fields = append([]jsontext.Member(nil), i.Fields...)
	smaller.Fields[0].Val = jsontext.S("a b")
	size := int64(len(canon.Canonical(smaller.Value())))
	b := Of(With(context.Background(), size))
	b.Item(i)
	if b.left != 0 {
		t.Fatalf("want to count %d bytes, got %d", size, size-b.left)
	}
	defer func() {
		failure, ok := recover().(*envelope.Failure)
		if !ok || failure.Status != "failed" || len(failure.Reasons) != 1 || failure.Reasons[0].Code != "incomplete_result" {
			t.Fatalf("want a result limit failure, got %v", failure)
		}
	}()
	b.Item(i)
}
