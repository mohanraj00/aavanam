package read

import (
	"crypto/rand"
	"encoding/hex"
	"sort"

	"github.com/mohanraj00/aavanam/backend/core/check"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// RootKind tells if a root of open_context can have the kind (CTX-OPN-1). A profile adds a kind: an index
// root (IDX-DEF-3) and an OverlaySet root (FMD-ROT-1).
func RootKind(c *ops.Call, kind string) bool {
	switch kind {
	case "knowledge-unit", "snapshot":
		return true
	case "retrieval-index":
		return c.Store.Profiles[kinds.IndexProfile]
	case "overlay-set":
		return c.Store.Profiles[kinds.FilterMetadataProfile]
	}
	return false
}

func repeat(code string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = code
	}
	return out
}

// isLayer checks the form of the field `layer` of an `open_context` request: an object with the fields
// `ref`, a reference, and `scope`, a string with one or more characters, and no other field (LYR-OPN-1).
func isLayer(v jsontext.Value) bool {
	return v.Kind == jsontext.Object && len(v.Obj) == 2 && ops.IsRef(field(v, "ref")) && isNonEmpty(field(v, "scope"))
}

// openForm checks the request form of `open_context`: the checks of CTX-OPN-5 in order, with one reason
// for each affected value. Only a store that declares the layer profile has the field `layer` (LYR-PRF-1).
// The field `indexes` also needs the retrieval index profile (IDX-LAY-1).
func openForm(request jsontext.Value, declared kinds.Profiles) {
	layers := declared[kinds.LayerProfile]
	fields := map[string]ops.Test{"roots": ops.IsRef, "heads": ops.IsStr, "capabilities": ops.IsStr}
	if layers && declared[kinds.IndexProfile] {
		fields["indexes"] = ops.IsRef
	}
	unknown := 0
	for _, m := range request.Obj {
		if _, ok := fields[m.Key]; !ok && m.Key != "skew_policy" && m.Key != "life" && !(layers && m.Key == "layer") {
			unknown++
		}
	}
	if unknown > 0 {
		ops.Fail(repeat("unknown_field", unknown)...)
	}
	types := 0
	for _, name := range []string{"roots", "heads", "capabilities", "indexes"} {
		value, has := request.Get(name)
		if !has {
			continue
		}
		if value.Kind != jsontext.Array {
			types++
			continue
		}
		for _, x := range value.Arr {
			if !fields[name](x) {
				types++
			}
		}
	}
	if policy, has := request.Get("skew_policy"); has && (policy.Kind != jsontext.String || (policy.Str != "reject" && policy.Str != "permit")) {
		types++ // CTX-SKW-3
	}
	if life, has := request.Get("life"); has && !ops.IsCount(1)(life) {
		types++ // CTX-LIF-1
	}
	layer, hasLayer := request.Get("layer")
	if hasLayer && !isLayer(layer) {
		types++ // LYR-OPN-1
	}
	if types > 0 {
		ops.Fail(repeat("field_type", types)...)
	}
	roots, _ := request.Get("roots")
	heads, _ := request.Get("heads")
	capabilities, _ := request.Get("capabilities")
	indexes, hasIndexes := request.Get("indexes")
	counts := 0
	if len(roots.Arr) == 0 && len(heads.Arr) == 0 {
		counts++
	} else if hasLayer && len(roots.Arr)+len(heads.Arr) != 1 {
		counts++ // LYR-OPN-1: a layered context has one root
	}
	if hasIndexes && !hasLayer {
		counts++ // IDX-LAY-1: an index is a root of a context with no layer
	}
	for _, list := range [][]jsontext.Value{heads.Arr, capabilities.Arr, indexes.Arr} {
		seen := map[string]struct{}{}
		for _, x := range list {
			seen[x.Str] = struct{}{}
		}
		counts += len(list) - len(seen)
	}
	if counts > 0 {
		ops.Fail(repeat("field_count", counts)...)
	}
}

