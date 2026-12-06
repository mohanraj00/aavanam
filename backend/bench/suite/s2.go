package suite

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/mohanraj00/aavanam/backend/bench/measure"
	"github.com/mohanraj00/aavanam/backend/bench/synth"
)

type s2Read struct {
	op      string
	request []byte
	check   measure.Check
}

func s2Envelope(body []byte) (Envelope, error) {
	e, err := Decode(body)
	if status, ok := err.(*measure.StatusError); ok && status.Status == "" {
		return e, fmt.Errorf("response has no status")
	}
	return e, err
}

func s2Open(view synth.S2View, body []byte) (string, error) {
	e, err := s2Envelope(body)
	if err != nil {
		return "", err
	}
	if e.Context == "" || len(e.Items) != len(view.Roots) {
		return "", fmt.Errorf("open_context gave no context or the wrong number of roots")
	}
	for i, item := range e.Items {
		if item["status"] != "ok" || item["ref"] != view.Roots[i] {
			return "", fmt.Errorf("open_context root %d did not match %s", i, view.Roots[i])
		}
	}
	return e.Context, nil
}

func s2Search(view synth.S2View, body []byte) error {
	e, err := s2Envelope(body)
	if err != nil {
		return err
	}
	refs := make([]string, 0, len(e.Items))
	for _, item := range e.Items {
		ref, _ := item["ref"].(string)
		selector, _ := item["selector"].(map[string]any)
		if item["status"] != "ok" || selector["selector_profile"] != "aavanam/bytes/v1" ||
			selector["start"] != float64(0) || selector["end"] != float64(len(synth.Query)) {
			return fmt.Errorf("unexpected search match for %s", ref)
		}
		refs = append(refs, ref)
	}
	slices.Sort(refs)
	if !slices.Equal(refs, view.Matches) {
		return fmt.Errorf("search_text gave %d matches, want %d with the selected references", len(refs), len(view.Matches))
	}
	return nil
}

func s2Query(view synth.S2View, body []byte) error {
	e, err := s2Envelope(body)
	// Each table has two matches. QRY-DAT-4 gives a bound with one row and next = 1.
	status, bounded := err.(*measure.StatusError)
	if !bounded || status.Status != "partial" || status.Code != "bounds_reached" || len(e.Reasons) != 1 {
		if err != nil {
			return err
		}
		return fmt.Errorf("query_data did not report the requested bound")
	}
	if len(e.Items) != len(view.Tables) {
		return fmt.Errorf("query_data gave %d tables, want %d", len(e.Items), len(view.Tables))
	}
	for i, table := range view.Tables {
		item := e.Items[i]
		rows, _ := item["rows"].([]any)
		if item["status"] != "ok" || item["ref"] != table.Ref || item["next"] != float64(1) || len(rows) != 1 {
			return fmt.Errorf("query_data gave the wrong page for %s", table.Ref)
		}
		row, _ := rows[0].(map[string]any)
		if !maps.Equal(row, map[string]any{"key": "k0", "group": synth.S2Group, "value": table.FirstValue}) {
			return fmt.Errorf("query_data gave the wrong row for %s", table.Ref)
		}
	}
	return nil
}

func s2Artifact(view synth.S2View, body []byte) error {
	e, err := s2Envelope(body)
	if err != nil {
		return err
	}
	if len(e.Items) != 1 || e.Items[0]["status"] != "ok" || e.Items[0]["ref"] != view.Artifact ||
		e.Items[0]["kind"] != "artifact" || e.Items[0]["selector"] != nil || e.Items[0]["row"] != nil {
		return fmt.Errorf("read did not give the requested artifact %s", view.Artifact)
	}
	data, _ := e.Items[0]["data"].(string)
	payload, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return err
	}
	if len(payload) != synth.S2ArtifactBytes || fmt.Sprintf("sha256:%x", sha256.Sum256(payload)) != view.ArtifactDigest {
		return fmt.Errorf("read gave the wrong bytes for %s", view.Artifact)
	}
	return nil
}

func s2Requests(setup Caller, view synth.S2View) ([]s2Read, error) {
	open := marshal(view.Open)
	body, err := setup("open_context", open)
	if err != nil {
		return nil, err
	}
	ctx, err := s2Open(view, body)
	if err != nil {
		return nil, err
	}
	tables := make([]string, 0, len(view.Tables))
	for _, table := range view.Tables {
		tables = append(tables, table.Ref)
	}
	return []s2Read{
		{"open_context", open, func(body []byte) error {
			_, err := s2Open(view, body)
			return err
		}},
		{"search_text", marshal(map[string]any{"context": ctx, "query": synth.Query, "filter": synth.S2Filter()}),
			func(body []byte) error { return s2Search(view, body) }},
		{"query_data", marshal(map[string]any{"context": ctx, "resources": tables,
			"where": map[string]string{"group": synth.S2Group}, "limit": 1}),
			func(body []byte) error { return s2Query(view, body) }},
		{"read", marshal(map[string]any{"context": ctx, "ref": view.Artifact}),
			func(body []byte) error { return s2Artifact(view, body) }},
	}, nil
}

// S2Reads runs each read shape with the same scope order and client steps.
// Setup opens the contexts before the timed network calls.
func S2Reads(call, setup Caller, store *synth.S2Store, calls int, steps []int, limit time.Duration) ([]measure.Result, error) {
	var results []measure.Result
	for _, shape := range []string{"heads", "layer"} {
		// Visit each scope once before repeating a scope to give each client a call.
		count := min(calls, len(store.Scopes))
		used := min(max(count, slices.Max(steps)), len(store.Scopes))
		requests := make([][]s2Read, 0, used)
		for _, scope := range store.Scopes[:used] {
			reads, err := s2Requests(setup, store.View(scope, shape == "layer"))
			if err != nil {
				return nil, fmt.Errorf("set up %s for %s: %w", shape, scope.Name, err)
			}
			requests = append(requests, reads)
		}
		for _, clients := range steps {
			for j, read := range requests[0] {
				result, err := measure.ConcurrentS2(shape+"/"+read.op, clients, count, limit,
					func(i int) ([]byte, error) { return call(read.op, requests[i%used][j].request) },
					func(i int, body []byte) error { return requests[i%used][j].check(body) })
				if err != nil {
					return nil, err
				}
				results = append(results, result)
			}
		}
	}
	return results, nil
}

// S2Export measures one filtered export and checks its selected units (LYR-EXP-2).
func S2Export(call Caller, view synth.S2View) (measure.Result, error) {
	body, err := call("open_context", marshal(view.Open))
	if err != nil {
		return measure.Result{}, err
	}
	ctx, err := s2Open(view, body)
	if err != nil {
		return measure.Result{}, err
	}
	request := marshal(map[string]any{"context": ctx, "roots": view.Roots, "filter": synth.S2Filter()})
	start := time.Now()
	body, err = call("export", request)
	elapsed := time.Since(start)
	if err != nil {
		return measure.Result{}, err
	}
	if _, err := s2Envelope(body); err != nil {
		return measure.Result{}, err
	}
	var out struct {
		Bundle struct {
			Roots []string
		}
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return measure.Result{}, err
	}
	if want := view.SelectedUnits; !slices.Equal(out.Bundle.Roots, want) {
		return measure.Result{}, fmt.Errorf("export gave %d roots, want %d with the selected references", len(out.Bundle.Roots), len(want))
	}
	result := measure.Of("layer/export", 1, []time.Duration{elapsed})
	result.FailureCounts = map[string]int{}
	return result, nil
}
