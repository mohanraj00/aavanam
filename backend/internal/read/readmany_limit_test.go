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
