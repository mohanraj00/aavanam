package read

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sort"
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
			fault := faultOf(func() { form = s.scan(data, func(int, []byte) { scored++ }) })
			complete := stop.scored == count
			if scored != stop.scored || form != complete || errors.Is(fault, context.DeadlineExceeded) == complete {
				t.Errorf("%d dimensions, a stop at check %d: %d items, not %d, form %t, fault %v", c.dimensions, stop.check,
					scored, stop.scored, form, fault)
			}
		}
	}
}

// A sort checks its context one time for each 4096 comparisons. A sort of n items makes n-1 comparisons or more, so a
// sort of 4097 items has one check or more.
func TestSortStopsAtTheDeadline(t *testing.T) {
	list := make([]scored, 1<<12+1)
	for n := range list {
		list[n].id = fmt.Sprintf("unit-%05d", len(list)-n)
	}
	c := &ops.Call{Ctx: &ending{Context: context.Background(), last: 1}}
	if err := faultOf(func() { sortUntil(c, slices.Clone(list), order) }); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a sort past the deadline: %v", err)
	}
	c.Ctx = context.Background()
	if sortUntil(c, list, order); list[0].id != "unit-00001" || list[1<<12].id != "unit-04097" {
		t.Errorf("a sort before the deadline: %s to %s", list[0].id, list[1<<12].id)
	}
}

// The search keeps only the candidates that the window needs, the same number again or one block, and the block that it
// reads. The growth of a list can double the room.
func TestTopKeepsTheWindow(t *testing.T) {
	const count = 9000
	b := newBench(t)
	_, index := b.vectorIndex(count, func(n int) []int8 { return []int8{int8(n / 100), int8(n % 100)} })
	id := b.context(index)
	for _, c := range []struct {
		name    string
		rising  bool
		request string
		room    int
		found   int
		first   string
	}{
		{"one score", false, `"limit":1`, 2 * (2 + 2*maxBlock + maxBlock), 2, "unit-0000"},
		{"one score and an offset", false, `"limit":1,"offset":1500`, 2 * (2*1502 + maxBlock), 2, "unit-1500"},
		{"different scores and a large offset", true, `"limit":1,"offset":8000`, 2 * (2 + 3*maxBlock), 2, "unit-0999"},
	} {
		request, err := jsontext.Parse([]byte(`{"context":"`+id+`",`+c.request+`}`), jsontext.Strict)
		if err != nil {
			t.Fatal(err)
		}
		call := &ops.Call{Ctx: context.Background(), Store: b.store, S: b.Session(context.Background()), Operation: "semantic_search", Request: request}
		desc, _ := call.Descriptor(index)
		s := &search{c: call, rc: call.Context(), index: index}
		s.units, s.dimensions = call.Env().VectorItems(desc)
		scores := make([]score, count)
		for n, unit := range s.units {
			scores[n].position = int32(n)
			if c.rising {
				desc, _ := call.Descriptor(unit.Str)
				_, err := fmt.Sscanf(str(desc, "logical_id"), "unit-%d", &scores[n].value)
				if err != nil {
					t.Fatal(err)
				}
			}
		}
		found, skip := s.top(scores)
		if len(found) < c.found || found[0].id != c.first || skip != 0 || cap(found) > c.room {
			t.Errorf("%s: %d candidates from %s with room for %d, not %d from %s with room for %d or fewer", c.name, len(found),
				found[0].id, cap(found), c.found, c.first, c.room)
		}
	}
}

// windowRows returns the value of rows for the items of a window, with the status of STS-ENV-3.
func windowRows(window []string, bounded bool) string {
	ok := 0
	for _, x := range window {
		if strings.HasPrefix(x, "unit-") || strings.HasPrefix(x, " ") { // a unit with no logical ID gives an empty name
			ok++
		}
	}
	status := "ok"
	switch {
	case bounded && ok == 0:
		status, window = "failed", nil
	case bounded || (ok > 0 && ok < len(window)):
		status = "partial"
	case len(window) > 0 && ok == 0:
		status = "not_found" // the status of payload_missing
		if strings.HasPrefix(window[0], "no_metadata") {
			status = "unresolved"
		}
	}
	return strings.Join(append([]string{status}, window...), ", ")
}

