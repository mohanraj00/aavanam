package ops

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mohanraj00/aavanam/backend/core/check"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
)

// get runs vectorsCache.get and returns its storage fault.
func (v *vectorsCache) tryGet(ctx context.Context, key vectorsKey, epoch, limit int64, load func() ([]byte, bool)) (entry *vectorsEntry, ok bool, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = p.(*Fault).Err
		}
	}()
	entry, ok = v.get(ctx, key, epoch, limit, load)
	return entry, ok, nil
}

// wait returns when the condition is true.
func wait(t *testing.T, what string, condition func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !condition(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("no %s after 10 seconds", what)
		}
	}
}

func (v *vectorsCache) users(key vectorsKey) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	if entry := v.entries[key]; entry != nil {
		return entry.users
	}
	return 0
}

// Concurrent loads of different digests stay below the limit: the bytes of the loads, of the calls that use an entry
// and of the kept entries. One load at a time runs for each digest.
func TestVectorsCacheStaysBelowTheLimit(t *testing.T) {
	const limit = 1000
	cache := newVectorsCache()
	var live, most, loads atomic.Int64 // the bytes that the calls load or use
	loading := make([]atomic.Int64, 12)
	var group sync.WaitGroup
	for worker := range 16 {
		group.Go(func() {
			random := rand.New(rand.NewPCG(1, uint64(worker)))
			for range 200 {
				n := random.IntN(len(loading))
				key := vectorsKey{fmt.Sprint("digest-", n), int64(100 + 80*n)} // 100 to 980 bytes
				entry, ok := cache.get(context.Background(), key, 0, limit, func() ([]byte, bool) {
					if loading[n].Add(1) != 1 {
						t.Error("two loads of one digest at the same time")
					}
					loads.Add(1)
					total := live.Add(key.size)
					for old := most.Load(); total > old && !most.CompareAndSwap(old, total); old = most.Load() {
					}
					time.Sleep(time.Duration(random.IntN(50)) * time.Microsecond)
					live.Add(-key.size)
					loading[n].Add(-1)
					return make([]byte, key.size), true
				})
				if !ok || int64(len(entry.data)) != key.size {
					t.Error("the load gave no bytes")
				}
				cache.mu.Lock()
				kept := int64(0)
				for k := range cache.entries {
					kept += k.size
				}
				if cache.bytes > limit || kept > cache.bytes {
					t.Errorf("the cache counts %d bytes and keeps %d, and the limit is %d", cache.bytes, kept, limit)
				}
				cache.mu.Unlock()
				cache.release(key, entry)
			}
		})
	}
	group.Wait()
	if most.Load() > limit || loads.Load() == 0 || loads.Load() == 16*200 {
		t.Errorf("%d loads, with %d bytes at the same time", loads.Load(), most.Load())
	}
	cache.drop(1)
	if cache.bytes != 0 || len(cache.entries) != 0 {
		t.Errorf("the empty cache counts %d bytes and %d entries", cache.bytes, len(cache.entries))
	}
}

// The calls for one digest share one load. A load that a fault stopped, and a load that found no bytes, give no result
// to a different call.
func TestVectorsCacheSharesOneLoad(t *testing.T) {
	cache, key := newVectorsCache(), vectorsKey{"d", 1}
	for name, end := range map[string]func() ([]byte, bool){
		"a fault":  func() ([]byte, bool) { Raise(errors.New("stopped")); return nil, false },
		"no bytes": func() ([]byte, bool) { return nil, false },
		"bytes":    func() ([]byte, bool) { return []byte{1}, true },
	} {
		cache.drop(0)
		first, finish := make(chan struct{}), make(chan struct{})
		var group sync.WaitGroup
		group.Go(func() {
			entry, ok, _ := cache.tryGet(context.Background(), key, 0, 10, func() ([]byte, bool) {
				close(first)
				<-finish
				return end()
			})
			if ok {
				cache.release(key, entry)
			}
		})
		<-first
		var loads atomic.Int64
		for range 4 {
			group.Go(func() {
				entry, ok, err := cache.tryGet(context.Background(), key, 0, 10, func() ([]byte, bool) {
					loads.Add(1)
					return []byte{1}, true
				})
				if !ok || err != nil {
					t.Errorf("%s: a call with its own load: %t, %v", name, ok, err)
					return
				}
				cache.release(key, entry)
			})
		}
		wait(t, "shared load", func() bool { return cache.users(key) == 5 })
		close(finish)
		group.Wait()
		if want := map[bool]int64{true: 0, false: 1}[name == "bytes"]; loads.Load() != want {
			t.Errorf("%s: %d more loads, not %d", name, loads.Load(), want)
		}
		if cache.bytes != 1 {
			t.Errorf("%s: the cache counts %d bytes, not 1", name, cache.bytes)
		}
	}
}

