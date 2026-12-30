package storagetest

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// conditionalOf makes a candidate with no expected head and with a condition on one collection. An empty
// `head` is no head.
func conditionalOf(t *testing.T, f *fixture, snapshot, collection, head string) string {
	t.Helper()
	value := "null"
	if head != "" {
		value = quote(head)
	}
	e := f.call("create_candidate", `{"snapshot":"`+snapshot+`","policy":"pol","expected_head":null,"expected_heads":{"`+collection+`":`+value+`}}`)
	if e.Status != "ok" {
		t.Fatal(Summary(e))
	}
	return field(e.Items[0], "candidate")
}

func refusal(code string) string { return "incompatible:" + code + " | incompatible:" + code }

// PUB-HED-7, PUB-HED-8: the validator reads the heads of the condition and accepts, and then a different call
// changes one of these heads. The atomic step of `publish` finds the change. The other collection has a head,
// or it gets its first head.
func conditionDuringValidation(t *testing.T, f *fixture) {
	receipt := receiptOf(t, f)
	var during func(candidate string)
	f.store.AcceptHeads("pol", func(_ context.Context, candidate, _, _ string, condition map[string]string) (ops.Decision, map[string]string) {
		during(candidate)
		return ops.Accepted, condition
	})
	for _, first := range []bool{false, true} {
		target, other, expected := "target", "other", ""
		during = func(string) {}
		if first {
			target, other = "target2", "other2"
		} else {
			expected = snapshotOf(t, f, other, "1")
			if got := Summary(publish(f, candidateOf(t, f, expected, ""), receipt)); got != "ok | ok" {
				t.Fatal(got)
			}
		}
		candidate := conditionalOf(t, f, snapshotOf(t, f, target, "2"), other, expected)
		move := candidateOf(t, f, snapshotOf(t, f, other, "3"), expected)
		during = func(k string) {
			if k == candidate {
				if got := Summary(publish(f, move, receipt)); got != "ok | ok" {
					t.Errorf("the publication during the validation: %s", got)
				}
			}
		}
		if got := Summary(publish(f, candidate, receipt)); got != refusal("other_head_moved") {
			t.Errorf("a head of the condition moved in the validation (first head: %v): %s", first, got)
		}
		if head := f.storage.Session(context.Background()).Heads([]string{target})[target]; head != "" {
			t.Errorf("the refused publication changed the head: %s", head)
		}
		if e := f.call("publications", `{"collection":"`+target+`"}`); len(e.Items) != 0 {
			t.Errorf("the refused publication has a record: %s", Summary(e))
		}
	}
}

