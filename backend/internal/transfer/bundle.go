package transfer

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"sort"

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/check"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/internal/budget"
	"github.com/mohanraj00/aavanam/backend/internal/filter"
	"github.com/mohanraj00/aavanam/backend/internal/read"
	"github.com/mohanraj00/aavanam/backend/internal/write"
)

const (
	bundleFormat   = "aavanam-bundle/v1"         // BUN-MAN-1
	redistribution = "aavanam/redistribution/v1" // BUN-RED-1
)

// declared has the redistribution values of BUN-RED-1.
var declared = map[string]bool{"redistributable": true, "no_redistribution": true, "unknown": true}

// isPermit checks the form of `permit`: a list of declared redistribution values (BUN-RED-4).
func isPermit(v jsontext.Value) bool {
	if v.Kind != jsontext.Array {
		return false
	}
	for _, x := range v.Arr {
		if x.Kind != jsontext.String || !declared[x.Str] {
			return false
		}
	}
	return true
}

// isValues checks the form of the values of a redistribution observation (BUN-RED-1).
func isValues(v jsontext.Value) bool {
	if v.Kind != jsontext.Object || len(v.Obj) != 2 || !v.Has("license") || !v.Has("redistribution") {
		return false
	}
	license, value := field(v, "license"), field(v, "redistribution")
	return (license.Kind == jsontext.Null || (license.Kind == jsontext.String && license.Str != "")) &&
		value.Kind == jsontext.String && declared[value.Str]
}

// redistributionOf returns the redistribution value and the license value of an object (BUN-RED-2). No
// value is inherited (BUN-RED-3).
func redistributionOf(desc jsontext.Value, ref string, statements []read.Record) (string, jsontext.Value) {
	if len(check.Payloads(desc)) == 0 {
		return "no_payload", jsontext.Value{}
	}
	var mine []jsontext.Value
	for _, s := range statements {
		for _, subject := range field(s.Desc, "subjects").Arr {
			if subject.Str == ref {
				mine = append(mine, field(s.Desc, "values"))
				break
			}
		}
	}
	for _, v := range mine {
		if !isValues(v) {
			return "invalid", jsontext.Value{}
		}
	}
	if len(mine) == 0 {
		return "undeclared", jsontext.Value{}
	}
	for _, v := range mine[1:] {
		if !canonEqual(field(v, "license"), field(mine[0], "license")) ||
			field(v, "redistribution").Str != field(mine[0], "redistribution").Str {
			return "conflict", jsontext.Value{}
		}
	}
	return field(mine[0], "redistribution").Str, field(mine[0], "license")
}

func canonEqual(a, b jsontext.Value) bool {
	return string(canon.Canonical(a)) == string(canon.Canonical(b))
}