// A search with supplied vectors gives each window of a full sort of the items that match (IDX-SRC-5, IDX-SRC-6). Many
// units have one score, and some units have no logical ID. The filter refuses some units, and its check of some other
// units fails. With 12 units, the test uses each window. With 5000 units, one score has more items than the search
// keeps, so the search drops candidates while it reads them.
func TestSearchAgreesWithAFullSort(t *testing.T) {
	random := rand.New(rand.NewPCG(287, 5))
	for _, count := range []int{12, 5000} {
		b := newBench(t)
		set := b.put(nil, object{"kind": "binding-set"})[0]
		var units, overlays []object
		for n := range count {
			unit := object{"kind": "knowledge-unit", "binding_set": set}
			if n%5 == 0 {
				unit["binding_set"] = b.put(nil, object{"kind": "binding-set", "parameters": object{"n": n}})[0]
			} else {
				unit["logical_id"] = fmt.Sprintf("unit-%04d", random.IntN(1000)*5000+n)
			}
			units = append(units, unit)
		}
		refs := b.put(nil, units...)
		all, records, tags := []scored{}, map[string][]byte{}, map[string]int{}
		for n, ref := range refs {
			id, has := units[n]["logical_id"].(string)
			value := int8(max(0, random.IntN(8)-5)) // most units have the score 0
			all = append(all, scored{score: int64(value), noID: !has, id: id, ref: ref})
			key, _ := hex.DecodeString(strings.TrimPrefix(ref, "sha256:"))
			records[ref] = append(key, byte(value))
			tags[ref] = random.IntN(3) // 0 is no overlay: the check fails with no_metadata
			if tags[ref] > 0 {
				overlays = append(overlays, object{"kind": "overlay", "subject": ref, "origin": "o", "values": object{"tag": tags[ref]}})
			}
		}
		// The order of IDX-SRC-6, as one key for each unit.
		key := func(x scored) string {
			if x.noID {
				return fmt.Sprintf("%d 1 %s", 9-x.score, x.ref)
			}
			return fmt.Sprintf("%d 0 %s", 9-x.score, x.id)
		}
		sort.Slice(all, func(i, j int) bool { return key(all[i]) < key(all[j]) })
		lists := map[int][]string{} // by the tag of the filter, 0 is no filter
		for _, x := range all {
			name := fmt.Sprintf("%s %d", x.id, x.score)
			lists[0] = append(lists[0], name)
			for tag := 1; tag <= 2; tag++ {
				switch tags[x.ref] {
				case tag:
					lists[tag] = append(lists[tag], name)
				case 0:
					lists[tag] = append(lists[tag], "no_metadata "+x.ref)
				}
			}
		}
		overlaySet := b.put(nil, object{"kind": "overlay-set", "members": b.put(nil, overlays...)})
		slices.Sort(refs)
		var data []byte
		for _, ref := range refs {
			data = append(data, records[ref]...)
		}
		snapshot := b.put(nil, object{"kind": "snapshot", "collection": "c", "units": refs, "overlay_sets": overlaySet})[0]
		index := b.put([][]byte{data}, object{"kind": "retrieval-index", "snapshot": snapshot, "method": kinds.SuppliedVectors,
			"parameters": object{"model": object{"name": "sample", "digest": "m1"}, "dimensions": 1, "element": "int8", "similarity": "dot"},
			"vectors":    object{"digest": jsontext.Digest(data), "media_type": "application/octet-stream", "size": len(data)}})[0]
		id := b.context(index)
		compare := func(tag, offset, limit int) { // the limit 0 is no limit
			request := object{"context": id, "index": index, "vector": []int{1}, "model": "m1", "offset": offset}
			if tag > 0 {
				request["filter"] = object{"equals": object{"tag": tag}}
			}
			window := lists[tag][min(offset, len(lists[tag])):]
			bounded := limit > 0 && limit < len(window)
			if limit > 0 {
				request["limit"] = limit
				window = window[:min(limit, len(window))]
			}
			want := windowRows(window, bounded)
			if got := rows(b.call("semantic_search", request)); got != want {
				t.Fatalf("%d units, tag %d, offset %d, limit %d:\n got  %.500s\n want %.500s", count, tag, offset, limit, got, want)
			}
		}
		for tag := range 3 {
			if count < 100 {
				for offset := range count + 2 {
					for limit := range count + 2 {
						compare(tag, offset, limit)
					}
				}
				continue
			}
			size := len(lists[tag])
			for _, offset := range []int{0, 1, 1023, 1024, size / 2, size - 1, size, size + 1, count} {
				for _, limit := range []int{0, 1, 1024, size - offset - 1, size - offset, size - offset + 1} {
					compare(tag, offset, max(limit, 0))
				}
			}
			for range 30 {
				compare(tag, random.IntN(count), 1+random.IntN(1500))
			}
		}
	}
}

