package filter

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// ending is a context that is past its deadline from one of its checks.
type ending struct {
	context.Context
	last, checks int
}

func (e *ending) Err() error {
	if e.checks++; e.checks >= e.last {
		return context.DeadlineExceeded
	}
	return nil
}

// overlays is a session with the descriptors of some overlays.
type overlays struct {
	ops.Session
	texts map[string]string
}

func (o overlays) Object(ref string) (string, []byte, bool) {
	text, ok := o.texts[ref]
	return "overlay", []byte(text), ok
}

func callWith(ctx context.Context, texts map[string]string) *ops.Call {
	return &ops.Call{Ctx: ctx, Store: ops.New(ops.Writer, nil, ops.NewRegistry()), S: overlays{texts: texts}}
}

func parsed(t *testing.T, text string) jsontext.Value {
	t.Helper()
	value, err := jsontext.Parse([]byte(text), jsontext.Strict)
	if err != nil {
		t.Fatal(err)
	}
	if !IsFilter(value) {
		t.Fatalf("%.100s is not a filter", text)
	}
	return value
}

// The filter makes the canonical forms of the request one time, not one time for each candidate. Each request has a
// value of 256 KiB or more, so the forms for 100 candidates need 25 MiB or more. The forms for one use need much less
// than 8 MiB.
func TestRequestFormsAreMadeOneTime(t *testing.T) {
	const candidates = 100
	texts := map[string]string{}
	var refs, members []string
	for n := range candidates {
		ref := fmt.Sprintf("unit-%d", n)
		text := `{"kind":"overlay","subject":"` + ref + `","origin":"o","values":{"tag":"red"}}`
		refs, members = append(refs, ref), append(members, jsontext.Digest([]byte(text)))
		texts[jsontext.Digest([]byte(text))] = text
	}
	long := strings.Repeat("x", 256<<10)
	list := `"blue"` + strings.Repeat(`,"blue and green"`, 16<<10)
	for name, filter := range map[string]string{
		"equals":                       `{"equals":{"tag":"` + long + `"}}`,
		"contains_any, one long value": `{"contains_any":{"tag":["` + long + `"]}}`,
		"contains_any, many values":    `{"contains_any":{"tag":[` + list + `]}}`,
	} {
		call, value := callWith(context.Background(), texts), parsed(t, filter)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		out := Filtered(call, value, refs, members)
		runtime.ReadMemStats(&after)
		if len(out) != candidates || out[0].Match || out[0].Failed.Code != "" {
			t.Errorf("%s: %d outcomes, the first is %v", name, len(out), out[0])
		}
		if size := after.TotalAlloc - before.TotalAlloc; size >= 8<<20 {
			t.Errorf("%s: %d bytes of memory for %d candidates", name, size, candidates)
		}
	}
}

// The filter stops at the end of the context, before the next candidate. It has no overlays to read here, so each
// check is a check of the filter step.
func TestFilterStopsAtTheDeadline(t *testing.T) {
	ctx := &ending{Context: context.Background(), last: 3}
	var fault any
	func() {
		defer func() { fault = recover() }()
		Filtered(callWith(ctx, nil), parsed(t, `{"equals":{"tag":"red"}}`), []string{"a", "b", "c", "d", "e"}, nil)
	}()
	if f, ok := fault.(*ops.Fault); !ok || !errors.Is(f.Err, context.DeadlineExceeded) || ctx.checks != 3 {
		t.Errorf("%d checks, then %v", ctx.checks, fault)
	}
}

// The outcomes of one filter for different values of one unit (DSC-FLT-9, DSC-FLT-10, BND-OVL-3). `first` and
// `second` are the members of two overlays of the unit. The first position of a name in `precedence` counts.
func TestOutcomes(t *testing.T) {
	for _, c := range []struct{ filter, first, second, want string }{
		{`{"equals":{"tag":[1,{"a":2}]}}`, `"values":{"tag":[1.0,{"a":2}]}`, "", "match"},
		{`{"equals":{"tag":"red","size":2}}`, `"values":{"tag":"red","size":3}`, "", "no match"},
		{`{"equals":{"tag":"red","size":2}}`, `"values":{"tag":"red"}`, `"values":{"size":2}`, "match"},
		{`{"equals":{"tag":"red","size":2}}`, `"values":{"other":1}`, "", "no_metadata,no_metadata"},
		{`{"equals":{"tag":"red"}}`, `"values":{"tag":null}`, "", "missing_value"},
		{`{"contains_any":{"tag":["red",2]}}`, `"values":{"tag":["blue",2]}`, "", "match"},
		{`{"contains_any":{"tag":[["red"]]}}`, `"values":{"tag":["red"]}`, "", "match"},
		{`{"contains_any":{"tag":["red",2]}}`, `"values":{"tag":[]}`, "", "no match"},
		{`{"contains_any":{"tag":["red",2]}}`, `"values":{"tag":3}`, "", "no match"},
		{`{"contains_any":{"tag":["red",2]}}`, `"values":{"tag":true}`, "", "value_type"},
		{`{"equals":{"tag":"red"}}`, `"values":{"tag":"red"}`, `"values":{"tag":"blue"}`, "overlay_conflict"},
		{`{"equals":{"tag":"red"},"precedence":["a","b","a"]}`, `"precedence":"a","values":{"tag":"red"}`, `"precedence":"b","values":{"tag":"blue"}`, "match"},
		{`{"equals":{"tag":"red"},"precedence":["b","a"]}`, `"precedence":"a","values":{"tag":"red"}`, `"precedence":"b","values":{"tag":"blue"}`, "no match"},
		{`{"equals":{"tag":"red"},"precedence":["a"]}`, `"precedence":"a","values":{"tag":"red"}`, `"values":{"tag":"blue"}`, "match"},
		{`{"equals":{"tag":"red"},"precedence":["c"]}`, `"precedence":"a","values":{"tag":"red"}`, `"values":{"tag":"blue"}`, "overlay_conflict"},
		{`{"ranges":[{"lower":"from","upper":"to","type":"decimal","match":"contains","value":"5"}]}`, `"values":{"from":"1","to":{"no_bound":true}}`, "", "match"},
		{`{"ranges":[{"lower":"from","upper":"to","type":"decimal","match":"contains","value":"5"}]}`, `"values":{"from":1,"to":2}`, "", "value_type,value_type"},
	} {
		texts := map[string]string{}
		var members []string
		for _, body := range []string{c.first, c.second} {
			if body != "" {
				text := `{"kind":"overlay","subject":"unit","origin":"o",` + body + `}`
				ref := jsontext.Digest([]byte(text))
				members = append(members, ref)
				texts[ref] = text
			}
		}
		out := Filtered(callWith(context.Background(), texts), parsed(t, c.filter), []string{"unit"}, members)
		got := map[bool]string{true: "match", false: "no match"}[out[0].Match]
		if out[0].Failed.Code != "" {
			var codes []string
			for _, r := range out[0].Failed.Item(out[0].Ref).Reasons {
				codes = append(codes, r.Code)
			}
			got = strings.Join(codes, ",")
		}
		if len(out) != 1 || out[0].Ref != "unit" || got != c.want {
			t.Errorf("%s with %s and %s: %s, not %s", c.filter, c.first, c.second, got, c.want)
		}
	}
}