// Export is the operation `export` (BUN-EXP-1, BUN-EXP-2, BUN-RED-1 to BUN-RED-7, BUN-FLT-1 to BUN-FLT-4).
// With the filter metadata profile and the option `with_filter_metadata`, the bundle also has one OverlaySet
// with the overlays that give the filter values of the matched units (FMD-EXP-1 to FMD-EXP-3).
func Export(c *ops.Call) envelope.Envelope {
	fields := []ops.Field{ops.Req("context", ops.IsStr), ops.Req("roots", ops.IsRefs), ops.Opt("permit", isPermit),
		ops.Opt("filter", filter.IsFilter), ops.Opt("base_context", ops.IsStr)} // BUN-DLT-1
	if c.Store.Profiles[kinds.FilterMetadataProfile] {
		fields = append(fields, ops.Opt("with_filter_metadata", ops.IsBool)) // FMD-EXP-1
	}
	c.Form("field_type", fields...)
	option, _ := c.Request.Get("with_filter_metadata")
	withMetadata := option.Kind == jsontext.Bool && option.Bool
	if _, hasFilter := c.Request.Get("filter"); withMetadata && !hasFilter {
		ops.Fail("field_count") // FMD-EXP-1: the option needs a filter
	}
	permitValue, hasPermit := c.Request.Get("permit")
	if hasPermit && ops.HasDuplicate(permitValue.Arr) {
		ops.Fail("field_count") // KND-SCH-5
	}
	permit := map[string]bool{}
	for _, p := range permitValue.Arr {
		permit[p.Str] = true
	}
	rc := c.Context()
	stop := func(status string, reasons []envelope.Reason) envelope.Envelope {
		return c.Envelope(status, reasons, nil).WithContext(rc.ID)
	}
	// BUN-DLT-1: the base roots are the roots of the base context and, for a layered context, its layer and
	// its indexes (IDX-LAY-5). The record of the context has them all.
	// The store checks the base context before the roots.
	var base []string
	baseContext, hasBase := c.Request.Get("base_context")
	var bc *ops.ReadContext
	if hasBase {
		bc = c.Open(baseContext.Str)
		seen := map[string]struct{}{}
		for _, r := range append(append(bc.View(), bc.Roots...), bc.Indexes...) {
			seen[r] = struct{}{}
		}
		base = ops.Sorted(seen)
	}
	rc.Check() // CTX-CHK-4: the two read contexts
	if hasBase {
		bc.Check()
	}
	requested := ops.Strings(field(c.Request, "roots"))
	var located []envelope.Reason
	for _, r := range requested {
		if code := rc.Locate(r); code != "" {
			located = append(located, envelope.R(code, r))
		}
	}
	if len(located) > 0 { // BUN-EXP-1
		return stop("not_found", located)
	}
	roots := requested
	flt, hasFilter := c.Request.Get("filter")
	if hasFilter { // BUN-FLT-1 to BUN-FLT-3: the roots of the bundle are the units that match
		// A candidate is a member of the context, so a replaced unit of a layered context is not a
		// candidate (LYR-EXP-2). In a read context with no layer, each object of the closure is a member.
		var units []string
		for _, r := range ops.Sorted(c.Closure(requested...)) {
			if c.Kind(r) == "knowledge-unit" && (rc.Layer == "" || rc.Has(r)) {
				units = append(units, r)
			}
		}
		outcomes := filter.Filtered(c, flt, units, rc.Members())
		first := len(envelope.Order)
		roots = nil
		for _, o := range outcomes {
			switch {
			case o.Failed.Code != "":
				first = min(first, slices.Index(envelope.Order, envelope.StatusOf(o.Failed.Code)))
			case o.Match:
				roots = append(roots, o.Ref)
			}
		}
		if first < len(envelope.Order) { // STS-ENV-3 rule 6
			status := envelope.Order[first]
			b := budget.Of(c.Ctx)
			var reasons []envelope.Reason
			for _, o := range outcomes {
				if o.Failed.Code != "" && envelope.StatusOf(o.Failed.Code) == status {
					o.Failed.CountReasons(b, o.Ref)
					reasons = o.Failed.AppendReasons(reasons, o.Ref)
				}
			}
			return stop(status, reasons)
		}
		if len(roots) == 0 {
			return stop("unresolved", []envelope.Reason{envelope.R("no_match", requested...)})
		}
		matched := map[string]bool{}
		for _, r := range roots {
			matched[r] = true
		}
		var inside []envelope.Reason
		for _, r := range ops.Sorted(c.Closure(roots...)) {
			if c.Kind(r) == "knowledge-unit" && !matched[r] {
				inside = append(inside, envelope.R("unmatched_dependency", r))
			}
		}
		if len(inside) > 0 { // BUN-FLT-2 rule 3: the closure of a match has a unit that does not match
			return stop("incompatible", inside)
		}
	}
	// REL-RMV-10, REL-RMV-13: no bundle of a closure with a removed object, or with an object that is not
	// in the context after a later `put` added it again.
	if outside := rc.Outside(roots...); len(outside) > 0 {
		return stop("not_found", outside)
	}
	closure := c.Closure(roots...)
	matchedRoots := roots
	made := map[string]jsontext.Value{} // FMD-EXP-2: the OverlaySet that the export makes, and does not write
	if withMetadata {
		ref, desc, members := metadataSet(c, flt, roots, rc.Members())
		made[ref] = desc
		// FMD-EXP-3 rule 2: the closure of M is M, its members and the closure of each subject. The only
		// reference of an overlay is its subject (BND-OVL-1), and each subject is a matched unit.
		for _, m := range members {
			closure[m] = struct{}{}
		}
		closure[ref] = struct{}{}
		roots = append(slices.Clone(roots), ref)
		sort.Strings(roots) // FMD-EXP-3 rule 1
	}
	objects := ops.Sorted(closure)
	var statements []read.Record
	for _, r := range read.Records(c, objects, "observation") {
		if field(r.Desc, "observation_type").Str == redistribution {
			statements = append(statements, r)
		}
	}
	type value struct {
		redistribution string
		license        jsontext.Value
	}
	values := make([]value, len(objects)) // BUN-RED-2
	descs := make([]jsontext.Value, len(objects))
	withheld := map[string]bool{}
	for n, r := range objects {
		descs[n], _ = c.Descriptor(r)
		if desc, ok := made[r]; ok {
			descs[n] = desc // FMD-EXP-3 rule 3: M has no payload, so its redistribution value is no_payload
		}
		values[n].redistribution, values[n].license = redistributionOf(descs[n], r, statements)
		// BUN-RED-4 and BUN-RED-5: the bytes of a withheld object
		if hasPermit && values[n].redistribution != "no_payload" && !permit[values[n].redistribution] {
			for _, p := range check.Payloads(descs[n]) {
				withheld[p.Digest] = true
			}
		}
	}
	// BUN-DLT-2: a delta bundle has the objects that are not in the base closure, and no bytes of a base
	// digest. With no base, `kept` has each object, and `named` has each digest of the byte closure.
	omitted, baseDigests := map[string]struct{}{}, map[string]bool{}
	if hasBase {
		omitted = c.Closure(base...)
		for r := range omitted {
			desc, _ := c.Descriptor(r)
			for _, p := range check.Payloads(desc) {
				baseDigests[p.Digest] = true
			}
		}
	}
	var kept []int
	named := map[string]bool{}
	for n, r := range objects {
		if _, isBase := omitted[r]; isBase {
			continue
		}
		kept = append(kept, n)
		for _, p := range check.Payloads(descs[n]) {
			named[p.Digest] = true
		}
		// BUN-DLT-2 rule 3: the check of an excerpt reads the bytes of its parent (BUN-EXC-3), also for a
		// parent of the base closure.
		if check.Kind(descs[n]) == "excerpt" {
			parent, _ := c.Descriptor(field(descs[n], "parent").Str)
			for _, p := range check.Payloads(parent) {
				named[p.Digest] = true
			}
		}
	}
	// BUN-IMP-12: only descriptors in this closure can withhold a shared digest.
	payloads := map[string][]byte{}
	for n, r := range objects {
		for _, p := range check.Payloads(descs[n]) {
			if withheld[p.Digest] || !named[p.Digest] {
				continue
			}
			if data, ok := c.Blob(p.Digest, r); ok {
				payloads[p.Digest] = data
			} else {
				withheld[p.Digest] = true // BUN-RED-7: each failed descriptor withholds the shared bytes
				delete(payloads, p.Digest)
			}
		}
	}
	texts := make([]jsontext.Value, len(kept))
	for i, n := range kept {
		texts[i] = jsontext.S(string(canon.Canonical(descs[n])))
	}
	digests := make([]string, 0, len(payloads))
	for digest := range payloads {
		if !baseDigests[digest] { // BUN-DLT-2 rule 2
			digests = append(digests, digest)
		}
	}
	sort.Strings(digests)
	encoded := make([]jsontext.Member, len(digests))
	for n, digest := range digests {
		encoded[n] = jsontext.M(digest, jsontext.S(ops.B64(payloads[digest])))
	}
	bundle := []jsontext.Member{jsontext.M("format", jsontext.S(bundleFormat)), jsontext.M("roots", jsontext.Strings(roots)),
		jsontext.M("descriptors", jsontext.A(texts)), jsontext.M("payloads", jsontext.O(encoded...))} // BUN-EXP-2
	list := make([]string, 0, len(withheld))
	for digest := range withheld {
		if named[digest] { // BUN-RED-5, BUN-DLT-2 rule 3
			list = append(list, digest)
		}
	}
	if len(list) > 0 {
		sort.Strings(list)
		bundle = append(bundle, jsontext.M("withheld", jsontext.Strings(list)))
	}
	if hasBase {
		bundle = append(bundle, jsontext.M("base", jsontext.Strings(base))) // BUN-DLT-2 rule 4
	}
	matched := map[string]bool{}
	if hasFilter {
		bundle = append(bundle, jsontext.M("filter", flt)) // BUN-FLT-4
		// FMD-EXP-3 rule 3: M and its members have matched false.
		for _, r := range matchedRoots {
			matched[r] = true
		}
	}
	items := make([]envelope.Item, len(kept))
	for i, n := range kept { // BUN-RED-6
		r, held := objects[n], false
		for _, p := range check.Payloads(descs[n]) {
			held = held || withheld[p.Digest]
		}
		fields := []jsontext.Member{jsontext.M("ref", jsontext.S(r)), jsontext.M("redistribution", jsontext.S(values[n].redistribution)),
			jsontext.M("license", values[n].license), jsontext.M("withheld", jsontext.B(held))}
		if hasFilter {
			fields = append(fields, jsontext.M("matched", jsontext.B(matched[r]))) // BUN-FLT-3
		}
		items[i] = envelope.OK(fields...)
	}
	e := c.Envelope("ok", nil, items).WithContext(rc.ID)
	e.Fields = append(e.Fields, jsontext.M("bundle", jsontext.O(bundle...)))
	return e
}

