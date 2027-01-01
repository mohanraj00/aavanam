// Package filter checks declared metadata and matches typed ranges.
package filter

import (
	"bytes"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"sync"

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/check"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/internal/budget"
)

var (
	decimalForm = regexp.MustCompile(`\A-?(0|[1-9][0-9]*)(\.[0-9]+)?\z`)
	dayForm     = regexp.MustCompile(`\A([0-9]{4})-([0-9]{2})-([0-9]{2})\z`)
)

// typedValue is a value in the order of its declared type: a decimal by its exact numeric value
// (DAT-DEC-2), or a date in calendar order (DAT-DAY-2). A range bound can also be the no-bound value
// (DAT-LIM-1). Then side is -1 for a lower bound, which is less than each value, and 1 for an upper
// bound, which is more than each value (DAT-LIM-4).
type typedValue struct {
	dec  *big.Rat
	day  int
	side int
}

func (a typedValue) cmp(b typedValue) int {
	if a.side != 0 || b.side != 0 {
		switch {
		case a.side < b.side:
			return -1
		case a.side > b.side:
			return 1
		}
		return 0
	}
	if a.dec != nil {
		return a.dec.Cmp(b.dec)
	}
	switch {
	case a.day < b.day:
		return -1
	case a.day > b.day:
		return 1
	}
	return 0
}

func daysIn(year, month int) int {
	switch month {
	case 4, 6, 9, 11:
		return 30
	case 2:
		if year%4 == 0 && (year%100 != 0 || year%400 == 0) {
			return 29
		}
		return 28
	}
	return 31
}

// typed returns a value in the order of its declared type, or false if it is not a value of the type
// (DAT-DEC-1, DAT-DAY-1).
func typed(kind string, v jsontext.Value) (typedValue, bool) {
	if v.Kind != jsontext.String {
		return typedValue{}, false
	}
	if kind == "decimal" {
		if len(v.Str) > 64 || !decimalForm.MatchString(v.Str) {
			return typedValue{}, false
		}
		r, ok := new(big.Rat).SetString(v.Str)
		return typedValue{dec: r}, ok
	}
	found := dayForm.FindStringSubmatch(v.Str)
	if found == nil {
		return typedValue{}, false
	}
	year, _ := strconv.Atoi(found[1])
	month, _ := strconv.Atoi(found[2])
	day, _ := strconv.Atoi(found[3])
	if year < 1 || month < 1 || month > 12 || day < 1 || day > daysIn(year, month) {
		return typedValue{}, false
	}
	return typedValue{day: year*10000 + month*100 + day}, true
}

// isNoBound reports if v is the no-bound value of DAT-LIM-1: an object with the one member
// `no_bound` and the JSON value true.
func isNoBound(v jsontext.Value) bool {
	return v.Kind == jsontext.Object && len(v.Obj) == 1 && v.Obj[0].Key == "no_bound" &&
		v.Obj[0].Val.Kind == jsontext.Bool && v.Obj[0].Val.Bool
}

// bound returns the lower or the upper bound of a range, or false if it is not the no-bound value and
// not a value of the declared type (DAT-RNG-7).
func bound(kind, name string, v jsontext.Value) (typedValue, bool) {
	if isNoBound(v) {
		if name == "lower" {
			return typedValue{side: -1}, true
		}
		return typedValue{side: 1}, true
	}
	return typed(kind, v)
}

// valueFields returns the value fields of a range clause with a match (DAT-RNG-1).
func valueFields(match jsontext.Value) []string {
	if match.Kind != jsontext.String {
		return nil
	}
	switch match.Str {
	case "contains":
		return []string{"value"}
	case "overlaps":
		return []string{"start", "end"}
	}
	return nil
}

