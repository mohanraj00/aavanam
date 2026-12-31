package synth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// PublishNext publishes a new version of the first scope. The caller serializes
// these calls. If one fails, the caller must call SettlePublication before the
// next one.
func (s *S2Store) PublishNext(ctx context.Context, store *ops.Store, version int) ([]PublicationStage, error) {
	s.before = s.Scopes[0]
	s.before.units = slices.Clone(s.before.units)
	var stages []PublicationStage
	err := s.publishOverlay(&writer{ctx: ctx, store: store, s: s.store, stages: &stages}, 0, version)
	if s.unsettled = err != nil; s.unsettled && s.Scopes[0].Head != "" {
		if s.failed == nil {
			s.failed = map[string]S2Scope{}
		}
		s.failed[s.Scopes[0].Head] = s.Scopes[0]
	}
	if err == nil {
		// The head moved, so an earlier failed publication cannot be stored later.
		s.failed = nil
	}
	return stages, err
}

// ErrUnknownHead tells that the stored head is not from a publication of this
// run that can be the last one. For example, the store lost a publication.
var ErrUnknownHead = errors.New("the stored head is not the last publication of this run")

// SettlePublication finds the outcome of a failed publication from the stored
// head: a deadline can end a call after its commit. It gives true if a failed
// publication is stored. The head of a database can also change a short time
// after the call ended, so it compares each failed publication. A different
// head is an error, because no other writer uses the scope.
func (s *S2Store) SettlePublication(ctx context.Context, store *ops.Store) (bool, error) {
	if !s.unsettled {
		return false, nil
	}
	body, err := json.Marshal(map[string]any{"heads": []string{s.Scopes[0].Name}})
	if err != nil {
		return false, err
	}
	var result struct {
		Status string `json:"status"`
		Items  []struct {
			Ref string `json:"ref"`
		} `json:"items"`
	}
	if err := json.Unmarshal(store.Call(ctx, jsontext.S("open_context"), body).JSON(), &result); err != nil {
		return false, err
	}
	if result.Status != "ok" || len(result.Items) != 1 {
		return false, fmt.Errorf("the head of the scope is not readable: %s", result.Status)
	}
	head := result.Items[0].Ref
	if head == s.before.Head {
		s.Scopes[0], s.unsettled = s.before, false
		return false, nil
	}
	if stored, ok := s.failed[head]; ok {
		s.Scopes[0], s.unsettled, s.failed = stored, false, nil
		return true, nil
	}
	return false, ErrUnknownHead
}

// PublicationStage records each direct store call of a publication.
type PublicationStage struct {
	Operation     string        `json:"operation"`
	Duration      time.Duration `json:"duration_ns"`
	RequestBytes  int           `json:"request_bytes"`
	ResponseBytes int           `json:"response_bytes"`
	Status        string        `json:"status"`
	Code          string        `json:"code,omitempty"`
}

// s2Revision computes IDN-CAN-2 from the generated descriptor. The S2
// descriptors have ASCII keys, ASCII scalar values and integer byte sizes.
// Every top-level list of strings in these descriptors is a set (KND-SCH-5).
// encoding/json sorts the object keys independently of the store.
func s2Revision(d desc) string {
	value := maps.Clone(d.value)
	value["descriptor_profile"] = "aavanam/base/v1"
	for name, field := range value {
		if set, ok := field.([]string); ok {
			if len(set) == 0 {
				delete(value, name)
			} else {
				sorted := slices.Clone(set)
				slices.Sort(sorted)
				value[name] = sorted
			}
		}
	}
	if d.payload != nil {
		field := d.field
		if field == "" {
			field = "payload"
		}
		value[field] = map[string]any{"digest": digestOf(d.payload), "media_type": d.media, "size": len(d.payload)}
	}
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return digestOf(data)
}

func checkS2Revision(ref string, d desc) error {
	if want := s2Revision(d); ref != want {
		return fmt.Errorf("generated descriptor reference differs from the store result")
	}
	return nil
}
