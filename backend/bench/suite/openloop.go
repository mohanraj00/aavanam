package suite

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/mohanraj00/aavanam/backend/bench/measure"
	"github.com/mohanraj00/aavanam/backend/bench/synth"
)

// OpenLoopRequest constructs the request from the fixture and the pinned context.
// The returned check uses the fixture, not a previous read of the implementation.
func OpenLoopRequest(view synth.S2View, context, operation string) ([]byte, measure.Check) {
	switch operation {
	case "open_context":
		return marshal(view.Open), func(body []byte) error {
			_, err := s2Open(view, body)
			return err
		}
	case "search_text":
		return marshal(map[string]any{"context": context, "query": synth.Query, "filter": synth.S2Filter()}),
			func(body []byte) error { return s2Search(view, body) }
	case "query_data":
		tables := make([]string, 0, len(view.Tables))
		for _, table := range view.Tables {
			tables = append(tables, table.Ref)
		}
		return marshal(map[string]any{"context": context, "resources": tables,
				"where": map[string]string{"group": synth.S2Group}, "limit": 1}),
			func(body []byte) error { return s2Query(view, body) }
	case "list_items":
		return marshal(map[string]any{"context": context, "kinds": []string{"knowledge-unit"}, "filter": synth.S2Filter()}),
			func(body []byte) error {
				e, err := s2Envelope(body)
				if err != nil {
					return err
				}
				refs := make([]string, 0, len(e.Items))
				for _, item := range e.Items {
					ref, _ := item["ref"].(string)
					if item["status"] != "ok" || item["kind"] != "knowledge-unit" {
						return fmt.Errorf("incorrect list item")
					}
					refs = append(refs, ref)
				}
				slices.Sort(refs)
				if !slices.Equal(refs, view.SelectedUnits) {
					return fmt.Errorf("incorrect or incomplete listing")
				}
				return nil
			}
	case "read":
		return marshal(map[string]any{"context": context, "ref": view.Artifact}), func(body []byte) error {
			if err := s2Artifact(view, body); err != nil {
				return err
			}
			e, err := s2Envelope(body)
			if err != nil {
				return err
			}
			// The synthetic descriptor has only ASCII keys and integral numbers.
			// encoding/json sorts these keys, so SHA-256 gives its independent IDN-CAN-2 reference.
			descriptor, err := json.Marshal(e.Items[0]["descriptor"])
			if err != nil || fmt.Sprintf("sha256:%x", sha256.Sum256(descriptor)) != view.Artifact {
				return fmt.Errorf("incorrect descriptor reference")
			}
			return nil
		}
	default:
		panic("unknown workload operation")
	}
}
