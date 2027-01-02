package memstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/user"
)

// User is the storage of one user store in memory (document 28). It is separate from each Store of this package
// (USR-ISO-3). Its content ends with the process.
type User struct {
	mu        sync.RWMutex
	head      user.Head
	revisions map[string][]user.Revision // in the order of the numbers
	requests  map[string]user.Request
	erases    []user.Erase
	undo      []func() // the changes of the transaction, for a transaction that does not commit
}

var _ user.Storage = (*User)(nil)

// NewUser returns a new user store.
func NewUser() *User {
	return &User{head: user.NewHead(), revisions: map[string][]user.Revision{}, requests: map[string]user.Request{}}
}

// View runs f on one state of the store.
func (s *User) View(ctx context.Context, f func(user.Tx)) {
	check(ctx)
	s.mu.RLock()
	defer s.mu.RUnlock()
	check(ctx) // the deadline can come in the wait for the lock
	f(userTx{s})
}

// Update runs f as one transaction. If f panics, nothing changes.
func (s *User) Update(ctx context.Context, f func(user.Tx)) {
	check(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	check(ctx)
	s.undo = nil
	done := false
	defer func() {
		if !done {
			for _, step := range slices.Backward(s.undo) {
				step()
			}
		}
		s.undo = nil
	}()
	f(userTx{s})
	check(ctx)
	done = true
}

// Fingerprint returns a digest of the full logical state. The writer role is not a part of it (USR-ID-3).
func (s *User) Fingerprint() string {
	digest := sha256.New()
	s.View(context.Background(), func(tx user.Tx) {
		h := tx.Head()
		fmt.Fprintf(digest, "%q %v %d %d %v\n", h.StoreID, h.Generation, h.Sequence, h.LastNumber, h.Superseded)
		for _, key := range slices.Sorted(maps.Keys(s.revisions)) {
			fmt.Fprintf(digest, "%q\n", fmt.Sprintf("%#v", s.revisions[key]))
		}
		for _, key := range slices.Sorted(maps.Keys(s.requests)) {
			r := s.requests[key]
			fmt.Fprintf(digest, "%q %d %s\n", r.Key, r.Number, r.State)
			if r.Intent != nil {
				fmt.Fprintf(digest, "%#v\n", *r.Intent)
			}
			if r.Receipt != nil {
				fmt.Fprintf(digest, "%#v\n", *r.Receipt)
			}
		}
		fmt.Fprintf(digest, "%#v\n", tx.Erases(0))
	})
	return hex.EncodeToString(digest.Sum(nil))
}

// userTx is one transaction. The caller has the lock of the store.
type userTx struct{ s *User }

// Cleanup is `complete`, because this storage has no file (USR-SEA-7).
func (t userTx) Cleanup() string { return user.Complete }

func (t userTx) Head() user.Head { return t.s.head }

func (t userTx) SetHead(h user.Head) {
	old := t.s.head
	t.s.undo = append(t.s.undo, func() { t.s.head = old })
	t.s.head = h
}

func (t userTx) Current(key string) int64 {
	if list := t.s.revisions[key]; len(list) > 0 {
		return list[len(list)-1].Number
	}
	return 0
}

// at returns the place of a revision in the list of its key, and if the list has it.
func at(list []user.Revision, number int64) (int, bool) {
	return slices.BinarySearchFunc(list, number, func(r user.Revision, n int64) int { return int(r.Number - n) })
}

func (t userTx) Revision(key string, number int64) (user.Revision, bool) {
	list := t.s.revisions[key]
	if i, has := at(list, number); has {
		return list[i], true
	}
	return user.Revision{}, false
}

func (t userTx) List(prefix, after string, most int64) []user.Revision {
	var out []user.Revision
	for _, key := range slices.Sorted(maps.Keys(t.s.revisions)) { // Go compares the bytes of the keys
		if most >= 0 && int64(len(out)) == most {
			break
		}
		if list := t.s.revisions[key]; key > after && strings.HasPrefix(key, prefix) {
			out = append(out, list[len(list)-1])
		}
	}
	return out
}

func (t userTx) PutRevision(r user.Revision) {
	old := t.s.revisions[r.Key]
	t.s.undo = append(t.s.undo, func() {
		if old == nil {
			delete(t.s.revisions, r.Key)
		} else {
			t.s.revisions[r.Key] = old
		}
	})
	list := slices.Clone(old)
	if i, has := at(list, r.Number); has {
		list[i] = r
	} else {
		list = slices.Insert(list, i, r)
	}
	t.s.revisions[r.Key] = list
}

func (t userTx) Request(key string) (user.Request, bool) {
	r, has := t.s.requests[key]
	return r, has
}

func (t userTx) RequestNumber(number int64) (user.Request, bool) {
	for _, r := range t.s.requests {
		if r.Number == number && number != 0 {
			return r, true
		}
	}
	return user.Request{}, false
}

func (t userTx) Requests(states []string, after, most int64) []user.Request {
	var out []user.Request
	for _, r := range t.s.requests {
		if r.Number > after && slices.Contains(states, r.State) {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b user.Request) int { return int(a.Number - b.Number) })
	if most >= 0 && int64(len(out)) > most {
		out = out[:most]
	}
	return out
}

func (t userTx) PutRequest(r user.Request) {
	old, has := t.s.requests[r.Key]
	t.s.undo = append(t.s.undo, func() {
		if has {
			t.s.requests[r.Key] = old
		} else {
			delete(t.s.requests, r.Key)
		}
	})
	t.s.requests[r.Key] = r
}

func (t userTx) Erases(after int64) []user.Erase {
	var out []user.Erase
	for _, e := range t.s.erases { // a commit adds its entries in the order of the sequence and the position
		if e.Sequence > after {
			out = append(out, e)
		}
	}
	return out
}

func (t userTx) AddErase(e user.Erase) {
	old := t.s.erases
	t.s.undo = append(t.s.undo, func() { t.s.erases = old })
	t.s.erases = append(old, e)
}

func (t userTx) Each(revision func(user.Revision), request func(user.Request)) {
	for _, key := range slices.Sorted(maps.Keys(t.s.revisions)) { // Go compares the bytes of the keys
		for _, r := range t.s.revisions[key] {
			revision(r)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(t.s.requests)) {
		request(t.s.requests[key])
	}
}

func (t userTx) LiveLinks(revision func(user.Revision), request func(user.Request)) {
	for _, list := range t.s.revisions {
		for _, r := range list {
			if r.State == user.Live {
				r.Value = nil
				revision(r)
			}
		}
	}
	for _, r := range t.s.requests {
		if r.State != user.Erased {
			request(r)
		}
	}
}

// check stops a call whose deadline passed, before its transaction starts or commits.
func check(ctx context.Context) {
	if err := ctx.Err(); err != nil {
		ops.Raise(err)
	}
}
