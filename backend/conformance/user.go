package conformance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/user"
)

// UserBacking is the storage of one user store of a driver.
type UserBacking interface {
	user.Storage
	// Fingerprint returns a digest of the full logical state. The writer role is not a part of it (USR-ID-3).
	Fingerprint() string
}

// UserDriver is a Core with a user store. After `declare` of the user store profile, it has one empty user store with the
// name `user`, and a call on a different store is an error (USR-PRF-1).
type UserDriver struct {
	*Core
	// New makes an empty user store. The driver calls Drop before it.
	New func() (UserBacking, error)
	// Drop removes the user store of the driver, if there is one.
	Drop func() error

	backing UserBacking
	user    *user.Store
}

func (d *UserDriver) drop() error {
	d.backing, d.user = nil, nil
	return d.Drop()
}

// Reset makes each store empty. After it, the driver has no user store.
func (d *UserDriver) Reset() error {
	if err := d.drop(); err != nil {
		return err
	}
	return d.Core.Reset()
}

// Declare makes an empty user store for the user store profile. For other profiles, it is the Declare of Core.
func (d *UserDriver) Declare(profiles []string) error {
	if !slices.Contains(profiles, kinds.UserProfile) {
		return d.Core.Declare(profiles)
	}
	if len(profiles) != 1 {
		return fmt.Errorf("a user store declares only %s (USR-PRF-1)", kinds.UserProfile)
	}
	if err := d.drop(); err != nil {
		return err
	}
	backing, err := d.New()
	if err != nil {
		return err
	}
	d.ahead.Store(0)
	d.backing = backing
	d.user = &user.Store{Storage: backing, Debug: d.Debug, Clock: func() time.Time { return time.Now().Add(time.Duration(d.ahead.Load())) }}
	return nil
}

// Call runs one operation on one store.
func (d *UserDriver) Call(name string, operation, request json.RawMessage, validate Validate) (json.RawMessage, error) {
	if (name == "user") != (d.user != nil) {
		return nil, fmt.Errorf("this driver has no store %q with the declared profile", name)
	}
	if d.user == nil {
		return d.Core.Call(name, operation, request, validate)
	}
	op, err := value(operation)
	if err != nil {
		return nil, err
	}
	return d.user.Call(context.Background(), op, request).JSON(), nil
}

// Fingerprint returns the fingerprint of one store.
func (d *UserDriver) Fingerprint(name string) (fingerprint string, err error) {
	if name != "user" {
		return d.Core.Fingerprint(name)
	}
	if d.backing == nil {
		return "", errors.New("this driver has no user store")
	}
	defer func() {
		if fault, ok := recover().(*ops.Fault); ok {
			err = fault
		}
	}()
	return d.backing.Fingerprint(), nil
}
