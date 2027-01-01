package storagetest

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/user"
)

// fault runs f and returns the storage fault that it raised.
func fault(f func()) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = p.(*ops.Fault)
		}
	}()
	f()
	return nil
}

func keys(list []user.Revision) []string {
	out := []string{}
	for _, r := range list {
		out = append(out, r.Key)
	}
	return out
}

func same(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: got %+v, want %+v", what, got, want)
	}
}

// UserBacking is a storage of a user store with a digest of its state.
type UserBacking interface {
	user.Storage
	Fingerprint() string
}

// User checks the contract of a storage of a user store (package user). `open` gives a new store.
func User(t *testing.T, open func(t *testing.T) UserBacking) {
	ctx := context.Background()
	generation := user.Generation{Number: 1, ID: "g"}
	sources := []user.Source{{Key: "a\x00b", Revision: 1}, {Request: "r\x00"}}
	revision := func(key string, number int64, value string) user.Revision {
		return user.Revision{Key: key, Number: number, State: user.Live, Type: "sample/text/v1", Value: []byte(value), Sources: sources, Request: "r"}
	}
	request := func(key string, number int64, state string) user.Request {
		return user.Request{Key: key, Number: number, State: state,
			Intent: &user.Intent{Type: "sample/request/v1", Input: []byte("input"), Affects: []string{"a", "é"}, Sources: sources}}
	}

	t.Run("records", func(t *testing.T) {
		s := open(t)
		long := strings.Repeat("long", 5000) // longer than an entry of an index
		s.Update(ctx, func(tx user.Tx) {
			for _, key := range []string{"a\x00b", "a", "b", "é", "a%", "a_c", "\U0001F600", "\uFFFD", long} {
				tx.PutRevision(revision(key, 1, "first"))
			}
			tx.PutRevision(revision("a", 2, ""))
			tx.PutRevision(revision("a", 10, "third"))
		})
		s.View(ctx, func(tx user.Tx) {
			same(t, "current", []int64{tx.Current("a"), tx.Current("b"), tx.Current("absent")}, []int64{10, 1, 0})
			got, has := tx.Revision("a\x00b", 1)
			same(t, "a key with U+0000", got, revision("a\x00b", 1, "first"))
			same(t, "the key is present", has, true)
			empty, _ := tx.Revision("a", 2)
			if empty.Value == nil || len(empty.Value) != 0 {
				t.Errorf("the empty value is %v", empty.Value)
			}
			if _, has := tx.Revision("a", 3); has {
				t.Error("the store gives a revision that it does not have")
			}
			// The order is the order of the UTF-8 bytes, and U+FFFD is before U+1F600 in it.
			same(t, "list", keys(tx.List("", "", -1)), []string{"a", "a\x00b", "a%", "a_c", "b", long, "é", "\uFFFD", "\U0001F600"})
			same(t, "list of a prefix", keys(tx.List("a", "a", -1)), []string{"a\x00b", "a%", "a_c"})
			same(t, "a percent sign in a prefix", keys(tx.List("a%", "", -1)), []string{"a%"})
			same(t, "an underscore in a prefix", keys(tx.List("a_", "", -1)), []string{"a_c"})
			same(t, "list limit", keys(tx.List("", "a", 2)), []string{"a\x00b", "a%"})
			same(t, "list limit zero", keys(tx.List("", "", 0)), []string{})
			same(t, "the current revision of a list", tx.List("a", "", 1)[0].Number, int64(10))
		})
		s.Update(ctx, func(tx user.Tx) { tx.PutRevision(user.Revision{Key: "a", Number: 2, State: user.Erased}) })
		s.View(ctx, func(tx user.Tx) {
			got, _ := tx.Revision("a", 2)
			same(t, "an erased revision", []any{got.State, got.Type, len(got.Value), len(got.Sources), got.Request}, []any{user.Erased, "", 0, 0, ""})
			same(t, "current after an erase", tx.Current("a"), int64(10))
		})
	})

	t.Run("requests", func(t *testing.T) {
		s := open(t)
		decided := request("r2", 2, user.Committed)
		decided.Receipt = &user.Receipt{Type: "sample/decision/v1", Decision: []byte("d"), Sources: sources,
			Writes: []user.Change{{Key: "a", Revision: 3}}, Erases: []user.Change{{Key: "b", Revision: 1}}, Sequence: 7, Generation: generation}
		alone := user.Request{Key: "r\x00", State: user.Committed, Receipt: decided.Receipt}
		s.Update(ctx, func(tx user.Tx) {
			tx.PutRequest(request("r10", 10, user.Open))
			tx.PutRequest(request("r1", 1, user.Open))
			tx.PutRequest(decided)
			tx.PutRequest(alone)
			tx.PutRequest(user.Request{Key: "other", State: user.Erased}) // two requests can have no number
		})
		s.View(ctx, func(tx user.Tx) {
			got, _ := tx.Request("r2")
			same(t, "a request with an intent and a receipt", got, decided)
			got, _ = tx.Request("r\x00")
			same(t, "a request with no intent", got, alone)
			got, has := tx.RequestNumber(10)
			same(t, "a request by its number", []any{got.Key, has}, []any{"r10", true})
			if _, has := tx.RequestNumber(3); has {
				t.Error("the store gives a number that it does not have")
			}
			names := func(list []user.Request) []string {
				out := []string{}
				for _, r := range list {
					out = append(out, r.Key)
				}
				return out
			}
			same(t, "requests", names(tx.Requests(user.States, 0, -1)), []string{"r1", "r2", "r10"})
			same(t, "open requests", names(tx.Requests([]string{user.Open}, 1, -1)), []string{"r10"})
			same(t, "requests limit", names(tx.Requests(user.States, 0, 2)), []string{"r1", "r2"})
		})
	})

	t.Run("links and erases", func(t *testing.T) {
		s := open(t)
		entries := []user.Erase{{Key: "a\x00", Revision: 1, Sequence: 2, Position: 0, Generation: generation},
			{Key: "b", Revision: 2, Sequence: 2, Position: 1, Generation: generation}, {Key: "c", Revision: 1, Sequence: 3, Generation: generation}}
		s.Update(ctx, func(tx user.Tx) {
			tx.PutRevision(revision("live", 1, "secret"))
			tx.PutRevision(user.Revision{Key: "erased", Number: 1, State: user.Erased})
			tx.PutRequest(request("live", 1, user.Open))
			tx.PutRequest(user.Request{Key: "erased", Number: 2, State: user.Erased})
			for _, e := range entries {
				tx.AddErase(e)
			}
		})
		s.View(ctx, func(tx user.Tx) {
			same(t, "erases", tx.Erases(0), entries)
			same(t, "erases after a sequence", tx.Erases(2), entries[2:])
			var found []user.Source
			tx.LiveLinks(func(r user.Revision) {
				same(t, "the links of a revision", []any{r.Sources, r.Request, len(r.Value)}, []any{sources, "r", 0})
				found = append(found, user.Source{Key: r.Key, Revision: r.Number})
			}, func(r user.Request) {
				same(t, "the links of a request", []any{r.Intent.Affects, r.Intent.Sources}, []any{[]string{"a", "é"}, sources})
				found = append(found, user.Source{Request: r.Key})
			})
			same(t, "the live records", found, []user.Source{{Key: "live", Revision: 1}, {Request: "live"}})
		})
	})

	t.Run("each record, in the order of the UTF-8 bytes", func(t *testing.T) { // USR-BAK-2
		s := open(t)
		erased := func(key string, number int64) user.Revision {
			return user.Revision{Key: key, Number: number, State: user.Erased}
		}
		live := user.Revision{Key: "a", Number: 1, State: user.Live, Type: "t", Value: []byte("v"), Sources: []user.Source{{Request: "\U0001f600"}}, Request: "\U0001f600"}
		receipt := user.Receipt{Type: "t", Decision: []byte("d"), Sources: []user.Source{}, Writes: []user.Change{{Key: "a", Revision: 1}}, Erases: []user.Change{},
			Sequence: 1, Generation: generation}
		s.Update(ctx, func(tx user.Tx) {
			for _, r := range []user.Revision{erased("\U0001f600", 1), erased("\uff5e", 1), erased("a", 10), live} {
				tx.PutRevision(r)
			}
			tx.PutRequest(user.Request{Key: "\U0001f600", State: user.Committed, Receipt: &receipt})
			tx.PutRequest(user.Request{Key: "\uff5e", Number: 1, State: user.Erased})
		})
		s.View(ctx, func(tx user.Tx) {
			var revisions []user.Source
			var requests []string
			tx.Each(func(r user.Revision) {
				revisions = append(revisions, user.Source{Key: r.Key, Revision: r.Number})
				if r.State == user.Live {
					same(t, "the live revision", r, live)
				}
			}, func(r user.Request) {
				requests = append(requests, r.Key)
				if r.Receipt != nil {
					same(t, "the receipt", *r.Receipt, receipt)
				}
			})
			same(t, "the revisions", revisions, []user.Source{{Key: "a", Revision: 1}, {Key: "a", Revision: 10}, {Key: "\uff5e", Revision: 1}, {Key: "\U0001f600", Revision: 1}})
			same(t, "the requests", requests, []string{"\uff5e", "\U0001f600"})
			links := 0
			tx.LiveLinks(func(user.Revision) {}, func(r user.Request) {
				links++
				same(t, "the writes of a request", r.Receipt.Writes, receipt.Writes)
			})
			same(t, "the requests with links", links, 1)
		})
	})

	t.Run("a transaction that ends with no commit", func(t *testing.T) { // USR-CMT-8, STS-MAL-2
		s := open(t)
		change := func(tx user.Tx) {
			h := tx.Head()
			h.Sequence, h.Writer, h.Start, h.Life = h.Sequence+1, "w", 1.5, 60
			tx.SetHead(h)
			tx.PutRevision(revision("a", tx.Current("a")+1, "value"))
			tx.PutRevision(user.Revision{Key: "k", Number: 1, State: user.Erased})
			tx.PutRequest(request("r", 1, user.Open))
			tx.AddErase(user.Erase{Key: "k", Revision: 1, Sequence: h.Sequence, Generation: generation})
		}
		s.Update(ctx, func(tx user.Tx) { tx.PutRevision(revision("k", 1, "kept")) })
		before := s.Fingerprint()
		stop := context.Canceled
		if err := fault(func() { s.Update(ctx, func(tx user.Tx) { change(tx); ops.Raise(stop) }) }); err == nil {
			t.Fatal("the storage did not pass the panic on")
		}
		ended, cancel := context.WithCancel(ctx)
		if err := fault(func() { s.Update(ended, func(tx user.Tx) { change(tx); cancel() }) }); err == nil {
			t.Fatal("the storage made a commit after the end of the context")
		}
		if err := fault(func() { s.View(ended, func(tx user.Tx) { tx.Head() }) }); err == nil {
			t.Fatal("the storage read after the end of the context")
		}
		same(t, "the state", s.Fingerprint(), before)
		s.View(ctx, func(tx user.Tx) { same(t, "the writer", tx.Head().Writer, "") })
		s.Update(ctx, change)
		if s.Fingerprint() == before {
			t.Error("the fingerprint does not show a change")
		}
		s.View(ctx, func(tx user.Tx) {
			h := tx.Head()
			same(t, "the grant", []any{h.Writer, h.Start, h.Life}, []any{"w", 1.5, int64(60)})
		})
	})
}
