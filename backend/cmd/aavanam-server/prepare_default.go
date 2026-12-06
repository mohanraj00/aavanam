//go:build !aavanam_conform

package main

import "github.com/mohanraj00/aavanam/backend/core/ops"

// prepare changes nothing in the store of the command. The conformance driver of the server has a different
// prepare (conform_driver.go, build tag aavanam_conform).
func prepare(*ops.Store) {}
