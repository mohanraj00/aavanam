package main

import (
	"bytes"
	"os"
	"path/filepath"

	"github.com/mohanraj00/aavanam/backend/conformance"
	"github.com/mohanraj00/aavanam/reference/userstore"
)

// userFile is the file of the user store in the directory of the driver.
const userFile = "user.sqlite"

// newDriver returns the device driver with a user store in one file.
func newDriver(dir string, core *conformance.Core) *conformance.UserDriver {
	path := filepath.Join(dir, userFile)
	var file *userstore.File
	return &conformance.UserDriver{
		Core: core,
		New: func() (conformance.UserBacking, error) {
			var options userstore.Options
			if os.Getenv("AAVANAM_USER_FORM") == "sealed" { // the same vectors on the sealed form (USR-SEA-1)
				options.Key = bytes.Repeat([]byte("k"), userstore.KeySize)
			}
			made, err := userstore.Create(path, options)
			if err != nil {
				return nil, err
			}
			file = made
			return file, nil
		},
		// Drop closes the user store and deletes its file, also a file of an earlier run in the same directory.
		Drop: func() error {
			if file != nil {
				err := file.Close()
				file = nil
				if err != nil {
					return err
				}
			}
			for _, suffix := range []string{"", "-journal"} {
				if err := os.Remove(path + suffix); err != nil && !os.IsNotExist(err) {
					return err
				}
			}
			return nil
		},
	}
}
