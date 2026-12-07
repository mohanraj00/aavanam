package read

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/check"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/internal/write"
)

// ending is a context that is past its deadline from one of its checks. Thus a test needs no clock. The storage in
// memory does not check the context, so each check is a check of the operation.
type ending struct {
	context.Context
	last   int // the number of the first check that fails
	checks int
}

func (e *ending) Err() error {
	if e.checks++; e.checks >= e.last {
		return context.DeadlineExceeded
	}
	return nil
}

// faultOf returns the error of the storage fault that stops fn, or nil.
func faultOf(fn func()) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = p.(*ops.Fault).Err
		}
	}()
	fn()
	return nil
}

// The scan of the scores checks its context one time for each MiB of `vectors`, before the first item of that part.
// A record has 32 bytes and one byte for each dimension (IDX-VEC-3). Thus a part has 1048576/33 = 31775 items of 1
// dimension, 1048576/800 = 1310 items of 768 dimensions, and 1048576/4128 = 254 items of 4096 dimensions.
func TestScanStopsAtTheDeadline(t *testing.T) {
	for _, c := range []struct{ dimensions, part int }{{1, 31775}, {768, 1310}, {4096, 254}} {
		count := 2*c.part + 1
		units := make([]jsontext.Value, count)
		for n := range units {
			units[n] = jsontext.S("sha256:" + strings.Repeat("00", 32))
		}
		data := make([]byte, count*(32+c.dimensions))
		for _, stop := range []struct{ check, scored int }{{1, 0}, {2, c.part}, {3, 2 * c.part}, {4, count}} {
			ctx := &ending{Context: context.Background(), last: stop.check}
			s := &search{c: &ops.Call{Ctx: ctx}, units: units, dimensions: c.dimensions}
			scored, form := 0, false
			fault := faultOf(func() { form = s.scan(data, make([]int32, c.dimensions), func(_, _ int32) { scored++ }) })
			complete := stop.scored == count
			if scored != stop.scored || form != complete || errors.Is(fault, context.DeadlineExceeded) == complete {
				t.Errorf("%d dimensions, a stop at check %d: %d items, not %d, form %t, fault %v", c.dimensions, stop.check,
					scored, stop.scored, form, fault)
			}
		}
	}
}

// The sort of the candidates also checks its context. A sort of n items makes n-1 comparisons or more, so a sort of
// 65537 items has one check or more.
func TestSortStopsAtTheDeadline(t *testing.T) {
	list := make([]scored, 1<<16+1)
	for n := range list {
		list[n].id = fmt.Sprintf("unit-%05d", len(list)-n)
	}
	s := &search{c: &ops.Call{Ctx: &ending{Context: context.Background(), last: 1}}}
	if err := faultOf(func() { s.sort(slices.Clone(list)) }); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a sort past the deadline: %v", err)
	}
	s.c.Ctx = context.Background()
	if s.sort(list); list[0].id != "unit-00001" || list[1<<16].id != "unit-65537" {
		t.Errorf("a sort before the deadline: %s to %s", list[0].id, list[1<<16].id)
	}
}

// counting is a storage that counts the reads of one payload.
type counting struct {
	ops.Storage
	digest string
	reads  *int
}

type countingSession struct {
	ops.Session
	counting
}

func (c counting) Session(ctx context.Context) ops.Session {
	return countingSession{c.Storage.Session(ctx), c}
}

func (c countingSession) Blob(digest string) ([]byte, bool) {
	if digest == c.digest {
		*c.reads++
	}
	return c.Session.Blob(digest)
}