// PUB-HED-8: two calls publish at the same time, and each condition has the target collection of the other
// call. The two calls end, and one publishes.
func oppositeConditions(t *testing.T, f *fixture) {
	f.store.Accept("pol", func(context.Context, string, string, string) ops.Decision { return ops.Rejected }) // the candidates need a known policy
	receipt := receiptOf(t, f)
	for round := range 8 {
		left, right := "left"+string(rune('a'+round)), "right"+string(rune('a'+round))
		candidates := []string{conditionalOf(t, f, snapshotOf(t, f, left, "1"), right, ""), conditionalOf(t, f, snapshotOf(t, f, right, "1"), left, "")}
		var both sync.WaitGroup
		both.Add(2)
		f.store.AcceptHeads("pol", func(_ context.Context, _, _, _ string, condition map[string]string) (ops.Decision, map[string]string) {
			both.Done()
			both.Wait()
			return ops.Accepted, condition
		})
		done := make(chan map[string]int, 1)
		go func() {
			done <- together(2, func(n int) string { return Summary(publish(f, candidates[n], receipt)) })
		}()
		select {
		case got := <-done:
			if got["ok | ok"] != 1 || got[refusal("other_head_moved")] != 1 {
				t.Errorf("two publications with opposite conditions: %v", got)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("two publications with opposite conditions did not end")
		}
	}
}

// PUB-REQ-1 to PUB-REQ-3: the storage keeps each required name, a later declaration adds names, and a
// declaration during a validation applies in the atomic step.
func requiredHeads(t *testing.T, f *fixture) {
	f.store.Accept("pol", func(context.Context, string, string, string) ops.Decision { return ops.Rejected }) // the candidates need a known policy
	ctx, receipt := context.Background(), receiptOf(t, f)
	candidate := conditionalOf(t, f, snapshotOf(t, f, "c", "1"), "a", "")
	plain := candidateOf(t, f, snapshotOf(t, f, "free", "1"), "")
	calls := 0
	f.store.AcceptHeads("pol", func(_ context.Context, _, _, _ string, condition map[string]string) (ops.Decision, map[string]string) {
		if calls++; calls == 1 {
			for _, names := range [][]string{{"b"}, {"a", "b"}} {
				if err := ops.New(ops.Writer, f.storage, Registry()).RequireHeads(ctx, "c", names); err != nil {
					t.Error(err)
				}
			}
		}
		return ops.Accepted, condition
	})
	if got := Summary(publish(f, candidate, receipt)); got != refusal("condition_required") || calls != 1 {
		t.Errorf("a declaration during the validation: %s, %d validator calls", got, calls)
	}
	if got := Summary(publish(f, candidate, receipt)); got != refusal("condition_required") || calls != 1 {
		t.Errorf("a condition with one absent name: %s, %d validator calls", got, calls)
	}
	if got := f.storage.Session(ctx).(ops.Conditions).RequiredHeads("c"); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("the required names: %q", got)
	}
	if got := Summary(publish(f, plain, receipt)); got != "ok | ok" {
		t.Errorf("a collection with no required names: %s", got)
	}
	if err := f.store.RequireHeads(ctx, "c", []string{"d"}); err == nil {
		t.Error("a declaration after the first call was accepted")
	}
	for _, names := range [][]string{nil, {"c"}} {
		if err := ops.New(ops.Writer, f.storage, Registry()).RequireHeads(ctx, "c", names); err == nil {
			t.Errorf("the declaration %q was accepted", names)
		}
	}
}

// plainStorage is a storage that does not have the optional parts of a Reader and a Tx.
type plainStorage struct{ ops.Storage }

type plainSession struct{ ops.Session }

type plainTx struct{ ops.Tx }

func (s plainStorage) Session(ctx context.Context) ops.Session {
	return plainSession{s.Storage.Session(ctx)}
}

func (s plainSession) Update(fn func(tx ops.Tx)) {
	s.Session.Update(func(tx ops.Tx) { fn(plainTx{tx}) })
}

// MIG-STG-8, PUB-RCP-5: code that does not know a condition cannot publish the candidate.
func conditionNotKnown(t *testing.T, f *fixture) {
	f.store.Accept("pol", func(context.Context, string, string, string) ops.Decision { return ops.Accepted })
	ctx, receipt, snapshot := context.Background(), receiptOf(t, f), snapshotOf(t, f, "c", "1")
	candidate := conditionalOf(t, f, snapshot, "a", "")
	if got := Summary(publish(f, candidate, receipt)); got != refusal("condition_mismatch") {
		t.Errorf("a validator that does not know a condition: %s", got)
	}
	if _, has := f.storage.Session(ctx).Candidate(candidate); has {
		t.Error("Reader.Candidate gives a candidate with a condition")
	}
	other := *f
	other.store = ops.New(ops.Writer, plainStorage{f.storage}, Registry())
	other.store.Accept("pol", func(context.Context, string, string, string) ops.Decision { return ops.Accepted })
	if other.store.RequireHeads(ctx, "c", []string{"a"}) == nil {
		t.Error("a storage without required names accepted the declaration")
	}
	if got := Summary(publish(&other, candidate, receipt)); got != "not_found:unknown_candidate | not_found:unknown_candidate" {
		t.Errorf("a storage without conditions: %s", got)
	}
	e := other.call("create_candidate", `{"snapshot":"`+snapshot+`","policy":"pol","expected_head":null,"expected_heads":{"a":null}}`)
	if got := Summary(e); got != "unsupported:capability_unavailable" {
		t.Errorf("create_candidate with a condition on a storage without conditions: %s", got)
	}
}