// layerItem returns the item of the layer of an `open_context` request: the first check that fails, in the
// order of LYR-OPN-2. `first` is the item of the root or of the head.
func layerItem(c *ops.Call, layer jsontext.Value, first envelope.Item) envelope.Item {
	ref := str(layer, "ref")
	desc, ok := c.Descriptor(ref)
	switch {
	case !ok:
		return envelope.Refused([]string{"unknown_ref"}, ref)
	case check.Kind(desc) != "layer":
		return envelope.Refused([]string{"unsupported_target_kind"}, ref)
	case str(desc, "scope") != str(layer, "scope"): // an exact string (LYR-DEF-2)
		return envelope.Refused([]string{"layer_scope_mismatch"}, ref)
	}
	if first.Status == "ok" {
		base, _ := c.Descriptor(first.Fields[0].Val.Str)
		if collection, has := base.Get("collection"); check.Kind(base) != "snapshot" || !has || collection.Str != str(desc, "base") {
			return envelope.Refused([]string{"layer_base_mismatch"}, ref)
		}
	}
	return envelope.Ref(ref)
}

// indexItem returns the item of one index of `indexes`: the first check that fails, in the order of
// IDX-LAY-2. `first` is the item of the root or of the head.
func indexItem(c *ops.Call, ref string, first envelope.Item) envelope.Item {
	desc, ok := c.Descriptor(ref)
	switch {
	case !ok:
		return envelope.Refused([]string{"unknown_ref"}, ref)
	case check.Kind(desc) != "retrieval-index":
		return envelope.Refused([]string{"unsupported_target_kind"}, ref)
	}
	if first.Status == "ok" {
		if base := first.Fields[0].Val.Str; str(desc, "snapshot") != base {
			return envelope.Refused([]string{"index_stale"}, ref, base)
		}
	}
	return envelope.Ref(ref)
}