// Each window of a search with the method `aavanam/hashed-terms/v1` is a part of the list of IDX-SRC-6: the scores,
// then the items with an absent text in the order of their references (IDX-SRC-4). The text of unit n has the word
// `maps`, and the units 0, 3 and 6 also have `atlases`. The bytes of the units 2 and 5 are absent.
func TestHashedTermsWindows(t *testing.T) {
	b := newBench(t)
	set := b.put(nil, object{"kind": "binding-set"})[0]
	var units, absent []string
	for n := range 8 {
		words := fmt.Sprintf("maps %d", n)
		if n%3 == 0 {
			words += " atlases"
		}
		data := []byte(words)
		note := b.put([][]byte{data}, object{"kind": "artifact", "artifact_type": "note",
			"payload": object{"digest": jsontext.Digest(data), "media_type": "text/plain", "size": len(data)}})[0]
		unit := b.put(nil, object{"kind": "knowledge-unit", "logical_id": fmt.Sprintf("unit-%d", n), "binding_set": set, "narratives": []string{note}})[0]
		units = append(units, unit)
		if n == 2 || n == 5 {
			b.hidden[jsontext.Digest(data)] = true
			absent = append(absent, "payload_missing "+unit)
		}
	}
	slices.Sort(absent)
	snapshot := b.put(nil, object{"kind": "snapshot", "collection": "c", "units": units})[0]
	index := b.put(nil, object{"kind": "retrieval-index", "snapshot": snapshot, "method": kinds.HashedTerms, "parameters": object{"dimensions": 65536}})[0]
	id := b.context(index)
	list := append([]string{"unit-0 2", "unit-3 2", "unit-6 2", "unit-1 1", "unit-4 1", "unit-7 1"}, absent...)
	for offset := range 11 {
		for limit := range 11 { // 0 is no limit
			request := object{"context": id, "index": index, "query": "maps atlases", "offset": offset}
			window := list[min(offset, len(list)):]
			bounded := limit > 0 && limit < len(window)
			if limit > 0 {
				request["limit"] = limit
				window = window[:min(limit, len(window))]
			}
			want := windowRows(window, bounded)
			if got := rows(b.call("semantic_search", request)); got != want {
				t.Errorf("offset %d, limit %d:\n got  %s\n want %s", offset, limit, got, want)
			}
		}
	}
}

// listed is a storage in memory with the reads of lists of PostgreSQL. It counts the reads.
type listed struct {
	ops.Storage
	hidden map[string]bool // the digests whose bytes are absent
	single *int            // the reads of one object or one payload
	lists  *int
}

type listedSession struct {
	ops.Session
	listed
}

func (l listed) Session(ctx context.Context) ops.Session {
	return listedSession{l.Storage.Session(ctx), l}
}

func (l listedSession) Targets(ref string) []string {
	*l.single++
	return l.Session.Targets(ref)
}

func (l listedSession) Blob(digest string) ([]byte, bool) {
	*l.single++
	return l.blob(digest)
}

func (l listedSession) blob(digest string) ([]byte, bool) {
	if l.hidden[digest] {
		return nil, false
	}
	return l.Session.Blob(digest)
}

func (l listedSession) HasDeferred(ref string) bool {
	*l.single++
	return l.Session.HasDeferred(ref)
}

func (l listedSession) Closure(root string) []string {
	*l.lists++
	return ops.Sorted(ops.ClosureIn(l.Session, []string{root}))
}