// A search that is past its deadline gives `deadline_exceeded` and no items, at each of its checks (NET-LIM-2). It
// does no check after the stop. The next search gives the complete result. For the supplied vectors, it uses the
// bytes that the first search loaded: a stop does not remove them from the cache, and it does not change them.
func TestSearchStopsAtTheDeadline(t *testing.T) {
	const base = `"descriptor_profile":"aavanam/base/v1"`
	revision := func(desc string) string {
		value, err := jsontext.Parse([]byte(desc), jsontext.Strict)
		if err != nil {
			t.Fatal(err)
		}
		normal, refusal := check.Normal(value)
		if refusal != nil {
			t.Fatal(refusal)
		}
		return canon.Revision(normal)
	}
	for _, c := range []struct {
		method string
		count  int // the number of units
		checks int // the least number of checks of one search
		want   string
	}{
		// Three parts of 254 items, the sort of the scores (2), 64 candidates and the items. The score of unit n is n/8, so the
		// units 592 to 599 have the highest score, 74. The order in one score is the logical ID (IDX-SRC-6).
		{kinds.SuppliedVectors, 600, 70, "unit-592 74, unit-593 74, unit-594 74"},
		// One check or more for each unit in the list of the members, the walk, the scores and the candidates. Each
		// unit has the two terms of the query.
		{kinds.HashedTerms, 5, 20, "unit-000 2, unit-001 2, unit-002 2"},
	} {
		const words = "maps atlases" // the buckets 744 and 1643 of 4096 (TestBuckets)
		note := `{` + base + `,"kind":"artifact","artifact_type":"note","payload":{"digest":"` + jsontext.Digest([]byte(words)) +
			`","media_type":"text/plain","size":12}}`
		bindings := `{` + base + `,"kind":"binding-set"}`
		descriptors := []string{note, bindings}
		vectors := map[string]int{}
		var units []string
		for n := range c.count {
			unit := fmt.Sprintf(`{%s,"kind":"knowledge-unit","logical_id":"unit-%03d","binding_set":"%s","narratives":["%s"]}`,
				base, n, revision(bindings), revision(note))
			descriptors = append(descriptors, unit)
			units = append(units, revision(unit))
			vectors[revision(unit)] = n / 8
		}
		slices.Sort(units)
		var data []byte
		for _, unit := range units {
			key, _ := hex.DecodeString(strings.TrimPrefix(unit, "sha256:"))
			vector := make([]byte, 4096)
			vector[0] = byte(vectors[unit])
			data = append(append(data, key...), vector...)
		}
		snapshot := `{` + base + `,"kind":"snapshot","collection":"c","units":["` + strings.Join(units, `","`) + `"]}`
		index := `{` + base + `,"kind":"retrieval-index","snapshot":"` + revision(snapshot) + `","method":"` + c.method + `","parameters":`
		query := `"query":"` + words + `"`
		payloads := `"` + jsontext.Digest([]byte(words)) + `":"` + ops.B64([]byte(words)) + `"`
		if c.method == kinds.SuppliedVectors {
			index += fmt.Sprintf(`{"model":{"name":"sample","digest":"m1"},"dimensions":4096,"element":"int8","similarity":"dot"},`+
				`"vectors":{"digest":"%s","media_type":"application/octet-stream","size":%d}}`, jsontext.Digest(data), len(data))
			query = `"model":"m1","vector":[1` + strings.Repeat(",0", 4095) + `]`
			payloads += `,"` + jsontext.Digest(data) + `":"` + ops.B64(data) + `"`
		} else {
			index += `{"dimensions":4096}}`
		}
		var texts []string
		for _, d := range append(descriptors, snapshot, index) {
			texts = append(texts, string(canon.AppendString(nil, d)))
		}
		registry := ops.NewRegistry()
		Register(registry)
		write.Register(registry)
		reads := 0
		store := ops.New(ops.Writer, counting{memstore.New(), jsontext.Digest(data), &reads}, registry)
		store.Profiles = kinds.Profiles{kinds.IndexProfile: true}
		call := func(ctx context.Context, operation, request string) envelope.Envelope {
			return store.Call(ctx, jsontext.S(operation), []byte(request))
		}
		put := call(context.Background(), "put", `{"descriptors":[`+strings.Join(texts, ",")+`],"payloads":{`+payloads+`}}`)
		if put.Status != "ok" {
			t.Fatalf("put: %s", put.JSON())
		}
		target := put.Items[len(put.Items)-1].Fields[0].Val.Str // the index
		opened := call(context.Background(), "open_context", `{"roots":["`+target+`"]}`)
		if opened.Status != "ok" {
			t.Fatalf("open_context: %s", opened.JSON())
		}
		request := `{"context":"` + opened.Context.Str + `","index":"` + target + `","limit":3,` + query + `}`
		reads = 0
		stops := 0
		for {
			ctx := &ending{Context: context.Background(), last: stops + 1}
			out := call(ctx, "semantic_search", request)
			if ctx.checks < ctx.last {
				break // the search was complete before this check
			}
			stops++
			if out.Status != "failed" || len(out.Reasons) != 1 || out.Reasons[0].Code != "deadline_exceeded" || len(out.Items) != 0 || ctx.checks != ctx.last {
				t.Fatalf("%s, a stop at check %d of %d: %s", c.method, ctx.last, ctx.checks, out.JSON())
			}
			var got []string
			live := call(context.Background(), "semantic_search", request)
			for _, item := range live.Items {
				row := map[string]jsontext.Value{}
				for _, f := range item.Fields {
					row[f.Key] = f.Val
				}
				got = append(got, fmt.Sprintf("%s %v", row["logical_id"].Str, row["score"].Num))
			}
			if strings.Join(got, ", ") != c.want {
				t.Fatalf("%s, the search after a stop at check %d: %s", c.method, ctx.last, live.JSON())
			}
		}
		if stops < c.checks {
			t.Errorf("%s: a search has %d checks, not %d or more", c.method, stops, c.checks)
		}
		if want := map[string]int{kinds.SuppliedVectors: 1}[c.method]; reads != want {
			t.Errorf("%s: the searches read the vectors %d times from the storage, not %d", c.method, reads, want)
		}
	}
}