// OpenContext is the operation `open_context` (document 08). It resolves each head in one read, checks
// each root, and records the context with the closure of its roots as its content (CTX-OPN-1 to CTX-OPN-3).
// With the field `layer`, it opens a layered context (LYR-OPN-1 to LYR-OPN-3), also with the indexes of the
// field `indexes` (IDX-LAY-1 to IDX-LAY-3). With the field `life`, the
// context has a declared life (CTX-LIF-1). Each `ok` item names the removed objects in the closure of its
// root (REL-RMV-9).
func OpenContext(c *ops.Call) envelope.Envelope {
	openForm(c.Request, c.Store.Profiles)
	table := c.Store.Capabilities()
	var capabilities []string
	if value, has := c.Request.Get("capabilities"); has {
		capabilities = ops.Strings(value)
	} else {
		for capability := range table { // CTX-PRJ-2, IDX-PRF-4
			capabilities = append(capabilities, capability)
		}
	}
	sort.Strings(capabilities)
	var unknown []envelope.Reason
	if value, has := c.Request.Get("capabilities"); has {
		for _, capability := range ops.Strings(value) {
			if _, ok := table[capability]; !ok { // CTX-PRJ-3
				unknown = append(unknown, envelope.Reason{Code: "unsupported_profile", Capabilities: []string{capability}})
			}
		}
	}
	if len(unknown) > 0 {
		ops.FailWith("unsupported", unknown...)
	}
	roots, _ := c.Request.Get("roots")
	heads, _ := c.Request.Get("heads")
	found := c.S.Heads(ops.Strings(heads)) // CTX-VIW-3
	var items []envelope.Item
	for _, root := range roots.Arr { // CTX-OPN-1
		kind := c.Kind(root.Str)
		switch {
		case kind == "":
			items = append(items, envelope.Refused([]string{"unknown_ref"}, root.Str))
		case RootKind(c, kind):
			items = append(items, envelope.Ref(root.Str))
		default:
			items = append(items, envelope.Refused([]string{"unsupported_target_kind"}, root.Str))
		}
	}
	for _, name := range heads.Arr { // CTX-VIW-2
		if head, ok := found[name.Str]; ok {
			items = append(items, envelope.Ref(head))
		} else {
			items = append(items, envelope.Refused([]string{"no_head"}))
		}
	}
	resolved := make([]string, 0, len(items))
	for _, i := range items {
		if i.Status == "ok" {
			resolved = append(resolved, i.Fields[0].Val.Str)
		}
	}
	if layer, has := c.Request.Get("layer"); has { // LYR-OPN-2: the second item
		item := layerItem(c, layer, items[0])
		items = append(items, item)
		if item.Status == "ok" {
			// The record of a layered context has the base snapshot and then the layer (LYR-OPN-3).
			resolved = append(resolved, str(layer, "ref"))
		}
		first := items[0]
		for _, index := range ops.Strings(field(c.Request, "indexes")) { // IDX-LAY-2
			item := indexItem(c, index, first)
			items = append(items, item)
			if item.Status == "ok" {
				resolved = append(resolved, index) // after the layer (IDX-LAY-5)
			}
		}
	}
	composed(c, items)
	allOK := true // CTX-SKW-4: after CTX-OPN-1, CTX-VIW-2 and CTX-CMP-1
	for _, i := range items {
		allOK = allOK && i.Status == "ok"
	}
	policy, hasPolicy := c.Request.Get("skew_policy")
	if allOK && (!hasPolicy || policy.Str == "reject") {
		skewed(c, items)
	}
	status, reasons := envelope.Summary(items, false)
	if status != "ok" {
		return c.Envelope(status, reasons, items)
	}
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		ops.Raise(err)
	}
	id := "ctx-" + hex.EncodeToString(random)
	record := ops.ContextRecord{Roots: resolved, Capabilities: capabilities}
	if life, has := c.Request.Get("life"); has { // CTX-LIF-1: the life starts at the time of the store clock
		seconds, _ := life.Int()
		record.Expires = c.Store.Millis() + seconds*1000
	}
	// The call reads the removed objects before its update. If it finds none, the context has each object
	// of its closures: a removal after this read stops the update, and the call runs again (ops.ErrRemoved).
	sawRemoved := len(c.Removed()) > 0
	// REL-RMV-9: the store reports each object that a removal took from the view. The storage reads the
	// removed objects in its update. A `put` of a different call can add a removed object again after the
	// checks of this call and before that update (REL-RMV-11). Thus an item reports the references of the
	// closure of its root that the content of the context does not have, and not the result of an earlier
	// read (REL-RMV-13). The call reads that content in the same update: a later removal can end the context.
	var members map[string]struct{}
	c.S.Update(func(tx ops.Tx) { // the storage reads the closure of each root one time (KND-DEP-3)
		tx.PutContext(id, record)
		if sawRemoved {
			kept := tx.Members(id)
			members = make(map[string]struct{}, len(kept))
			for _, ref := range kept {
				members[ref] = struct{}{}
			}
		}
	})
	for n := range items {
		removed := []string{}
		if members != nil {
			for ref := range c.References(items[n].Fields[0].Val.Str) {
				if _, kept := members[ref]; !kept {
					removed = append(removed, ref)
				}
			}
			sort.Strings(removed)
		}
		items[n].Fields = append(items[n].Fields[:1:1], m("removed", jsontext.Strings(removed)))
	}
	return c.Envelope("ok", nil, items).WithContext(id) // CTX-OPN-2
}

// CloseContext is the operation `close_context`: it ends an open read context (CTX-LIF-3). A context that
// is not open gives `context_expired` (CTX-LIF-5). The operation changes no object, no bytes and no
// catalog record.
func CloseContext(c *ops.Call) envelope.Envelope {
	c.Strict([]ops.Field{ops.Req("context", ops.IsStr)}, nil, nil)
	rc := c.Context()
	c.S.Update(func(tx ops.Tx) { tx.DeleteContexts([]string{rc.ID}) })
	c.Store.DropCheck(rc.ID)
	return c.Envelope("ok", nil, nil).WithContext(rc.ID)
}