// metadataSet returns the OverlaySet M of FMD-EXP-2, its revision and its members. The members are the
// overlays of the read context about a matched unit with one or more filter keys in `values`. A filter has one
// or more keys (DSC-FLT-8), and each matched unit has a value for each key, so M has one or more members.
// Thus this descriptor is the normal form of M, and its revision is the revision that an import gives.
func metadataSet(c *ops.Call, flt jsontext.Value, matched, members []string) (string, jsontext.Value, []string) {
	keys := filter.Keys(flt)
	isMatched := map[string]bool{}
	for _, r := range matched {
		isMatched[r] = true
	}
	var overlays []string
	for _, ref := range members {
		desc, ok := c.Descriptor(ref)
		if !ok || check.Kind(desc) != "overlay" || !isMatched[field(desc, "subject").Str] {
			continue
		}
		values := field(desc, "values")
		if values.Kind != jsontext.Object {
			continue
		}
		if slices.ContainsFunc(keys, func(k string) bool { _, has := values.Get(k); return has }) {
			overlays = append(overlays, ref)
		}
	}
	sort.Strings(overlays)
	desc := jsontext.O(jsontext.M("descriptor_profile", jsontext.S(kinds.BaseProfile)), jsontext.M("kind", jsontext.S("overlay-set")),
		jsontext.M("members", jsontext.Strings(overlays)))
	return canon.Revision(desc), desc, overlays
}

