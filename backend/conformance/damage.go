package conformance

import (
	"bytes"
	"context"
	"fmt"

	"github.com/mohanraj00/aavanam/backend/core/check"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// Damager is a Store that can plant a fault in a stored descriptor (CTX-CHK-1). It is a part of the test
// drivers only.
type Damager interface {
	Damage(store, ref string) error
}

// Damage changes the last character of `descriptor_profile` in the stored descriptor of ref, and removes the
// copy in memory. The reference, the edges and the members do not change. A storage with a removal epoch
// advances it, so a different process with the storage also drops its copies.
func Damage(store *ops.Store, ref string) (err error) {
	defer func() {
		if fault, ok := recover().(*ops.Fault); ok {
			err = fault
		}
	}()
	from, to := []byte(`"descriptor_profile":"aavanam/base/v1"`), []byte(`"descriptor_profile":"aavanam/base/v2"`)
	store.Storage.Session(context.Background()).Update(func(tx ops.Tx) {
		gate, gated := tx.(ops.RemovalGate)
		if gated {
			gate.LockRemoval()
		}
		kind, text, ok := tx.Object(ref)
		desc, formError := jsontext.Parse(text, jsontext.Strict)
		if !ok || formError != nil || !bytes.Contains(text, from) {
			err = fmt.Errorf("the %s store has no descriptor of %s to damage", store.Role, ref)
			return
		}
		object := ops.Object{Ref: ref, Kind: kind, Text: bytes.Replace(text, from, to, 1), Targets: tx.Targets(ref)}
		object.Collection, _ = check.CollectionOf(desc)
		tx.DeleteObjects([]string{ref})
		tx.PutObject(object)
		if gated {
			gate.AdvanceEpoch()
		}
	})
	store.Forget([]string{ref})
	return err
}

// Damage plants the fault in one store of the driver (Damager).
func (c *Core) Damage(name, ref string) error {
	store, err := c.store(name)
	if err != nil {
		return err
	}
	if err := Damage(store, ref); err != nil {
		return err
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, other := range c.stores { // a local output store reads the descriptors of its device store (BUN-IMP-8)
		other.Forget([]string{ref})
	}
	return nil
}