// IsRangeClause checks the form of a range clause (DAT-RNG-1).
func IsRangeClause(clause jsontext.Value) bool {
	kind := field(clause, "type")
	if clause.Kind != jsontext.Object || kind.Kind != jsontext.String || (kind.Str != "decimal" && kind.Str != "date") {
		return false
	}
	values := valueFields(field(clause, "match"))
	if values == nil || len(clause.Obj) != 4+len(values) {
		return false
	}
	for _, name := range append([]string{"lower", "upper", "type", "match"}, values...) {
		if !clause.Has(name) {
			return false
		}
	}
	if field(clause, "lower").Kind != jsontext.String || field(clause, "upper").Kind != jsontext.String {
		return false
	}
	for _, name := range values {
		if _, ok := typed(kind.Str, field(clause, name)); !ok {
			return false
		}
	}
	return true
}

// RangeClause is a clause of the form of IsRangeClause with the values of the request in the order of its type. A clause
// can have many candidates, so the work on these values occurs one time.
type RangeClause struct {
	Lower, Upper string // the name of each bound
	kind         string
	contains     bool
	start, end   typedValue // the value of a `contains` clause is the start
}

// PrepareRanges returns the clauses of a list for Bounds and Matches.
func PrepareRanges(clauses []jsontext.Value) []RangeClause {
	out := make([]RangeClause, 0, len(clauses))
	for _, clause := range clauses {
		r := RangeClause{Lower: str(clause, "lower"), Upper: str(clause, "upper"), kind: str(clause, "type"),
			contains: str(clause, "match") == "contains"}
		if r.contains {
			r.start, _ = typed(r.kind, field(clause, "value"))
		} else {
			r.start, _ = typed(r.kind, field(clause, "start"))
			r.end, _ = typed(r.kind, field(clause, "end"))
		}
		out = append(out, r)
	}
	return out
}

// Bounds returns the two bounds of a candidate, and for each one if it is a bound of the type (DAT-RNG-7).
func (r RangeClause) Bounds(lower, upper jsontext.Value) (low, high typedValue, lowOK, highOK bool) {
	low, lowOK = bound(r.kind, "lower", lower)
	high, highOK = bound(r.kind, "upper", upper)
	return low, high, lowOK, highOK
}

// Matches applies the half-open match of DAT-RNG-2 and DAT-RNG-3. An empty range or interval gives
// false (DAT-RNG-4). A no-bound side compares by DAT-LIM-4, so a range with one is not empty.
func (r RangeClause) Matches(lower, upper typedValue) bool {
	if r.contains {
		return lower.cmp(r.start) <= 0 && r.start.cmp(upper) < 0
	}
	if r.start.cmp(lower) > 0 {
		lower = r.start
	}
	if r.end.cmp(upper) < 0 {
		upper = r.end
	}
	return lower.cmp(upper) < 0
}

// IsFilter checks the form of a filter (DSC-FLT-8).
func IsFilter(v jsontext.Value) bool {
	if v.Kind != jsontext.Object || (!v.Has("equals") && !v.Has("ranges") && !v.Has("contains_any")) {
		return false
	}
	for _, mem := range v.Obj {
		if mem.Key != "equals" && mem.Key != "ranges" && mem.Key != "contains_any" && mem.Key != "precedence" {
			return false
		}
	}
	if equals, ok := v.Get("equals"); ok {
		if equals.Kind != jsontext.Object || len(equals.Obj) == 0 || !jsontext.IsIJSON(equals) {
			return false
		}
		for _, mem := range equals.Obj {
			if mem.Val.Kind == jsontext.Null {
				return false
			}
		}
	}
	if ranges, ok := v.Get("ranges"); ok && !ops.ListOf(IsRangeClause, false)(ranges) {
		return false
	}
	if members, ok := v.Get("contains_any"); ok {
		if members.Kind != jsontext.Object || len(members.Obj) == 0 || !jsontext.IsIJSON(members) {
			return false
		}
		isRequestList := ops.ListOf(func(v jsontext.Value) bool { return v.Kind != jsontext.Null }, false)
		for _, mem := range members.Obj {
			if !isRequestList(mem.Val) {
				return false
			}
		}
	}
	if precedence, ok := v.Get("precedence"); ok && !ops.ListOf(ops.IsStr, true)(precedence) {
		return false
	}
	return true
}