func (l listedSession) TargetsOf(refs []string) map[string][]string {
	*l.lists++
	out := map[string][]string{}
	for _, ref := range refs {
		if targets := l.Session.Targets(ref); len(targets) > 0 {
			out[ref] = targets
		}
	}
	return out
}

func (l listedSession) Objects(refs []string) map[string][]byte {
	out := map[string][]byte{}
	for _, ref := range refs {
		if _, text, ok := l.Session.Object(ref); ok {
			out[ref] = text
		}
	}
	return out
}

func (l listedSession) Blobs(digests []string) map[string][]byte {
	*l.lists++
	out := map[string][]byte{}
	for _, digest := range digests {
		if data, ok := l.blob(digest); ok {
			out[digest] = data
		}
	}
	return out
}

func (l listedSession) Deferred(refs []string) map[string]bool {
	*l.lists++
	out := map[string]bool{}
	for _, ref := range refs {
		if l.Session.HasDeferred(ref) {
			out[ref] = true
		}
	}
	return out
}

// A search with the method `aavanam/hashed-terms/v1` reads the references and the texts in lists, so the number of
// its reads does not grow with the number of the units. It gives the same result as a storage without lists.
func TestHashedTermsReadsInLists(t *testing.T) {
	reads := map[int]int{}
	for _, count := range []int{20, 200} {
		b := newBench(t)
		set := b.put(nil, object{"kind": "binding-set"})[0]
		var units []string
		for n := range count {
			data := []byte(fmt.Sprintf("maps %d", n))
			if n%3 == 0 {
				data = append(data, " atlases"...)
			}
			note := b.put([][]byte{data}, object{"kind": "artifact", "artifact_type": "note",
				"payload": object{"digest": jsontext.Digest(data), "media_type": "text/plain", "size": len(data)}})[0]
			units = append(units, b.put(nil, object{"kind": "knowledge-unit", "logical_id": fmt.Sprintf("unit-%03d", n), "binding_set": set, "narratives": []string{note}})[0])
			b.hidden[jsontext.Digest(data)] = n == 7
		}
		slices.Sort(units)
		snapshot := b.put(nil, object{"kind": "snapshot", "collection": "c", "units": units})[0]
		index := b.put(nil, object{"kind": "retrieval-index", "snapshot": snapshot, "method": kinds.HashedTerms, "parameters": object{"dimensions": 65536}})[0]
		request := object{"context": b.context(index), "index": index, "query": "maps atlases"}
		want := rows(b.call("semantic_search", request))

		storage := listed{b.metered.Storage, b.hidden, new(int), new(int)}
		registry := ops.NewRegistry()
		Register(registry)
		b.store = ops.New(ops.Writer, storage, registry)
		b.store.Profiles = kinds.Profiles{kinds.IndexProfile: true}
		if got := rows(b.call("semantic_search", request)); got != want || !strings.Contains(got, "payload_missing") {
			t.Fatalf("%d units:\n got  %.500s\n want %.500s", count, got, want)
		}
		if reads[count] = *storage.single + *storage.lists; *storage.lists < 3 {
			t.Fatalf("%d units: %d reads of lists", count, *storage.lists)
		}
	}
	if reads[20] != reads[200] || reads[200] > 12 {
		t.Errorf("semantic_search made %d reads for 20 units and %d for 200, want the same small number", reads[20], reads[200])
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
// does no check after the stop. The next search gives the complete result. For the supplied vectors, a stop during the
// digest keeps no bytes, so the next search loads them again. A later stop does not remove the bytes from the cache, and
// it does not change them. Thus the first search and the second search read the bytes from the storage, and no other.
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
		// Three parts of 254 items, one block of 64 candidates and 3 items. The score of unit n is n/8, so the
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
		// The check of the context (CTX-CHK-3) comes before the first search. This test stops the search itself.
		if e := call(context.Background(), "coverage", `{"context":"`+opened.Context.Str+`","subject":"`+target+`"}`); e.Status != "ok" {
			t.Fatalf("coverage: %s", e.JSON())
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
		if want := map[string]int{kinds.SuppliedVectors: 2}[c.method]; reads != want {
			t.Errorf("%s: the searches read the vectors %d times from the storage, not %d", c.method, reads, want)
		}
	}
}
