package ops

import (
	"cmp"
	"slices"
	"sync/atomic"

	"github.com/mohanraj00/aavanam/backend/core/jsontext"
)

// A preload reads one bounded part at a time even if the caller names a
// context with many large descriptors.
const descriptorPreloadPart = 64

func (s *Store) descriptorCacheLimit() int64 {
	if s.DescriptorCacheBytes == 0 {
		return DefaultDescriptorCacheBytes
	}
	return max(s.DescriptorCacheBytes, 0)
}

// cachedDescriptor is one descriptor of the cache of a store. The value and the
// size do not change.
type cachedDescriptor struct {
	value jsontext.Value
	size  int64        // canonical byte length
	used  atomic.Int64 // the number of the last call that used the descriptor
}

// use records the use by a call. A reader holds only the read lock of the
// store, so two calls can record their uses at the same time.
func (d *cachedDescriptor) use(call int64) {
	for {
		last := d.used.Load()
		if last >= call || d.used.CompareAndSwap(last, call) {
			return
		}
	}
}

// cached returns a descriptor of the cache and records its use. The caller has
// at least the read lock of the store.
func (c *Call) cached(ref string) (jsontext.Value, bool) {
	entry, ok := c.Store.cache[ref]
	if !ok {
		return jsontext.Value{}, false
	}
	entry.use(c.number)
	return entry.value, true
}

// descriptorCacheFull tells that the cache cannot keep a new descriptor for
// this call.
func (c *Call) descriptorCacheFull() bool {
	c.Store.mu.RLock()
	defer c.Store.mu.RUnlock()
	return c.noRoom || c.Store.descriptorCacheLimit() == 0
}

// DescriptorCacheUsage returns the sum of the canonical byte lengths of the
// descriptors retained in the cache. It gives no measure of total process
// memory.
func (s *Store) DescriptorCacheUsage() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cacheBytes
}

// keepDescriptor retains a checked descriptor when there is room for it. The
// caller has the lock of the store and has checked the removal epoch. A
// concurrent load of the same descriptor costs memory only one time.
func (c *Call) keepDescriptor(ref string, value jsontext.Value, size int64) {
	s := c.Store
	if entry, exists := s.cache[ref]; exists {
		entry.use(c.number)
		return
	}
	if size > s.descriptorCacheLimit() {
		return
	}
	if !c.descriptorRoom(size) {
		c.noRoom = true
		return
	}
	entry := &cachedDescriptor{value: value, size: size}
	entry.used.Store(c.number)
	s.cache[ref] = entry
	s.cacheBytes += size
}

// descriptorRoom makes room for one descriptor. It takes out only descriptors
// with a last use by an earlier call, the oldest use first. Thus a call that
// needs more than the limit keeps its first descriptors, and does not take them
// out again and again. One pass frees at least one eighth of the limit if
// it can, so the cost of a pass is small for each new descriptor. A pass that
// frees too little is the last one of the call.
func (c *Call) descriptorRoom(size int64) bool {
	s := c.Store
	limit := s.descriptorCacheLimit()
	fits := func() bool { return s.cacheBytes+size <= limit && len(s.cache) < cacheLimit }
	if fits() {
		return true
	}
	if c.swept {
		return false
	}
	type candidate struct {
		ref  string
		used int64
	}
	var old []candidate
	for ref, entry := range s.cache {
		if used := entry.used.Load(); used < c.number {
			old = append(old, candidate{ref, used})
		}
	}
	slices.SortFunc(old, func(a, b candidate) int { return cmp.Compare(a.used, b.used) })
	for _, o := range old {
		if s.cacheBytes+size <= limit-limit/8 && len(s.cache) < cacheLimit-cacheLimit/8 {
			return true
		}
		s.cacheBytes -= s.cache[o.ref].size
		delete(s.cache, o.ref)
	}
	c.swept = true
	return fits()
}

// DescriptorBatch returns the checked descriptors of one part of a request.
// A descriptor that is absent or fails its reference check is absent from
// the result (CRD-READ-6). A storage fault stops the call. The caller can use
// the values also if the shared cache did not have space to keep them.
func (c *Call) DescriptorBatch(refs []string) map[string]jsontext.Value {
	values := make(map[string]jsontext.Value, len(refs))
	s := c.Store
	seen := map[string]bool{}
	var absent []string
	s.mu.RLock()
	for _, ref := range refs {
		if seen[ref] {
			continue
		}
		seen[ref] = true
		if value, has := c.cached(ref); has {
			values[ref] = value
		} else {
			absent = append(absent, ref)
		}
	}
	s.mu.RUnlock()
	if len(absent) == 0 {
		return values
	}
	batch, ok := c.S.(BatchReader)
	if !ok {
		for _, ref := range absent {
			var value jsontext.Value
			var has bool
			if Intact(func() { value, has = c.Descriptor(ref) }) && has {
				values[ref] = value
			}
		}
		return values
	}
	texts := batch.Objects(absent)
	for _, ref := range absent {
		if text, has := texts[ref]; has {
			if value, intact := stored(ref, text); intact {
				values[ref] = value
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.epoch == c.epoch {
		for _, ref := range absent {
			if value, has := values[ref]; has {
				c.keepDescriptor(ref, value, int64(len(texts[ref])))
			}
		}
	}
	return values
}