// containsAnyMatches compares the applied value and its immediate list entries with the canonical forms of the
// request (DSC-FLT-10, DAT-TBL-2).
func containsAnyMatches(applied jsontext.Value, forms map[string]struct{}) bool {
	for _, entry := range applied.Arr {
		if _, ok := forms[string(canon.Canonical(entry))]; ok {
			return true
		}
	}
	_, ok := forms[string(canon.Canonical(applied))]
	return ok
}

// tiersOf returns a function that gives the first position of each name of `precedence`. It makes the map at the
// first use, because only overlays with different values need it.
func tiersOf(precedence jsontext.Value) func() map[string]int {
	return sync.OnceValue(func() map[string]int {
		tiers := make(map[string]int, len(precedence.Arr))
		for n, x := range precedence.Arr {
			if _, has := tiers[x.Str]; !has && x.Kind == jsontext.String {
				tiers[x.Str] = n
			}
		}
		return tiers
	})
}

// overlayValue applies BND-OVL-3 to the overlays that have the key. False is `overlay_conflict`.
func overlayValue(candidates []jsontext.Value, key string, tiers func() map[string]int) (jsontext.Value, bool) {
	valueOf := func(o jsontext.Value) jsontext.Value { return field(field(o, "values"), key) }
	distinct := func(list []jsontext.Value) int {
		seen := map[string]struct{}{}
		for _, o := range list {
			seen[string(canon.Canonical(valueOf(o)))] = struct{}{}
		}
		return len(seen)
	}
	if distinct(candidates) == 1 {
		return valueOf(candidates[0]), true
	}
	const noTier = math.MaxInt // after each name of the list
	tier := func(o jsontext.Value) int {
		if p, ok := o.Get("precedence"); ok {
			if n, has := tiers()[p.Str]; has {
				return n
			}
		}
		return noTier
	}
	least := noTier
	for _, o := range candidates {
		if t := tier(o); t < least {
			least = t
		}
	}
	var kept []jsontext.Value
	for _, o := range candidates {
		if tier(o) == least {
			kept = append(kept, o)
		}
	}
	if distinct(kept) == 1 {
		return valueOf(kept[0]), true
	}
	return jsontext.Value{}, false
}

// Overlays returns the overlays of the read context with an object as their `values`, for each subject.
// Only the overlays of the read context give a value.
func Overlays(c *ops.Call, members []string) map[string][]jsontext.Value {
	about := map[string][]jsontext.Value{}
	for _, ref := range members {
		checkContext(c)
		desc, ok := c.Descriptor(ref)
		if ok && check.Kind(desc) == "overlay" && field(desc, "values").Kind == jsontext.Object {
			subject := str(desc, "subject")
			about[subject] = append(about[subject], desc)
		}
	}
	return about
}

// OverlaysOf returns the overlays of Overlays for the subjects of a list only. It reads only the overlays that
// refer to one of these subjects, not each member of the read context.
func OverlaysOf(c *ops.Call, rc *ops.ReadContext, subjects []string) map[string][]jsontext.Value {
	var refs []string
	for _, sources := range rc.SourcesOf("overlay", subjects) { // the only reference of an overlay is its subject (BND-OVL-1)
		refs = append(refs, sources...)
	}
	c.Preload(refs)
	return Overlays(c, refs)
}

// Failure records the one code and the number of reasons of a failed check (DSC-FLT-9).
// The zero value means that the check passed.
type Failure struct {
	Code  string
	Count int
}

// CountReasons counts the repeated reasons before AppendReasons makes them.
func (f Failure) CountReasons(b *budget.Budget, ref string) {
	b.RepeatedReasons(f.Code, ref, f.Count)
}

// CountItem counts the item before Item makes it. Escapes only increase the length of the reference.
func (f Failure) CountItem(b *budget.Budget, ref string) {
	if b == nil {
		return
	}
	b.Add(int64(len(`{"reasons":[],"status":""}`)+len(envelope.StatusOf(f.Code))), 1)
	f.CountReasons(b, ref)
}

