// Command observer measures the time that the observer adds to a call of the device store (package observer of the
// backend module).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/mohanraj00/aavanam/backend/bench/observer"
	"github.com/mohanraj00/aavanam/backend/bench/suite"
	"github.com/mohanraj00/aavanam/backend/bench/synth"
	"github.com/mohanraj00/aavanam/backend/conformance"
	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/reference/device"
)

// openDevice imports the main head of the writer into a new device store, and returns a function that makes a store
// over it.
func openDevice(ctx context.Context, writer *ops.Store, s *synth.Store, dir string) (func() *ops.Store, func(), error) {
	opened, err := suite.Do(observer.Direct(ctx, writer), "open_context", map[string]any{"roots": s.Heads[:1]})
	if err != nil {
		return nil, nil, err
	}
	request, err := json.Marshal(map[string]any{"context": opened.Context, "roots": s.Heads[:1]})
	if err != nil {
		return nil, nil, err
	}
	out := writer.Call(ctx, jsontext.S("export"), request)
	bundle, has := out.Value().Get("bundle")
	if !has {
		return nil, nil, errors.New("the export gave no bundle")
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, nil, err
	}
	if err := device.Create(dir); err != nil {
		return nil, nil, err
	}
	dev, output, err := device.Open(dir)
	if err != nil {
		return nil, nil, err
	}
	fresh := func() *ops.Store {
		store := ops.New(ops.Device, dev, conformance.Registry())
		store.Output = ops.New(ops.Output, output, conformance.Registry())
		return store
	}
	_, err = suite.Decode(fresh().Call(ctx, jsontext.S("import"), canon.Canonical(jsontext.O(jsontext.M("bundle", bundle)))).JSON())
	return fresh, func() { output.Close(); dev.Close() }, err
}

func main() {
	observer.Main("device", false, func(ctx context.Context, dir string) (*synth.Store, func() *ops.Store, func(), error) {
		writer := ops.New(ops.Writer, memstore.New(), conformance.Registry())
		shape, _ := synth.ShapeOf("S0")
		built, err := synth.Build(ctx, writer, shape, observer.Seed)
		if err != nil {
			return nil, nil, nil, err
		}
		fresh, done, err := openDevice(ctx, writer, built, filepath.Join(dir, "store"))
		return built, fresh, done, err
	})
}
