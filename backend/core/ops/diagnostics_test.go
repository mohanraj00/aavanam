package ops

import (
	"testing"

	"github.com/mohanraj00/aavanam/backend/diagnostics"
)

// The schema has a stage for each operation of the operation tables.
func TestEachOperationHasAStage(t *testing.T) {
	names := Operations()
	for name := range profileTable {
		names = append(names, name)
	}
	for _, name := range names {
		if diagnostics.StageOf(name) == diagnostics.Other {
			t.Errorf("the operation %s has no stage", name)
		}
	}
	for name := range Reserved {
		if _, has := profileTable[name]; !has && diagnostics.StageOf(name) != diagnostics.Other {
			t.Errorf("the reserved operation %s has a stage", name)
		}
	}
}
