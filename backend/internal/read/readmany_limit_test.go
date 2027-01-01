package read

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// A group of distinct descriptors exceeds the descriptor sum before the
// final group. No payload bytes or later group of descriptors are needed
// to give the refusal of CRD-MANY-4.
func TestReadManyStopsDescriptorLoadsAtTheLimit(t *testing.T) {
	c := newChecked(t, 1)
	data := []byte("sample note\n")
	var notes []object
	for n := range 24 {
		descriptor := object{
			"descriptor_profile": "aavanam/base/v1",
			"kind":               "artifact",
			"artifact_type":      "sample/document/v1",
			"logical_id":         fmt.Sprintf("note-%02d-", n),
			"payload": object{
				"digest":     jsontext.Digest(data),
				"media_type": "text/plain",
				"size":       len(data),
			},
		}
		raw, err := json.Marshal(descriptor)
		if err != nil {
			t.Fatal(err)
		}
		// Each canonical descriptor is one byte above one sixteenth of
		// the result bound. The first 16 exceed the bound.
		descriptor["logical_id"] = descriptor["logical_id"].(string) +
			strings.Repeat("n", ops.ReadManyMaxDescriptorBytes/16+1-len(raw))
		notes = append(notes, descriptor)
	}
	refs := c.put([][]byte{data}, notes...)
	bindings := object{}
	for n, ref := range refs {
		bindings[fmt.Sprintf("note-%02d", n)] = ref
	}
	set := c.put(nil, object{"kind": "binding-set", "bindings": bindings})[0]
	unit := c.put(nil, object{"kind": "knowledge-unit", "binding_set": set})[0]
	c.id = c.context(unit)
	c.open()
	c.store.DescriptorCacheBytes = 2 << 20
	c.counts.descriptors.Store(0)
	c.counts.single.Store(0)
	c.counts.blobs.Store(0)

	e := c.call("read_many", object{"context": c.id, "refs": refs, "descriptors_only": true})
	want(t, "the descriptor sum", e, "failed:incomplete_result")
	if len(e.Items) != 0 {
		t.Fatal("the refused call has items")
	}
	if got := c.counts.descriptors.Load(); got != int64(readManyDescriptorBatch) || got >= int64(len(refs)) {
		t.Errorf("the refused call read %d of %d descriptors, want one part of %d", got, len(refs), readManyDescriptorBatch)
	}
	if got := c.counts.single.Load(); got != 0 {
		t.Errorf("the refused call repeated %d single reads", got)
	}
	if got := c.counts.blobs.Load(); got != 0 {
		t.Errorf("the refused call read %d payloads", got)
	}
	if got, expected := c.store.DescriptorCacheUsage(), int64(ops.ReadManyMaxDescriptorBytes/16+1); got != expected {
		t.Errorf("cache cost %d, want %d for one fitting descriptor", got, expected)
	}
}

// A bound on retained descriptors does not change a successful complete
// search or listing. A smaller cache makes the store read more descriptors.
func TestListingsKeepDescriptorCacheWithinLimit(t *testing.T) {
	c := newChecked(t, 24)
	for _, request := range []struct {
		operation string
		fields    object
	}{
		{"search_text", object{"query": "page"}},
		{"list_items", object{"kinds": []string{"knowledge-unit"}}},
	} {
		c.open()
		c.store.DescriptorCacheBytes = 1024
		request.fields["context"] = c.id
		e := c.call(request.operation, request.fields)
		want(t, request.operation, e, "ok")
		if len(e.Items) != 24 {
			t.Errorf("%s gives %d items, want 24", request.operation, len(e.Items))
		}
		if got := c.store.DescriptorCacheUsage(); got <= 0 || got > c.store.DescriptorCacheBytes {
			t.Errorf("%s cache cost %d exceeds its limit or is empty", request.operation, got)
		}
	}
}

func TestDescriptorCacheForgetDropsItsCost(t *testing.T) {
	c := newChecked(t, 1)
	c.store.DescriptorCacheBytes = 1024
	want(t, "read", c.call("read", object{"context": c.id, "ref": c.documents[0]}), "ok")
	if c.store.DescriptorCacheUsage() <= 0 {
		t.Fatal("the read did not retain the descriptor")
	}
	c.store.Forget(c.documents)
	if got := c.store.DescriptorCacheUsage(); got != 0 {
		t.Errorf("the forgotten descriptor leaves %d cache bytes", got)
	}
}

