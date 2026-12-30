package read

import (
	"encoding/base64"

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/check"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/internal/budget"
)

// entry is one different reference of a `read_many` request.
type entry struct {
	item    envelope.Item
	desc    jsontext.Value
	payload check.Payload
	bytes   bool // the item is `ok` and it needs the payload bytes
}

// ReadMany is the operation `read_many` (CRD-MANY-1 to CRD-MANY-6). It makes a fixed number of storage reads for
// the full list, if the storage has the optional parts of a Reader for lists.
func ReadMany(c *ops.Call) envelope.Envelope {
	c.Strict([]ops.Field{ops.Req("context", ops.IsStr), ops.Req("refs", ops.IsRefs), ops.Opt("descriptors_only", ops.IsBool)}, nil, []string{"refs"})
	rc := c.Context()
	refs := ops.Strings(field(c.Request, "refs"))
	if len(refs) > ops.ReadManyMaxRefs {
		ops.Fail("incomplete_result") // CRD-MANY-4 limit 1
	}
	option, _ := c.Request.Get("descriptors_only")
	only := option.Bool

	entries := make(map[string]*entry, len(refs))
	var different []string
	for _, ref := range refs {
		if entries[ref] == nil {
			entries[ref] = &entry{}
			different = append(different, ref)
		}
	}
	members := rc.HasEach(different)
	c.Preload(kept(different, func(ref string) bool { return members[ref] }))
	var named []string // the payload digests of the members
	for _, ref := range different {
		e := entries[ref]
		if !members[ref] {
			e.item = envelope.Refused([]string{rc.Locate(ref)}, ref)
			continue
		}
		has := false
		if !ops.Intact(func() { e.desc, has = c.Descriptor(ref) }) || !has {
			rc.StillOpen()
			e.item = envelope.Refused([]string{"descriptor_mismatch"}, ref) // CRD-READ-6
			continue
		}
		e.item = envelope.Item{Status: "ok"}
		if e.payload, e.bytes = check.PayloadOf(e.desc, "payload"); e.bytes {
			named = append(named, e.payload.Digest)
		}
	}
	stored := c.HasBlobs(named)
	deferred := c.Deferred(kept(different, func(ref string) bool { return entries[ref].bytes }))
	for _, ref := range different {
		e := entries[ref]
		if !e.bytes {
			continue
		}
		available := stored[e.payload.Digest]
		if available && deferred[ref] { // BUN-IMP-12. A different damaged descriptor stops the operation (CTX-CHK-2)
			_, available = c.Blob(e.payload.Digest, ref)
		}
		if !available {
			e.item, e.bytes = envelope.Refused([]string{"payload_missing"}, ref), false
		}
	}
	sizes := make(map[string]int64, len(different)) // the canonical descriptors of the `ok` items
	for _, ref := range different {
		if e := entries[ref]; e.item.Status == "ok" {
			sizes[ref] = int64(len(canon.Canonical(e.desc)))
		}
	}
	var payloads, descriptors int64
	for _, ref := range refs { // CRD-MANY-4 limits 2 and 3: before the store loads the bytes and makes the items
		descriptors += sizes[ref]
		if e := entries[ref]; e.bytes && !only {
			payloads += e.payload.Size
		}
		if payloads > ops.ReadManyMaxPayloadBytes || descriptors > ops.ReadManyMaxDescriptorBytes {
			ops.Fail("incomplete_result")
		}
	}
	b := budget.Of(c.Ctx)
	for _, ref := range refs { // NET-LIM-3: also before the store loads the bytes and makes the items
		e := entries[ref]
		if e.item.Status != "ok" {
			b.Item(e.item)
			continue
		}
		b.Add(int64(len(`{"descriptor":,"kind":"","reasons":[],"ref":"","status":"ok"}`)+len(check.Kind(e.desc))+len(ref))+sizes[ref], 1)
		if only {
			continue
		}
		b.Add(int64(len(`"data":,"row":null,"selector":null,`)), 1)
		if e.bytes {
			b.Add(int64(len(`""`)+base64.StdEncoding.EncodedLen(int(e.payload.Size))), 1)
		} else {
			b.Add(int64(len(`null`)), 1)
		}
	}
	var data map[string][]byte
	if !only {
		var needed []string
		for _, ref := range different {
			if entries[ref].bytes {
				needed = append(needed, entries[ref].payload.Digest)
			}
		}
		data = c.Blobs(needed)
	}
	for _, ref := range different {
		e := entries[ref]
		if e.item.Status != "ok" {
			continue
		}
		fields := []jsontext.Member{m("ref", jsontext.S(ref)), m("kind", jsontext.S(check.Kind(e.desc))), m("descriptor", e.desc)}
		if !only { // CRD-MANY-3
			value := jsontext.Value{}
			if e.bytes {
				payload, ok := data[e.payload.Digest]
				if !ok { // an update removed the bytes after the first read
					rc.StillOpen()
					e.item = envelope.Refused([]string{"payload_missing"}, ref)
					continue
				}
				value = jsontext.S(ops.B64(payload))
			}
			fields = append(fields, m("selector", jsontext.Value{}), m("data", value), m("row", jsontext.Value{}))
		}
		e.item = item(fields...)
	}
	items := make([]envelope.Item, len(refs))
	for n, ref := range refs {
		items[n] = entries[ref].item
	}
	return result(c, rc, items, false)
}

// kept returns the references of the list that the condition selects, in the order of the list.
func kept(refs []string, keep func(ref string) bool) []string {
	var out []string
	for _, ref := range refs {
		if keep(ref) {
			out = append(out, ref)
		}
	}
	return out
}
