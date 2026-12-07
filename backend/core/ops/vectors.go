package ops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"sync"

	"github.com/mohanraj00/aavanam/backend/core/check"
)

// The limit of the vectors cache of a store, in bytes (Store.VectorsCacheBytes).
const (
	// DefaultVectorsCacheBytes is the limit of a store with no configured value.
	DefaultVectorsCacheBytes = 128 << 20
	// MinVectorsCacheBytes is the least limit: the largest size of one `vectors` payload (IDX-VEC-2). Thus each
	// payload agrees with the limit, and a search never needs more than the limit.
	MinVectorsCacheBytes = check.MaxVectorsBytes
)

// vectorsKey names one payload of the cache. The size is the size of the descriptor. Thus a descriptor with an
// incorrect size does not use the bytes of a descriptor with the correct size (BUN-IMP-12).
type vectorsKey struct {
	digest string
	size   int64
}

// vectorsEntry is one payload that the cache loads or keeps. The lock of the cache protects each field. The
// bytes do not change after the load.
type vectorsEntry struct {
	data  []byte
	ok    bool          // the load ended, and the store has the bytes of the key
	done  chan struct{} // closes when the load ends
	users int           // the calls that load, wait for or use the bytes
	used  int64         // the position of the last use in the order of the uses
}

// vectorsCache keeps the bytes of the field `vectors` of retrieval indexes, by digest. It is derived data
// (IDX-DEF-5): a search checks the membership of the index before it reads the cache, and the result does not
// depend on the cache.
//
// The limit counts the bytes that a call loads, the bytes that a call uses and the bytes that the cache only
// keeps. A load waits until its bytes agree with the limit. One load at a time runs for each key, and the other
// calls wait for it. A call uses one payload at a time, so two calls cannot wait for each other.
type vectorsCache struct {
	mu      sync.Mutex
	epoch   int64 // the removal epoch of the store (Store.sync)
	bytes   int64 // the sum of the sizes of the entries, and of the dropped entries that a call uses
	uses    int64
	entries map[vectorsKey]*vectorsEntry
	freed   chan struct{} // closes when bytes are free, then a new channel replaces it
}

func newVectorsCache() *vectorsCache {
	return &vectorsCache{entries: map[vectorsKey]*vectorsEntry{}, freed: make(chan struct{})}
}

// drop takes each entry out of the cache, after a removal of content. A call that uses an entry keeps its bytes
// until it ends. A later call reads the bytes again from the store (REL-RMV-4, LIF-GC-5).
func (v *vectorsCache) drop(epoch int64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.epoch = epoch
	for key, entry := range v.entries {
		delete(v.entries, key)
		if entry.users == 0 {
			v.bytes -= key.size
		}
	}
	v.wake()
}

// wake tells each load that waits to look for room again.
func (v *vectorsCache) wake() {
	close(v.freed)
	v.freed = make(chan struct{})
}

// room takes out the entries that no call uses, the oldest use first, until a number of bytes agrees with the
// limit. It returns false if the calls use too many bytes.
func (v *vectorsCache) room(size, limit int64) bool {
	for v.bytes+size > limit {
		var oldest *vectorsEntry
		var key vectorsKey
		for k, entry := range v.entries {
			if entry.users == 0 && (oldest == nil || entry.used < oldest.used) {
				oldest, key = entry, k
			}
		}
		if oldest == nil {
			return false
		}
		delete(v.entries, key)
		v.bytes -= key.size
	}
	return true
}

// release ends the use of an entry by one call.
func (v *vectorsCache) release(key vectorsKey, entry *vectorsEntry) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if entry.users--; entry.users > 0 {
		return
	}
	if v.entries[key] != entry {
		v.bytes -= key.size
	}
	v.wake() // also for a kept entry: a load that waits can now take it out
}

// loaded records the end of a load. An entry with no bytes does not stay: a later write can add them.
func (v *vectorsCache) loaded(key vectorsKey, entry *vectorsEntry, data []byte, ok bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	entry.data, entry.ok = data, ok
	if !ok && v.entries[key] == entry {
		delete(v.entries, key)
	}
	close(entry.done)
}

// get returns the entry of a key, or false if the store does not have its bytes. `epoch` is the removal epoch at
// the start of the call: after a removal that the call did not see, the call does not share an entry. `load`
// reads the bytes from the store. If the result is true, the caller releases the entry.
func (v *vectorsCache) get(ctx context.Context, key vectorsKey, epoch, limit int64, load func() ([]byte, bool)) (*vectorsEntry, bool) {
	for {
		v.mu.Lock()
		v.uses++
		entry, shared := v.entries[key]
		if shared && v.epoch == epoch {
			entry.users++
			entry.used = v.uses
			v.mu.Unlock()
			select {
			case <-entry.done:
			case <-ctx.Done():
				v.release(key, entry)
				Raise(ctx.Err())
			}
			if entry.ok {
				return entry, true
			}
			// The store did not have the bytes at the time of the other load, or a fault stopped that load, for
			// example the deadline of its call. This call makes its own load.
			v.release(key, entry)
			continue
		}
		if !v.room(key.size, limit) {
			freed := v.freed
			v.mu.Unlock()
			select {
			case <-freed:
			case <-ctx.Done():
				Raise(ctx.Err())
			}
			continue
		}
		entry = &vectorsEntry{done: make(chan struct{}), users: 1, used: v.uses}
		v.bytes += key.size
		if v.epoch == epoch {
			v.entries[key] = entry
		}
		v.mu.Unlock()
		var data []byte
		ok := false
		defer func() { // also after a storage fault: the panic continues
			v.loaded(key, entry, data, ok)
			if !ok {
				v.release(key, entry)
			}
		}()
		data, ok = load()
		return entry, ok
	}
}

// digestPart is the number of bytes of a digest between two checks of the context.
const digestPart = 1 << 20

// digest is jsontext.Digest for a large payload. At the end of the context, it stops the call.
func (c *Call) digest(data []byte) string {
	hash := sha256.New()
	for part := range slices.Chunk(data, digestPart) {
		if err := c.Ctx.Err(); err != nil {
			Raise(err)
		}
		hash.Write(part)
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil))
}

// Vectors gives the bytes of the field `vectors` of an index to fn. It returns false, with no call of fn, if the
// bytes are not in the store or if they do not agree with the digest and the size of the descriptor. These are the
// deferred checks of the descriptor (BUN-IMP-12, IDX-VEC-5). The caller checks first that the index is a member of
// the read context. fn does not change the bytes, and it does not keep them.
func (c *Call) Vectors(payload check.Payload, fn func(data []byte)) bool {
	if payload.Size < 0 || payload.Size > check.MaxVectorsBytes {
		return false // no bytes agree with this size, and it must not change the count of the cache
	}
	cache, key := c.Store.vectors, vectorsKey{payload.Digest, payload.Size}
	limit := c.Store.VectorsCacheBytes
	if limit == 0 {
		limit = DefaultVectorsCacheBytes
	}
	entry, ok := cache.get(c.Ctx, key, c.epoch, max(limit, MinVectorsCacheBytes), func() ([]byte, bool) {
		data, ok := c.S.Blob(key.digest)
		if !ok || int64(len(data)) != key.size || c.digest(data) != key.digest {
			return nil, false
		}
		return data, true
	})
	if !ok {
		return false
	}
	defer cache.release(key, entry)
	fn(entry.data)
	return true
}
