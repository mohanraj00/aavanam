package ops

import "github.com/mohanraj00/aavanam/backend/core/jsontext"

// A preload reads one bounded part at a time even if the caller names a
// context with many large descriptors.
const descriptorPreloadPart = 64

func (s *Store) descriptorCacheLimit() int64 {
	if s.DescriptorCacheBytes == 0 {
		return DefaultDescriptorCacheBytes
	}
	return max(s.DescriptorCacheBytes, 0)
}

func (s *Store) descriptorCacheFull() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cacheBytes >= s.descriptorCacheLimit() || len(s.cache) >= cacheLimit
}

// DescriptorCacheUsage returns the sum of the canonical byte lengths of the
// descriptors retained in the cache. It gives no measure of total process
// memory.
func (s *Store) DescriptorCacheUsage() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cacheBytes
}

// keepDescriptor retains a checked descriptor when it fits. The caller has
// s.mu and has checked the removal epoch. A concurrent load of the same
// descriptor costs memory only one time.
func (s *Store) keepDescriptor(ref string, value jsontext.Value, size int64) {
	if _, exists := s.cache[ref]; exists {
		return
	}
	if size > s.descriptorCacheLimit()-s.cacheBytes || len(s.cache) >= cacheLimit {
		return
	}
	if s.cacheSizes == nil {
		s.cacheSizes = map[string]int64{}
	}
	s.cache[ref] = value
	s.cacheSizes[ref] = size
	s.cacheBytes += size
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
		if value, has := s.cache[ref]; has {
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
				s.keepDescriptor(ref, value, int64(len(texts[ref])))
			}
		}
	}
	return values
}