// isManifest checks the fields that a bundle and the manifest of a raw bundle share (BUN-MAN-1, BUN-RAW-1,
// BUN-FLT-4, BUN-DLT-3). It does not check `payloads`. With `signed`, the store declares the signed bundle
// profile, so the field `statement` is permitted (SGN-STM-1).
func isManifest(b jsontext.Value, format string, signed bool) bool {
	if b.Kind != jsontext.Object {
		return false
	}
	for _, mem := range b.Obj {
		switch mem.Key {
		case "format", "roots", "descriptors", "payloads", "withheld", "filter", "base":
		case "statement":
			if !signed || !isStatement(mem.Val) {
				return false
			}
		default:
			return false
		}
	}
	for _, name := range []string{"format", "roots", "descriptors", "payloads"} {
		if !b.Has(name) {
			return false
		}
	}
	if name := field(b, "format"); name.Kind != jsontext.String || name.Str != format || !ops.IsRefs(field(b, "roots")) {
		return false
	}
	if flt, ok := b.Get("filter"); ok && !filter.IsFilter(flt) {
		return false
	}
	if base, ok := b.Get("base"); ok && !ops.IsRefs(base) {
		return false
	}
	if !ops.ListOf(ops.IsStr, true)(field(b, "descriptors")) {
		return false
	}
	if withheld, ok := b.Get("withheld"); ok && (!ops.IsRefs(withheld) || ops.HasDuplicate(withheld.Arr)) {
		return false
	}
	return true
}

