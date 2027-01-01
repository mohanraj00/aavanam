// Command server measures the time that the observer adds to a request of the backend (package observer). The storage
// is the storage in memory, or PostgreSQL if AAVANAM_PG_DSN is set. The run removes each row of that database.
package main

import (
	"context"
	"os"

	"github.com/mohanraj00/aavanam/backend/bench/observer"
	"github.com/mohanraj00/aavanam/backend/bench/synth"
	"github.com/mohanraj00/aavanam/backend/conformance"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/pg"
)

func main() {
	dsn, storage := os.Getenv("AAVANAM_PG_DSN"), "mem"
	if dsn != "" {
		storage = "pg"
	}
	observer.Main(storage, true, func(ctx context.Context, _ string) (*synth.Store, func() *ops.Store, func(), error) {
		var backing ops.Storage = memstore.New()
		done := func() {}
		if dsn != "" {
			database, err := pg.Open(ctx, dsn)
			if err != nil {
				return nil, nil, nil, err
			}
			if err := database.Truncate(ctx); err != nil {
				database.Close()
				return nil, nil, nil, err
			}
			backing, done = database, database.Close
		}
		fresh := func() *ops.Store { return ops.New(ops.Writer, backing, conformance.Registry()) }
		shape, _ := synth.ShapeOf("S0")
		built, err := synth.Build(ctx, fresh(), shape, observer.Seed)
		return built, fresh, done, err
	})
}
