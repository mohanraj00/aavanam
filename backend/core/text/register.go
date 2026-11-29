// Package text has the deterministic text search of document 20 and the tokens of its index.
//
// This package is exported only for the use of the module reference of this project. It is experimental,
// and the Go promise of a v1 tag does not apply to it (docs/COMPATIBILITY.md).
package text

import "github.com/mohanraj00/aavanam/backend/core/ops"

// Register adds the operations of this package and the indexer of the text tokens to a registry.
func Register(r *ops.Registry) {
	r.Handle("search_text", SearchText)
	r.OnBytes(Index)
}