// isBundle checks the form of a bundle (BUN-IMP-1, BUN-MAN-1).
func isBundle(b jsontext.Value, signed bool) bool {
	if !isManifest(b, bundleFormat, signed) {
		return false
	}
	payloads := field(b, "payloads")
	if payloads.Kind != jsontext.Object {
		return false
	}
	for _, mem := range payloads.Obj {
		if !jsontext.IsDigest(mem.Key) {
			return false
		}
	}
	for _, digest := range field(b, "withheld").Arr {
		if payloads.Has(digest.Str) {
			return false
		}
	}
	return true
}

// revisions returns the revision of each descriptor text: of its normal form, or of its JSON value if a
// check fails (BUN-IMP-2).
func revisions(texts []jsontext.Value, declared kinds.Profiles) map[string]bool {
	out := map[string]bool{}
	for _, text := range texts {
		value, formError := jsontext.ParseInner([]byte(text.Str), jsontext.Strict)
		if formError != nil {
			continue
		}
		if normal, refusal := check.NormalIn(value, declared); refusal == nil {
			out[canon.Revision(normal)] = true
		} else {
			out[canon.Revision(value)] = true
		}
	}
	return out
}

// Import is the operation `import` (BUN-IMP-1 to BUN-IMP-12, BUN-UPD-1 to BUN-UPD-6, BUN-DLT-4, BUN-RAW-4,
// BUN-RAW-5). For a store that declares the signed bundle profile, it has the checks of SGN-IMP-1 to SGN-IMP-5.
func Import(c *ops.Call) envelope.Envelope {
	signed := declaresSigned(c)
	batch := write.Batch{Data: map[string][]byte{}, Incomplete: true, Withheld: map[string]bool{}}
	var bundle jsontext.Value
	if c.Raw != nil {
		bundle, batch.Data = rawParts(c.Raw, signed) // BUN-RAW-4; then the import of its bundle (BUN-RAW-5)
	} else {
		var ok bool
		bundle, ok = c.Request.Get("bundle")
		if len(c.Request.Obj) != 1 || !ok || !isBundle(bundle, signed) {
			ops.Fail("field_type") // BUN-IMP-1, BUN-MAN-1
		}
		for _, mem := range field(bundle, "payloads").Obj {
			batch.Data[mem.Key] = ops.Unb64(mem.Val)
		}
	}
	if signed {
		statementChecks(c, bundle) // SGN-IMP-2: before the store reads a descriptor (SGN-IMP-3)
	}
	for _, digest := range field(bundle, "withheld").Arr { // BUN-IMP-9: the full set for BUN-IMP-11
		batch.Withheld[digest.Str] = true
	}
	texts := field(bundle, "descriptors").Arr
	checked := batch.Check(c, texts, true)
	present := revisions(texts, c.Store.Profiles) // a root with a failed check is present (BUN-IMP-2)
	var absent []envelope.Item
	roots := ops.Strings(field(bundle, "roots"))
	base, delta := bundle.Get("base")
	inStore := func(ref string) bool {
		_, ok := c.Descriptor(ref)
		return ok
	}
	for _, r := range roots {
		// BUN-DLT-4 rule 2: a root of a delta bundle can be an object in the store
		if !present[r] && !(delta && inStore(r)) {
			absent = append(absent, envelope.Refused([]string{"bundle_incomplete"}, r))
		}
	}
	for _, r := range ops.Strings(base) { // BUN-DLT-4 rule 1: the store has each base root
		if !inStore(r) {
			absent = append(absent, envelope.Refused([]string{"bundle_incomplete"}, r))
		}
	}
	if statement, has := bundle.Get("statement"); has && len(absent) == 0 && passed(checked) {
		signedContent(statement, checked, batch.Data) // SGN-IMP-4: after the checks of BUN-IMP-2
	}
	if c.Store.Role == ops.Device { // DEV-UPD-1, DEV-UPD-2: the record is in the update of the import
		session := c.S
		statement, _ := bundle.Get("statement")
		c.S = entryOf(recorded{Session: session, roots: roots}, statement)
		defer func() { c.S = session }()
	}
	out := batch.Commit(c, checked, absent)
	if out.Status != "ok" { // BUN-IMP-4
		return c.Envelope(out.Status, out.Reasons, nil)
	}
	return c.Envelope("ok", nil, out.Items)
}