// CheckPage counts the failed items of a page that the result keeps (NET-LIM-4).
// A zero Failure identifies an ok item. The callers have already handled STS-ENV-3 rule 3.
func CheckPage(b *budget.Budget, count int, bounded bool, at func(int) (Failure, string)) {
	if b == nil {
		return
	}
	copyReasons := !bounded
	first := len(envelope.Order)
	for n := range count {
		failure, ref := at(n)
		if failure.Code == "" {
			copyReasons = false
			continue
		}
		failure.CountItem(b, ref)
		first = min(first, slices.Index(envelope.Order, envelope.StatusOf(failure.Code)))
	}
	if copyReasons && first < len(envelope.Order) { // STS-ENV-3 rule 6: only the first status is repeated
		for n := range count {
			failure, ref := at(n)
			if envelope.StatusOf(failure.Code) == envelope.Order[first] {
				failure.CountReasons(b, ref)
			}
		}
	}
}

// AppendReasons adds the reasons of a failed check. Each reason names the same object (DSC-FLT-9).
func (f Failure) AppendReasons(reasons []envelope.Reason, ref string) []envelope.Reason {
	reasons = slices.Grow(reasons, f.Count)
	reason := envelope.R(f.Code, ref)
	for range f.Count {
		reasons = append(reasons, reason)
	}
	return reasons
}

// Item returns the item of a failed check.
func (f Failure) Item(ref string) envelope.Item {
	return envelope.Item{Status: envelope.StatusOf(f.Code), Reasons: f.AppendReasons(nil, ref)}
}

// Metadata applies BND-OVL-3 to each key. It returns the values, or a failed check:
// `no_metadata`, then `overlay_conflict`, with one reason for each affected key.
func Metadata(about []jsontext.Value, keys []string, precedence jsontext.Value) ([]jsontext.Member, Failure) {
	return metadata(about, keys, tiersOf(precedence))
}

func metadata(about []jsontext.Value, keys []string, tiers func() map[string]int) ([]jsontext.Member, Failure) {
	hasKey := func(o jsontext.Value, key string) bool { return field(o, "values").Has(key) }
	absent := 0
	for _, key := range keys {
		if !slices.ContainsFunc(about, func(o jsontext.Value) bool { return hasKey(o, key) }) {
			absent++
		}
	}
	if absent > 0 {
		return nil, Failure{"no_metadata", absent}
	}
	values := make([]jsontext.Member, len(keys))
	var candidates []jsontext.Value
	conflicts := 0
	for i, key := range keys {
		candidates = candidates[:0]
		for _, o := range about {
			if hasKey(o, key) {
				candidates = append(candidates, o)
			}
		}
		value, ok := overlayValue(candidates, key, tiers)
		if !ok {
			conflicts++
		}
		values[i] = jsontext.M(key, value)
	}
	if conflicts > 0 {
		return nil, Failure{"overlay_conflict", conflicts}
	}
	return values, Failure{}
}

// Outcome is the outcome of a filter for one reference: a match, no match, or a failed check.
type Outcome struct {
	Ref    string
	Match  bool
	Failed Failure
}

// Keys returns the metadata keys that a filter reads, in the order of the filter: the keys of `equals`
// and of `contains_any`, then the `lower` and the `upper` of each range (DSC-FLT-2, FMD-EXP-2).
func Keys(filter jsontext.Value) []string {
	var keys []string
	seen := map[string]bool{}
	add := func(key string) {
		if !seen[key] {
			seen[key] = true
			keys = append(keys, key)
		}
	}
	for _, mem := range field(filter, "equals").Obj {
		add(mem.Key)
	}
	for _, mem := range field(filter, "contains_any").Obj {
		add(mem.Key)
	}
	for _, clause := range field(filter, "ranges").Arr {
		add(str(clause, "lower"))
		add(str(clause, "upper"))
	}
	return keys
}

// checkContext stops the call with a storage fault if its context is cancelled or past its deadline.
func checkContext(c *ops.Call) {
	if err := c.Ctx.Err(); err != nil {
		ops.Raise(err)
	}
}