// Concurrent loads of one descriptor must not charge the same retained
// descriptor more than one time.
func TestDescriptorCacheConcurrentLoads(t *testing.T) {
	c := newChecked(t, 1)
	ref := c.documents[0]
	_, text, found := c.storage.Session(context.Background()).Object(ref)
	if !found {
		t.Fatal("fixture has no descriptor")
	}
	c.store.DescriptorCacheBytes = int64(len(text))
	var group sync.WaitGroup
	for range 16 {
		group.Go(func() {
			want(t, "concurrent read", c.call("read", object{"context": c.id, "ref": ref}), "ok")
		})
	}
	group.Wait()
	if got := c.store.DescriptorCacheUsage(); got != int64(len(text)) {
		t.Errorf("cache cost %d, want one descriptor of %d bytes", got, len(text))
	}
}

// readGroup reads a list of descriptors in one call and returns the number of
// descriptors that the call read from the storage.
func readGroup(t *testing.T, c *checked, refs []string) int64 {
	t.Helper()
	before := c.counts.descriptors.Load() + c.counts.single.Load()
	e := c.call("read_many", object{"context": c.id, "refs": refs, "descriptors_only": true})
	want(t, "read_many", e, "ok")
	if got := c.store.DescriptorCacheUsage(); got > c.store.DescriptorCacheBytes {
		t.Errorf("cache cost %d is above the limit %d", got, c.store.DescriptorCacheBytes)
	}
	return c.counts.descriptors.Load() + c.counts.single.Load() - before
}

// An operation that needs each descriptor of a large list reads them in parts, also if the cache has no room for them.
func TestListingsReadInPartsWithAFullCache(t *testing.T) {
	c := newChecked(t, 200)
	requests := map[string]object{"list_items": {"context": c.id, "limit": 10}, "search_text": {"context": c.id, "query": "page", "limit": 10}}
	want := map[string]string{}
	for operation, request := range requests {
		want[operation] = string(c.call(operation, request).JSON())
	}
	for operation, request := range requests {
		c.open() // the check of the context (CTX-CHK-3) is a part of this measure
		c.store.DescriptorCacheBytes = 1024
		c.counts.single.Store(0)
		c.counts.descriptors.Store(0)
		e := c.call(operation, request)
		if got := string(e.JSON()); got != want[operation] {
			t.Errorf("%s with a small cache:\n got  %.400s\n want %.400s", operation, got, want[operation])
		}
		if single, all := c.counts.single.Load(), c.counts.descriptors.Load(); single > int64(len(e.Items)) || all < 2*200 { // `search_text` reads the descriptor of each item of its result
			t.Errorf("%s: %d single reads, and %d descriptors in parts", operation, single, all)
		}
	}
}

// A full cache gives the room of descriptors that only an earlier call used to
// the descriptors of a new call (#357).
func TestDescriptorCacheReplacesOldDescriptors(t *testing.T) {
	c := newChecked(t, 40)
	old, recent := c.documents[:20], c.documents[20:]
	c.store.DescriptorCacheBytes = 1 << 20
	readGroup(t, c, recent)
	size := c.store.DescriptorCacheUsage()
	c.open()
	c.store.DescriptorCacheBytes = size * 5 / 4
	readGroup(t, c, old)
	if got := readGroup(t, c, recent); got < int64(len(recent)) {
		t.Fatalf("the first read of the group read %d descriptors, want %d", got, len(recent))
	}
	if got := readGroup(t, c, recent); got != 0 {
		t.Errorf("the second read of the group read %d descriptors again", got)
	}
	c.store.Forget(c.documents)
	if got := c.store.DescriptorCacheUsage(); got != 0 {
		t.Errorf("the forgotten descriptors leave %d cache bytes", got)
	}
}

// A call that needs more than the limit keeps its first descriptors. It does
// not take them out for its later ones, so each later call finds them.
func TestDescriptorCacheKeepsThePartOfALargeCall(t *testing.T) {
	c := newChecked(t, 40)
	size := int64(0)
	for _, ref := range c.documents {
		_, text, _ := c.storage.Session(context.Background()).Object(ref)
		size += int64(len(text))
	}
	c.store.DescriptorCacheBytes = size / 2
	readGroup(t, c, c.documents)
	for range 3 {
		if got := readGroup(t, c, c.documents); got > 21 {
			t.Errorf("a repeated call read %d of 40 descriptors, want the half that did not fit", got)
		}
	}
}

// Calls at the same time that compete for the room get correct results, and the
// cost of the cache stays correct.
func TestDescriptorCacheConcurrentReplacement(t *testing.T) {
	c := newChecked(t, 48)
	c.store.DescriptorCacheBytes = 4096
	var group sync.WaitGroup
	for n := range 12 {
		part := c.documents[n%4*12:][:12]
		group.Go(func() {
			for range 20 {
				readGroup(t, c, part)
			}
		})
	}
	group.Wait()
	if c.store.DescriptorCacheUsage() == 0 {
		t.Error("the cache is empty")
	}
	c.store.Forget(c.documents)
	if got := c.store.DescriptorCacheUsage(); got != 0 {
		t.Errorf("the forgotten descriptors leave %d cache bytes", got)
	}
}
