package synth

import (
	"context"
	"slices"
	"testing"

	"github.com/mohanraj00/aavanam/backend/conformance"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

func TestBuildS2(t *testing.T) {
	shape := S2
	shape.Overlays, shape.BasePublications = 10, 20
	build := func() (*ops.Store, *memstore.Store, *S2Store) {
		backing := memstore.New()
		store := ops.New(ops.Writer, backing, conformance.Registry())
		built, err := BuildS2(context.Background(), store, shape, 1)
		if err != nil {
			t.Fatal(err)
		}
		return store, backing, built
	}
	store, first, a := build()
	_, second, b := build()
	if first.Fingerprint() != second.Fingerprint() || a.Summary() != b.Summary() {
		t.Fatal("two builds with one seed differ")
	}
	summary := a.Summary()
	if summary.Full || summary.Digest == "" || summary.BasePublications != 20 || summary.OverlayPublications != 20 {
		t.Fatalf("unexpected history summary: %+v", summary)
	}
	base := checkPublications(t, store, S2Base, 20, false)
	if base[19].(map[string]any)["head"] != a.BaseHead {
		t.Fatal("the last base publication did not set the base head")
	}
	for i, scope := range a.Scopes {
		if scope.Name != b.Scopes[i].Name {
			t.Fatal("two builds with one seed have different scope orders")
		}
		if !first.Session(context.Background()).Gated(scope.Name) {
			t.Fatalf("overlay %s has no gate", scope.Name)
		}
		items := checkPublications(t, store, scope.Name, 2, true)
		if items[1].(map[string]any)["head"] != scope.Head {
			t.Fatalf("the last publication did not set the head of %s", scope.Name)
		}
	}
	changes := call(t, store, "snapshot_changes", map[string]any{
		"before": base[18].(map[string]any)["head"], "after": a.BaseHead, "kinds": []string{"knowledge-unit"},
	})
	if n := len(changes["items"].([]any)); n != 1 {
		t.Fatalf("the last base publication changed %d units, want 1", n)
	}

	matches := func(scope S2Scope, layered bool, count int) []string {
		t.Helper()
		view := a.View(scope, layered)
		opened := call(t, store, "open_context", view.Open)
		found := call(t, store, "search_text", map[string]any{
			"context": opened["context"], "query": Query, "filter": S2Filter(),
		})
		var refs []string
		for _, item := range found["items"].([]any) {
			refs = append(refs, item.(map[string]any)["ref"].(string))
		}
		slices.Sort(refs)
		if len(refs) != count || !slices.Equal(refs, view.Matches) {
			t.Fatalf("scope %s gave the wrong search results: %v", scope.Name, refs)
		}
		return refs
	}
	one := matches(a.Scopes[0], true, 3)
	two := matches(a.Scopes[1], true, 3)
	if slices.Equal(one, two) || slices.Contains(one, a.View(a.Scopes[1], true).Artifact) {
		t.Fatal("the two layered contexts did not isolate the scope content")
	}
	matches(a.Scopes[0], false, 4)
}

func checkPublications(t *testing.T, store *ops.Store, collection string, count int, gated bool) []any {
	t.Helper()
	result := call(t, store, "publications", map[string]any{"collection": collection})
	items := result["items"].([]any)
	if len(items) != count {
		t.Fatalf("%s has %d publications, want %d", collection, len(items), count)
	}
	var previous any
	for _, raw := range items {
		item := raw.(map[string]any)
		if (item["activation"] != nil) != gated || item["previous_head"] != previous || item["head"] == nil {
			t.Fatalf("%s has a wrong publication record: %v", collection, item)
		}
		previous = item["head"]
	}
	return items
}
