package synth

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// PublishNext writes a new version of the first scope. The caller serializes these calls.
func (s *S2Store) PublishNext(ctx context.Context, store *ops.Store, version int) ([]PublicationStage, error) {
	var stages []PublicationStage
	err := s.publishOverlay(&writer{ctx: ctx, store: store, s: s.store, stages: &stages}, 0, version)
	return stages, err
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
