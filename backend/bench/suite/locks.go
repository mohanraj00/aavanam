package suite

import (
	"fmt"

	"github.com/mohanraj00/aavanam/backend/bench/measure"
	"github.com/mohanraj00/aavanam/backend/bench/synth"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// StaleLocks measures one pass over each lock of the shape S3 in a context of the second snapshot: first with
// `stale_inputs_many` and full lists, then with one `stale_inputs` for each lock. fresh makes a store with no cached
// descriptor before each pass, and passed runs after it. Each call has a check of each of its locks.
func StaleLocks(call Caller, fresh func(), s *synth.S3Store, passed func(operation string)) ([]measure.Result, error) {
	var requests [][]byte
	prepare := func(make func(context string)) error {
		fresh()
		requests = nil
		opened, err := Do(call, "open_context", map[string]any{"roots": []string{s.Second}})
		if err == nil {
			make(opened.Context)
		}
		return err
	}
	part := ops.StaleManyMaxLocks
	err := prepare(func(context string) {
		for start := 0; start < len(s.Locks); start += part {
			requests = append(requests, marshal(map[string]any{"context": context, "locks": s.Locks[start:min(start+part, len(s.Locks))]}))
		}
	})
	if err != nil {
		return nil, err
	}
	many, err := measure.RunEach("stale_inputs_many", len(requests), 0, func(i int) ([]byte, error) { return call("stale_inputs_many", requests[i]) },
		func(i int, body []byte) error {
			e, err := Decode(body)
			if err != nil {
				return err
			}
			if want := min(part, len(s.Locks)-i*part); len(e.Items) != want {
				return fmt.Errorf("stale_inputs_many gave %d items, want %d", len(e.Items), want)
			}
			for n, item := range e.Items {
				lock := i*part + n
				differences, _ := item["differences"].([]any)
				closure, count := "unchanged", 0
				if s.Changed(lock) {
					closure, count = "changed", 1
				}
				if item["ref"] != s.Locks[lock] || item["closure"] != closure || len(differences) != count {
					return fmt.Errorf("lock %d has the item %v", lock, item)
				}
			}
			return nil
		})
	if err != nil {
		return nil, err
	}
	passed("stale_inputs_many")
	err = prepare(func(context string) {
		for _, lock := range s.Locks {
			requests = append(requests, marshal(map[string]any{"context": context, "lock": lock}))
		}
	})
	if err != nil {
		return nil, err
	}
	one, err := measure.RunEach("stale_inputs", len(requests), 0, func(i int) ([]byte, error) { return call("stale_inputs", requests[i]) },
		func(i int, body []byte) error {
			e, err := Decode(body)
			if want := 0; err == nil {
				if s.Changed(i) {
					want = 1
				}
				if len(e.Items) != want {
					err = fmt.Errorf("lock %d has %d items, want %d", i, len(e.Items), want)
				}
			}
			return err
		})
	passed("stale_inputs")
	return []measure.Result{many, one}, err
}