type root struct {
	position int
	ref      string
}

// snapshots returns the position and the reference of each `ok` item with a snapshot root.
func snapshots(c *ops.Call, items []envelope.Item) []root {
	var out []root
	for n, i := range items {
		if i.Status == "ok" && c.Kind(i.Fields[0].Val.Str) == "snapshot" {
			out = append(out, root{n, i.Fields[0].Val.Str})
		}
	}
	return out
}

func collectionOf(c *ops.Call, ref string) string {
	desc, _ := c.Descriptor(ref)
	collection, _ := desc.Get("collection")
	return collection.Str
}

// composed gives `collection_conflict` to each of two different snapshot roots of one collection (CTX-CMP-1).
func composed(c *ops.Call, items []envelope.Item) {
	roots := snapshots(c, items)
	collections := map[string]map[string]struct{}{}
	for _, r := range roots {
		name := collectionOf(c, r.ref)
		if collections[name] == nil {
			collections[name] = map[string]struct{}{}
		}
		collections[name][r.ref] = struct{}{}
	}
	for _, r := range roots {
		if len(collections[collectionOf(c, r.ref)]) > 1 {
			items[r.position] = envelope.Refused([]string{"collection_conflict"}, r.ref)
		}
	}
}

// pins returns the pins of a snapshot root for each logical ID: the bound objects in its closure that
// have the logical ID, in ascending order (CTX-SKW-1).
func pins(c *ops.Call, snapshot string) map[string][]string {
	closure := c.Closure(snapshot)
	c.Preload(ops.Sorted(closure))
	bound := map[string]struct{}{}
	for ref := range closure {
		desc, _ := c.Descriptor(ref)
		if check.Kind(desc) != "binding-set" {
			continue
		}
		bindings, _ := desc.Get("bindings")
		for _, m := range bindings.Obj {
			bound[m.Val.Str] = struct{}{}
		}
		profiles, _ := desc.Get("runtime_profiles")
		for _, x := range profiles.Arr {
			bound[x.Str] = struct{}{}
		}
	}
	out := map[string][]string{}
	for _, ref := range ops.Sorted(bound) {
		if _, ok := closure[ref]; !ok {
			continue
		}
		desc, _ := c.Descriptor(ref)
		if id, has := desc.Get("logical_id"); has {
			out[id.Str] = append(out[id.Str], ref)
		}
	}
	return out
}

// skewed makes each snapshot root that has pins for a logical ID with skew `incompatible`, with one reason
// `binding_skew` for each such logical ID (CTX-SKW-2, CTX-SKW-4).
func skewed(c *ops.Call, items []envelope.Item) {
	roots := snapshots(c, items)
	different := map[string]struct{}{}
	for _, r := range roots {
		different[r.ref] = struct{}{}
	}
	if len(different) < 2 {
		return // one snapshot root has one pin set for each logical ID, so it has no skew (CTX-SKW-2)
	}
	all := map[string]map[string][]string{}
	for _, r := range roots {
		if _, ok := all[r.ref]; !ok {
			all[r.ref] = pins(c, r.ref)
		}
	}
	sets := map[string]map[string]struct{}{} // logical ID, then the different pin sets
	for _, p := range all {
		for id, refs := range p {
			if sets[id] == nil {
				sets[id] = map[string]struct{}{}
			}
			key := ""
			for _, ref := range refs {
				key += ref + " "
			}
			sets[id][key] = struct{}{}
		}
	}
	for _, r := range roots {
		var ids []string
		for id := range all[r.ref] {
			if len(sets[id]) > 1 {
				ids = append(ids, id)
			}
		}
		sort.Strings(ids)
		var reasons []envelope.Reason
		for _, id := range ids {
			reasons = append(reasons, envelope.Reason{Code: "binding_skew", Refs: all[r.ref][id]})
		}
		if len(reasons) > 0 {
			items[r.position] = envelope.Item{Status: "incompatible", Reasons: reasons}
		}
	}
}
