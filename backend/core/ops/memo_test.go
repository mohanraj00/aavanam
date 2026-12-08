package ops

import (
	"strconv"
	"testing"
)

type memoEpoch struct {
	Session
	epoch int64
}

func (s memoEpoch) RemovalEpoch() int64 { return s.epoch }

func TestContextMemoLimitAndEpoch(t *testing.T) {
	store := New(Writer, nil, NewRegistry())
	rc := &ReadContext{ID: "sample", call: &Call{Store: store}}
	add := func(name string, cost int) {
		t.Helper()
		if got := rc.Memo(name, func() (any, int) { return name, cost }); got != name {
			t.Errorf("memo %s gave %v", name, got)
		}
		if store.memoCost > memoLimit {
			t.Fatalf("memo cost %d exceeds %d", store.memoCost, memoLimit)
		}
	}
	add("first", memoLimit/2)
	add("second", memoLimit/2)
	add("third", memoLimit/2)
	_, first := store.memo[memoKey{rc.ID, "first"}]
	_, second := store.memo[memoKey{rc.ID, "second"}]
	_, third := store.memo[memoKey{rc.ID, "third"}]
	if first == second || !third || len(store.memo) != 2 || store.memoCost != memoLimit {
		t.Fatalf("one old value and the new value must fit, got %v at cost %d", store.memo, store.memoCost)
	}
	add("too large", memoLimit+1)
	if len(store.memo) != 2 || store.memoCost != memoLimit {
		t.Fatal("a value above the limit changed the memo")
	}
	rc.Memo("stale", func() (any, int) {
		store.sync(memoEpoch{epoch: 1})
		return "stale", 1
	})
	if len(store.memo) != 0 || store.memoCost != 0 || store.epoch != 1 {
		t.Fatalf("the epoch change must clear the memo, got %v at cost %d", store.memo, store.memoCost)
	}
	rc.call.epoch = 1
	add("current", 1)
	if len(store.memo) != 1 || store.memoCost != 1 {
		t.Fatal("the memo did not keep the value for the current epoch")
	}
}

func TestContextMemoZeroCost(t *testing.T) {
	store := New(Writer, nil, NewRegistry())
	const space = 3
	// Set the cost of earlier values without adding them to the map.
	store.memoCost = memoLimit - space
	rc := &ReadContext{call: &Call{Store: store}}
	for n := range 100 {
		rc.ID = strconv.Itoa(n)
		rc.Memo("excluded", func() (any, int) { return map[string]struct{}{}, 0 })
		want := min(n+1, space)
		if len(store.memo) != want || store.memoCost != memoLimit-space+want {
			t.Fatalf("after %d calls, got %d values at cost %d, want %d at cost %d",
				n+1, len(store.memo), store.memoCost, want, memoLimit-space+want)
		}
		if _, ok := store.memo[memoKey{rc.ID, "excluded"}]; !ok {
			t.Fatal("the memo did not keep the new value")
		}
	}
	rc.Memo("members", func() (any, int) { return "members", space })
	if _, ok := store.memo[memoKey{rc.ID, "members"}]; !ok || len(store.memo) != 1 || store.memoCost != memoLimit {
		t.Fatalf("the new value must replace the values with an input cost of zero, got %v at cost %d",
			store.memo, store.memoCost)
	}
}