// passed tells if each descriptor of a batch passed its checks.
func passed(checked []write.Checked) bool {
	for _, x := range checked {
		if x.Refused != nil {
			return false
		}
	}
	return true
}

// recorded is the session of an import on a device store. Its update adds the record of the import and the
// pairs of the requirement record after the content, in the same transaction (DEV-UPD-1, DEV-UPD-2,
// SGN-SET-5, SGN-DEV-4). The records are not content of the store. An update that fails stops with a panic
// before the records, so the store adds no record and does not change (BUN-IMP-4, BUN-UPD-6).
type recorded struct {
	ops.Session
	roots     []string
	statement string   // the statement digest of the statement of the bundle (SGN-SET-5), or none
	entry     []string // the roots of the statement, each one time in ascending order
	required  []string // the `requires` of the statement, each one time in ascending order, or none
}

// entryOf adds the entry of a statement with `requires` to the record of an import (SGN-SET-5): the
// statement digest, then the roots and the required roots of the statement, each one time in ascending order.
// Thus the update writes one value for each different root and required root, and not one for each pair.
func entryOf(r recorded, statement jsontext.Value) recorded {
	required, has := statement.Get("requires")
	if !has {
		return r
	}
	roots, _ := statement.Get("roots")
	sum := sha256.Sum256(signedBytes(statement))
	r.statement, r.entry, r.required = "sha256:"+hex.EncodeToString(sum[:]), unique(ops.Strings(roots)), unique(ops.Strings(required))
	return r
}

// unique returns the values of a list, each one time, in ascending order (SGN-SET-5).
func unique(list []string) []string {
	out := slices.Clone(list)
	slices.Sort(out)
	return slices.Compact(out)
}

func (s recorded) Update(fn func(tx ops.Tx)) {
	s.Session.Update(func(tx ops.Tx) {
		fn(tx)
		if log, ok := tx.(ops.ImportLog); ok {
			log.PutImport(s.roots)
		}
		if len(s.required) > 0 {
			record, ok := tx.(ops.RequirementWriter)
			if !ok {
				ops.Raise(errNoRequirements)
			}
			record.PutRequired(s.statement, s.entry, s.required) // the roots of the statement are the roots of the bundle (SGN-STM-2)
		}
	})
}
