package conformance_test

import (
	"testing"

	"github.com/mohanraj00/aavanam/backend/api"
	"github.com/mohanraj00/aavanam/backend/conformance"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// The driver and an application that embeds the store have the same operations and the same indexers.
func TestRegistryIsTheAPIRegistry(t *testing.T) {
	names := ops.Operations()
	for _, profile := range []string{kinds.LayerProfile, kinds.IndexProfile, kinds.SignedProfile} {
		names = append(names, ops.ProfileOperations(profile)...)
	}
	driver := ops.New(ops.Writer, nil, conformance.Registry())
	embedded := ops.New(ops.Writer, nil, api.Registry())
	handled := 0
	for _, name := range names {
		if driver.Handles(name) != embedded.Handles(name) {
			t.Errorf("%s: the driver has it %v, api.Registry has it %v", name, driver.Handles(name), embedded.Handles(name))
		}
		if embedded.Handles(name) {
			handled++
		}
	}
	if handled == 0 {
		t.Error("api.Registry has no operation")
	}
	if len(driver.Indexers()) != len(embedded.Indexers()) {
		t.Errorf("the driver has %d indexers, api.Registry has %d", len(driver.Indexers()), len(embedded.Indexers()))
	}
}
