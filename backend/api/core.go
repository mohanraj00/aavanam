package api

import (
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/text"
	"github.com/mohanraj00/aavanam/backend/internal/read"
	"github.com/mohanraj00/aavanam/backend/internal/transfer"
	"github.com/mohanraj00/aavanam/backend/internal/write"
)

// Registry returns a new registry with each operation of the core: the operations of the operation table
// of document 03 and of the operation tables of the profiles. Each call returns a different registry.
//
// An application that embeds the store gives the registry and a storage to ops.New. For example, a writer
// store on PostgreSQL is ops.New(ops.Writer, storage, api.Registry()), with a storage from pg.Open. The
// operations of a profile run only on a store that declares the profile (ops.Store.Profiles).
func Registry() *ops.Registry {
	r := ops.NewRegistry()
	read.Register(r)
	text.Register(r)
	transfer.Register(r)
	write.Register(r)
	return r
}
