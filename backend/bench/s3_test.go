package main

import (
	"context"
	"testing"
)

// The bench checks each result against the shape: 2 of each 10 plans have one changed table.
func TestS3Measures(t *testing.T) {
	if _, err := parse([]string{"-shape", "S3", "-check"}); err == nil {
		t.Error("S3 accepted -check")
	}
	o, err := parse([]string{"-shape", "S3", "-plans", "1050"})
	if err != nil {
		t.Fatal(err)
	}
	r, err := runOne(context.Background(), o, "mem", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Measures) != 2 || r.Measures[0].Count != 2 || r.Measures[1].Count != 1050 || r.Measures[0].Failed+r.Measures[1].Failed != 0 {
		t.Errorf("measures: %+v", r.Measures)
	}
	if r.Times["stale_inputs_many_total"] <= 0 || r.Times["stale_inputs_total"] <= 0 {
		t.Errorf("times: %v", r.Times)
	}
}