// Prepared is a filter with the forms of its values. A large filter can have many candidates, so the work on the
// values of the request occurs one time, not one time for each candidate.
type Prepared struct {
	keys        []string       // the result of Keys
	position    map[string]int // the position of each key in keys
	equals      []equalsClause
	containsAny []containsAnyClause
	ranges      []RangeClause
	tiers       func() map[string]int
}

type equalsClause struct {
	key  string
	form []byte // the canonical form of the value
}

type containsAnyClause struct {
	key   string
	forms map[string]struct{} // the canonical form of each value of the list
	kinds map[jsontext.Kind]bool
}

// Prepare returns a filter of the form of IsFilter for Applied.
func Prepare(filter jsontext.Value) *Prepared {
	p := &Prepared{keys: Keys(filter), position: map[string]int{}, ranges: PrepareRanges(field(filter, "ranges").Arr), tiers: tiersOf(field(filter, "precedence"))}
	for n, key := range p.keys {
		p.position[key] = n
	}
	for _, mem := range field(filter, "equals").Obj {
		p.equals = append(p.equals, equalsClause{mem.Key, canon.Canonical(mem.Val)})
	}
	for _, mem := range field(filter, "contains_any").Obj {
		clause := containsAnyClause{mem.Key, make(map[string]struct{}, len(mem.Val.Arr)), map[jsontext.Kind]bool{}}
		for _, value := range mem.Val.Arr {
			clause.forms[string(canon.Canonical(value))] = struct{}{}
			clause.kinds[value.Kind] = true
		}
		p.containsAny = append(p.containsAny, clause)
	}
	return p
}

// Filtered checks and matches each reference with the overlays of the read context
// (DSC-FLT-2, DSC-FLT-9, DSC-FLT-10).
func Filtered(c *ops.Call, filter jsontext.Value, refs, members []string) []Outcome {
	return Prepare(filter).Applied(c, refs, Overlays(c, members))
}

// Applied is Filtered with the overlays of each reference, for example from OverlaysOf. At the end of the context, it
// stops the call.
func (p *Prepared) Applied(c *ops.Call, refs []string, about map[string][]jsontext.Value) []Outcome {
	out := make([]Outcome, 0, len(refs))
	bounds := make([][2]typedValue, len(p.ranges)) // of the present candidate
	for _, ref := range refs {
		checkContext(c)
		values, failed := metadata(about[ref], p.keys, p.tiers)
		if failed.Code != "" {
			out = append(out, Outcome{Ref: ref, Failed: failed})
			continue
		}
		valueOf := func(key string) jsontext.Value { return values[p.position[key]].Val }
		missing := 0
		for _, mem := range values {
			if mem.Val.Kind == jsontext.Null {
				missing++
			}
		}
		if missing > 0 { // DAT-MIS-3
			out = append(out, Outcome{Ref: ref, Failed: Failure{"missing_value", missing}})
			continue
		}
		wrong := 0
		for n, clause := range p.ranges {
			low, high, lowOK, highOK := clause.Bounds(valueOf(clause.Lower), valueOf(clause.Upper))
			bounds[n] = [2]typedValue{low, high}
			for _, ok := range []bool{lowOK, highOK} {
				if !ok {
					wrong++
				}
			}
		}
		for _, clause := range p.containsAny {
			if kind := valueOf(clause.key).Kind; kind != jsontext.Array && !clause.kinds[kind] {
				wrong++
			}
		}
		if wrong > 0 { // DSC-FLT-9
			out = append(out, Outcome{Ref: ref, Failed: Failure{"value_type", wrong}})
			continue
		}
		match := true
		for _, clause := range p.equals {
			match = match && bytes.Equal(canon.Canonical(valueOf(clause.key)), clause.form)
		}
		for _, clause := range p.containsAny {
			match = match && containsAnyMatches(valueOf(clause.key), clause.forms)
		}
		for n, clause := range p.ranges {
			match = match && clause.Matches(bounds[n][0], bounds[n][1])
		}
		out = append(out, Outcome{Ref: ref, Match: match})
	}
	return out
}

func field(v jsontext.Value, name string) jsontext.Value {
	out, _ := v.Get(name)
	return out
}

func str(v jsontext.Value, name string) string { return field(v, name).Str }
