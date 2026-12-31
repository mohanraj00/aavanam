package suite

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/mohanraj00/aavanam/backend/bench/synth"
)

func TestOpenLoopIntegrityChecks(t *testing.T) {
	payload := []byte(strings.Repeat("a", synth.S2ArtifactBytes))
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256(payload))
	descriptor := map[string]any{
		"descriptor_profile": "aavanam/base/v1", "kind": "artifact", "artifact_type": "sample/document/v1",
		"payload": map[string]any{"digest": digest, "media_type": "text/plain", "size": len(payload)},
	}
	canonical, err := json.Marshal(descriptor)
	if err != nil {
		t.Fatal(err)
	}
	ref := fmt.Sprintf("sha256:%x", sha256.Sum256(canonical))
	view := synth.S2View{Artifact: ref, ArtifactDigest: digest, SelectedUnits: []string{"unit-a", "unit-b"}}
	_, check := OpenLoopRequest(view, "sample-context", "read")
	item := map[string]any{"status": "ok", "ref": ref, "kind": "artifact", "descriptor": descriptor,
		"data": base64.StdEncoding.EncodeToString(payload)}
	body := func(items ...map[string]any) []byte {
		return marshal(map[string]any{"status": "ok", "items": items})
	}
	if err := check(body(item)); err != nil {
		t.Fatal(err)
	}
	descriptor["artifact_type"] = "sample/changed/v1"
	if err := check(body(item)); err == nil {
		t.Fatal("changed descriptor passed")
	}
	descriptor["artifact_type"] = "sample/document/v1"
	payload[0] = 'b'
	item["data"] = base64.StdEncoding.EncodeToString(payload)
	if err := check(body(item)); err == nil {
		t.Fatal("changed payload passed")
	}

	_, check = OpenLoopRequest(view, "sample-context", "list_items")
	unit := func(ref string) map[string]any {
		return map[string]any{"status": "ok", "kind": "knowledge-unit", "ref": ref}
	}
	if err := check(body(unit("unit-b"), unit("unit-a"))); err != nil {
		t.Fatal(err)
	}
	for _, items := range [][]map[string]any{{unit("unit-a")}, {unit("unit-a"), unit("unit-a")}} {
		if err := check(body(items...)); err == nil {
			t.Fatal("incomplete listing passed")
		}
	}
}