// A call that waits for room or for the load of a different call stops at its deadline. A call that started before a
// removal does not share its bytes with a call that started after it.
func TestVectorsCacheDeadlineAndRemoval(t *testing.T) {
	cache, large, small := newVectorsCache(), vectorsKey{"large", 8}, vectorsKey{"small", 4}
	load := func(data ...byte) func() ([]byte, bool) { return func() ([]byte, bool) { return data, true } }
	used, _ := cache.get(context.Background(), large, 0, 10, load(1))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, ok, err := cache.tryGet(ctx, small, 0, 10, load(2)); ok || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a call with no room: %t, %v", ok, err)
	}
	done := make(chan *vectorsEntry)
	go func() {
		entry, _ := cache.get(context.Background(), small, 0, 10, load(2))
		done <- entry
	}()
	cache.release(large, used) // the load that waits takes out the entry that no call uses
	cache.release(small, <-done)
	if cache.bytes != 4 || cache.entries[large] != nil {
		t.Errorf("the cache counts %d bytes, not 4", cache.bytes)
	}

	before, _ := cache.get(context.Background(), small, 0, 10, load(3))
	if before.data[0] != 2 {
		t.Error("the cache did not keep the entry")
	}
	cache.drop(1)
	if cache.bytes != 4 {
		t.Errorf("a dropped entry that a call uses: the cache counts %d bytes, not 4", cache.bytes)
	}
	after, _ := cache.get(context.Background(), small, 1, 10, load(4))
	if after.data[0] != 4 {
		t.Error("a call after the removal uses the bytes from before it")
	}
	cache.release(small, before)
	old, _ := cache.get(context.Background(), small, 0, 10, load(5)) // a call that did not see the removal
	if old.data[0] != 5 || cache.entries[small] != after {
		t.Error("a call from before the removal shares an entry")
	}
	cache.release(small, old)
	cache.release(small, after)
	if cache.bytes != 4 {
		t.Errorf("the cache counts %d bytes, not 4", cache.bytes)
	}
}

// held is a session with one payload. `during` runs while a call loads the payload.
type held struct {
	Session
	data   []byte
	during func()
}

func (h held) Blob(string) ([]byte, bool) {
	h.during()
	return h.data, h.data != nil
}

// A size that is not a size of IDX-VEC-2 does not change the count of the cache, and it gives no bytes (BUN-IMP-12).
func TestVectorsSizeOutsideTheRange(t *testing.T) {
	for _, size := range []int64{math.MinInt64, -1, check.MaxVectorsBytes + 1, math.MaxInt64} {
		ctx, cancel := context.WithCancel(context.Background())
		cancel() // a call that waits for room stops
		store := New(Writer, nil, NewRegistry())
		loads := 0
		call := &Call{Ctx: ctx, Store: store, S: held{during: func() { loads++ }}}
		var fault any
		found := false
		func() {
			defer func() { fault = recover() }()
			found = call.Vectors(check.Payload{Digest: "d", Size: size}, func([]byte) {})
		}()
		if found || fault != nil || loads != 0 || store.vectors.bytes != 0 {
			t.Errorf("the size %d: %t, %v, %d loads", size, found, fault, loads)
		}
	}
}

// second is a context that is past its deadline from its second check.
type second struct {
	context.Context
	checks int
}

func (s *second) Err() error {
	if s.checks++; s.checks >= 2 {
		return context.DeadlineExceeded
	}
	return nil
}

// A context that ends during the digest of the bytes stops the load at the next part of the digest. The bytes have 3
// parts, and the load stops before the second part. The call does not use the bytes, the cache releases their room and
// does not keep them, and the next call loads them.
func TestVectorsDigestStopsAtTheDeadline(t *testing.T) {
	data := make([]byte, 3<<20)
	payload := check.Payload{Digest: jsontext.Digest(data), Size: int64(len(data))}
	ctx := &second{Context: context.Background()}
	store := New(Writer, nil, NewRegistry())
	uses, reserved := 0, int64(0)
	var fault any
	func() {
		defer func() { fault = recover() }()
		(&Call{Ctx: ctx, Store: store, S: held{data: data, during: func() { reserved = store.vectors.bytes }}}).Vectors(payload, func([]byte) { uses++ })
	}()
	if f, ok := fault.(*Fault); !ok || !errors.Is(f.Err, context.DeadlineExceeded) || ctx.checks != 2 || uses != 0 ||
		reserved != int64(len(data)) || store.vectors.bytes != 0 || len(store.vectors.entries) != 0 {
		t.Errorf("a load that stops: %v after %d checks, %d uses, %d bytes", fault, ctx.checks, uses, store.vectors.bytes)
	}
	next := &Call{Ctx: context.Background(), Store: store, S: held{data: data, during: func() {}}}
	if !next.Vectors(payload, func([]byte) { uses++ }) || uses != 1 || store.vectors.bytes != int64(len(data)) {
		t.Errorf("the next load: %d uses, %d bytes", uses, store.vectors.bytes)
	}
}
