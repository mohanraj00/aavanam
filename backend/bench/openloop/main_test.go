package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/mohanraj00/aavanam/backend/bench/measure"
)

func TestCancelledScheduleAccountsForEveryAttempt(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out bytes.Buffer
	cold := 17
	spec := manifest{Schedule: schedule, Workers: 1, WarmScopes: 16}
	result, err := runCell(ctx, nil, spec, cell{Rate: 10, Attempts: 20}, &cold, json.NewEncoder(&out))
	if err != nil {
		t.Fatal(err)
	}
	if result.Summary.Count != 20 || result.Summary.Started != 0 || result.Summary.Outcomes["aborted"] != 20 {
		t.Fatalf("incomplete cancelled run: %+v", result.Summary)
	}
	if bytes.Count(out.Bytes(), []byte("\n")) != 20 || result.Summary.P95 != nil {
		t.Fatal("cancelled attempts have missing events or a latency")
	}
}

func TestSummaryCountsExpectedRefusalsAndWrongResults(t *testing.T) {
	got := summarize([]attempt{
		{Started: true, Outcome: "ok", Expected: true, LatencyMS: 1},
		{Started: true, Outcome: "dependency", Expected: true, LatencyMS: 2},
		{Started: true, Outcome: "incorrect", LatencyMS: 50},
		{Outcome: "backlog_drop"},
	})
	if got.Count != 4 || got.Started != 3 || got.Expected != 2 || got.VerifiedSuccess != 1 ||
		got.P95 == nil || *got.P95 != 50 || got.SuccessP95 == nil || *got.SuccessP95 != 1 {
		t.Fatalf("incorrect accounting: %+v", got)
	}
}

func TestMissingReadMustContainOneRefusedItem(t *testing.T) {
	good := []byte(`{"status":"not_found","reasons":[{"code":"unknown_ref","refs":["sha256:0000000000000000000000000000000000000000000000000000000000000000"]}],"items":[{"status":"not_found","reasons":[{"code":"unknown_ref","refs":["sha256:0000000000000000000000000000000000000000000000000000000000000000"]}]}]}`)
	if err := expectedFailure(good, "not_found", "unknown_ref"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		`{"status":"not_found","reasons":[{"code":"unknown_ref","refs":["sha256:0000000000000000000000000000000000000000000000000000000000000000"]}],"items":[]}`,
		`{"status":"not_found","reasons":[{"code":"unknown_ref","refs":["sha256:0000000000000000000000000000000000000000000000000000000000000000"]}],"items":[{"status":"not_found","reasons":[{"code":"unknown_ref","refs":["sha256:0000000000000000000000000000000000000000000000000000000000000000"]}],"data":"sample"}]}`,
	} {
		if err := expectedFailure([]byte(bad), "not_found", "unknown_ref"); err == nil {
			t.Fatal("incorrect missing read passed")
		}
	}
}

func TestWrongResultStaysWrongAfterTheDeadline(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	for _, c := range []struct {
		err  error
		want string
	}{
		{checked(errors.New("another unit")), "incorrect"},
		{errors.New("no answer"), "deadline"},
		{&measure.TransportError{Kind: "body", Err: ctx.Err()}, "deadline"},
		{checked(&measure.StatusError{Status: "failed", Code: "deadline_exceeded"}), "deadline"},
		{checked(nil), "ok"},
	} {
		var a attempt
		if classify(&a, ctx, c.err); a.Outcome != c.want {
			t.Errorf("%v: %s, want %s", c.err, a.Outcome, c.want)
		}
	}
}
