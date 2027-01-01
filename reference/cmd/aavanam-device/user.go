package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/mohanraj00/aavanam/backend/conformance"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/user"
	"github.com/mohanraj00/aavanam/reference/userstore"
)

// userFile is the file of the user store in the directory of the driver.
const userFile = "user.sqlite"

// driver is the device driver with a user store. After `declare` of the user store profile, it has one empty user store
// with the name `user`, and a call on a different store is an error (USR-PRF-1).
type driver struct {
	*conformance.Core
	path  string
	file  *userstore.File
	store *user.Store
	ahead time.Duration
}

// drop closes the user store and deletes its file, also a file of an earlier run in the same directory.
func (d *driver) drop() error {
	d.ahead = 0
	if d.file != nil {
		err := d.file.Close()
		d.file, d.store = nil, nil
		if err != nil {
			return err
		}
	}
	for _, suffix := range []string{"", "-journal"} {
		if err := os.Remove(d.path + suffix); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func (d *driver) Reset() error {
	if err := d.drop(); err != nil {
		return err
	}
	return d.Core.Reset()
}

func (d *driver) Declare(profiles []string) error {
	if !slices.Contains(profiles, kinds.UserProfile) {
		return d.Core.Declare(profiles)
	}
	if len(profiles) != 1 {
		return fmt.Errorf("a user store declares only %s (USR-PRF-1)", kinds.UserProfile)
	}
	if err := d.drop(); err != nil {
		return err
	}
	var options userstore.Options
	if os.Getenv("AAVANAM_USER_FORM") == "sealed" { // the same vectors on the sealed form (USR-SEA-1)
		options.Key = bytes.Repeat([]byte("k"), userstore.KeySize)
	}
	file, err := userstore.Create(d.path, options)
	if err != nil {
		return err
	}
	d.file = file
	d.store = &user.Store{Storage: file, Clock: func() time.Time { return time.Now().Add(d.ahead) }}
	return nil
}

func (d *driver) Advance(seconds int64) error {
	d.ahead += time.Duration(seconds) * time.Second
	return d.Core.Advance(seconds)
}

func (d *driver) Call(name string, operation, request json.RawMessage, validate conformance.Validate) (json.RawMessage, error) {
	if (name == "user") != (d.store != nil) {
		return nil, fmt.Errorf("this driver has no store %q with the declared profile", name)
	}
	if d.store == nil {
		return d.Core.Call(name, operation, request, validate)
	}
	op, formError := jsontext.Parse(operation, jsontext.Lenient)
	if formError != nil {
		return nil, formError
	}
	return d.store.Call(context.Background(), op, request).JSON(), nil
}

func (d *driver) Fingerprint(name string) (fingerprint string, err error) {
	if name != "user" {
		return d.Core.Fingerprint(name)
	}
	if d.file == nil {
		return "", fmt.Errorf("this driver has no user store")
	}
	defer func() {
		if fault, ok := recover().(*ops.Fault); ok {
			err = fault
		}
	}()
	return d.file.Fingerprint(), nil
}

func newDriver(dir string, core *conformance.Core) *driver {
	return &driver{Core: core, path: filepath.Join(dir, userFile)}
}
