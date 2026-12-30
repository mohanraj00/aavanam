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
	bytes   bool  // the item is `ok` and it needs the payload bytes
	size    int64 // canonical descriptor bytes of an ok item
}

// readManyDescriptorBatch is the largest part of the request whose
// descriptors the store loads before it checks the running result bound.
const readManyDescriptorBatch = 16

// ReadMany is the operation `read_many` (CRD-MANY-1 to CRD-MANY-6).
// It checks the result bounds after each part of the list and keeps the
// checked descriptors of that call independently of the shared cache.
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
	var payloads, descriptors int64
	for start := 0; start < len(refs); start += readManyDescriptorBatch {
		checkContext(c)
		part := refs[start:min(start+readManyDescriptorBatch, len(refs))]
		var added []string
		for _, ref := range part {
			if entries[ref] == nil {
				entries[ref] = &entry{}
				added = append(added, ref)
			}
		}
		if len(added) > 0 {
			readManyPart(c, rc, entries, added)
			different = append(different, added...)
		}
		for _, ref := range part { // each occurrence counts, also a repeated reference (CRD-MANY-4)
			e := entries[ref]
			descriptors += e.size
			if e.bytes && !only {
				payloads += e.payload.Size
			}
			if payloads > ops.ReadManyMaxPayloadBytes || descriptors > ops.ReadManyMaxDescriptorBytes {
				ops.Fail("incomplete_result")
			}
		}
	}
	b := budget.Of(c.Ctx)
	for _, ref := range refs { // NET-LIM-3: also before the store loads the bytes and makes the items
		e := entries[ref]
		if e.item.Status != "ok" {
			b.Item(e.item)
			continue
		}
		b.Add(int64(len(`{"descriptor":,"kind":"","reasons":[],"ref":"","status":"ok"}`)+len(check.Kind(e.desc))+len(ref))+e.size, 1)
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

// readManyPart checks each new reference of one part. A missing or damaged
// descriptor gives the refusal of CRD-READ-6. The payload-presence and deferred
// checks precede the descriptor sum because the limit counts ok items only.
func readManyPart(c *ops.Call, rc *ops.ReadContext, entries map[string]*entry, refs []string) {
	members := rc.HasEach(refs)
	values := c.DescriptorBatch(kept(refs, func(ref string) bool { return members[ref] }))
	var named []string
	for _, ref := range refs {
		e := entries[ref]
		if !members[ref] {
			e.item = envelope.Refused([]string{rc.Locate(ref)}, ref)
			continue
		}
		desc, has := values[ref]
		if !has {
			rc.StillOpen()
			e.item = envelope.Refused([]string{"descriptor_mismatch"}, ref)
			continue
		}
		e.desc = desc
		e.item = envelope.Item{Status: "ok"}
		if e.payload, e.bytes = check.PayloadOf(e.desc, "payload"); e.bytes {
			named = append(named, e.payload.Digest)
		}
	}
	if len(named) > 0 {
		stored := c.HasBlobs(named)
		deferred := c.Deferred(kept(refs, func(ref string) bool { return entries[ref].bytes }))
		for _, ref := range refs {
			e := entries[ref]
			if !e.bytes {
				continue
			}
			available := stored[e.payload.Digest]
			if available && deferred[ref] {
				_, available = c.Blob(e.payload.Digest, ref)
			}
			if !available {
				e.item, e.bytes = envelope.Refused([]string{"payload_missing"}, ref), false
				e.desc = jsontext.Value{} // a refused item does not retain a descriptor
			}
		}
	}
	for _, ref := range refs {
		if e := entries[ref]; e.item.Status == "ok" {
			e.size = int64(len(canon.Canonical(e.desc)))
		}
	}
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
