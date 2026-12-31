package conformance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mohanraj00/aavanam/backend/api"
	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/internal/transfer"
)

// Registry returns a registry with each operation of the core. It is api.Registry, so the driver and an
// application that embeds the store have the same operations.
func Registry() *ops.Registry { return api.Registry() }

// Backing is the storage of one store of a driver.
type Backing interface {
	ops.Storage
	// Fingerprint returns a digest of the content, the catalog and the producer records. Two equal stores
	// have equal fingerprints. The read contexts and the derived data have no effect on it.
	Fingerprint() string
}

// Core is a Store of the line protocol over the Go core. Each name of the protocol (`writer`, `device`,
// `output`) is one store with the role of that name.
type Core struct {
	// Open makes the empty storage of each store of the driver. Reset calls it.
	Open func() (map[string]Backing, error)
	// Stored makes the storage of each store from a stored form that an earlier release wrote (MIG-VER-1).
	// A driver whose storage has no stored form leaves it nil.
	Stored func(path string) (map[string]Backing, error)
	// StoredReadOnly opens the stored form of a device store in read-only mode (BUN-RO-1).
	StoredReadOnly func(path string) (map[string]Backing, error)
	// Debug lets a defect of an operation stop the driver, in place of `storage_error`.
	Debug bool

	mu       sync.RWMutex // the read binding of a driver reads the stores from a different goroutine
	stores   map[string]*ops.Store
	backings map[string]Backing
	declared kinds.Profiles // the profiles that each store declares
	validate Validate       // the validator connection of the call in progress
	failure  error          // a failure of the validator connection in the call in progress
	ahead    atomic.Int64   // the time that the clock of each store is ahead of the system clock, in nanoseconds
}

// Reset makes each store empty, with no policy, gate or section. Each store declares no profile, and the
// clock of each store is the system clock.
func (c *Core) Reset() error {
	c.ahead.Store(0)
	return c.open(nil)
}

// Advance moves the clock of each store forward (CTX-LIF-2).
func (c *Core) Advance(seconds int64) error {
	c.ahead.Add(seconds * int64(time.Second))
	return nil
}

// Declare makes each store empty, and each store declares the profiles (LYR-PRF-1, IDX-PRF-1). A store
// declares its profiles before its first call, so the driver makes new stores.
func (c *Core) Declare(profiles []string) error {
	declared, ok := kinds.DeclaredProfiles(profiles...)
	if !ok {
		return fmt.Errorf("this driver does not have each profile of %v", profiles)
	}
	return c.open(declared)
}

func (c *Core) open(declared kinds.Profiles) error {
	backings, err := c.Open()
	if err != nil {
		return err
	}
	c.use(backings, declared)
	return nil
}

// Restore makes each store from the stored form at path, with the profiles of the last Reset or Declare.
// It returns false if the driver has no stored form (Restorer).
func (c *Core) Restore(path string) (bool, error) {
	return c.restore(path, c.Stored)
}

// RestoreReadOnly makes each store from the stored form at path in read-only mode (BUN-RO-1).
func (c *Core) RestoreReadOnly(path string) (bool, error) {
	return c.restore(path, c.StoredReadOnly)
}

func (c *Core) restore(path string, open func(string) (map[string]Backing, error)) (bool, error) {
	if open == nil {
		return false, nil
	}
	backings, err := open(path)
	if err != nil {
		return false, err
	}
	c.mu.RLock()
	declared := c.declared
	c.mu.RUnlock()
	c.use(backings, declared)
	return true, nil
}

// use makes the stores of the driver on the given storage.
func (c *Core) use(backings map[string]Backing, declared kinds.Profiles) {
	registry := Registry()
	stores := map[string]*ops.Store{}
	for name, backing := range backings {
		store := ops.New(ops.Role(name), backing, registry)
		store.Debug = c.Debug
		store.Clock = func() time.Time { return time.Now().Add(time.Duration(c.ahead.Load())) }
		store.Profiles = declared
		stores[name] = store
	}
	if device, ok := stores["device"]; ok {
		device.Output = stores["output"] // BUN-IMP-7
	}
	c.mu.Lock()
	c.backings, c.stores, c.declared = backings, stores, declared
	c.mu.Unlock()
}

func (c *Core) store(name string) (*ops.Store, error) {
	c.mu.RLock()
	store, ok := c.stores[name]
	c.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("this driver has no store %q", name)
	}
	return store, nil
}

// Writer returns the writer store of the driver, for its network read binding. Call Reset before it.
func (c *Core) Writer() *ops.Store {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.stores["writer"]
}

// value reads one JSON value of the protocol with no repair.
func value(raw json.RawMessage) (jsontext.Value, error) {
	v, formError := jsontext.Parse(raw, jsontext.Lenient)
	if formError != nil {
		return jsontext.Value{}, fmt.Errorf("a value of the protocol is not JSON: %s", formError.Codes[0])
	}
	return v, nil
}

func name(raw json.RawMessage, what string) (string, error) {
	v, err := value(raw)
	if err != nil {
		return "", err
	}
	if v.Kind != jsontext.String {
		return "", fmt.Errorf("%s is not a string", what)
	}
	return v.Str, nil
}

// Call runs one operation on one store. The request text goes to the core with no decode.
func (c *Core) Call(storeName string, operation, request json.RawMessage, validate Validate) (json.RawMessage, error) {
	store, err := c.store(storeName)
	if err != nil {
		return nil, err
	}
	op, err := value(operation)
	if err != nil {
		return nil, err
	}
	c.validate, c.failure = validate, nil
	envelope := store.Call(context.Background(), op, request)
	if c.failure != nil {
		return nil, c.failure
	}
	return envelope.JSON(), nil
}

// ImportRaw runs the operation `import` on one store with a raw bundle in place of the request (BUN-RAW-4).
func (c *Core) ImportRaw(storeName string, raw []byte, validate Validate) (json.RawMessage, error) {
	store, err := c.store(storeName)
	if err != nil {
		return nil, err
	}
	c.validate, c.failure = validate, nil
	envelope := store.ImportRaw(context.Background(), bytes.NewReader(raw))
	if c.failure != nil {
		return nil, c.failure
	}
	return envelope.JSON(), nil
}

// RawBundle returns a raw form of a bundle (BUN-RAW-3). It reads no store.
func (c *Core) RawBundle(bundle json.RawMessage) ([]byte, error) {
	v, err := value(bundle)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := transfer.WriteRaw(&out, v); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Fingerprint returns the fingerprint of one store.
func (c *Core) Fingerprint(storeName string) (fingerprint string, err error) {
	backing, ok := c.backings[storeName]
	if !ok {
		return "", fmt.Errorf("this driver has no store %q", storeName)
	}
	defer func() {
		if fault, ok := recover().(*ops.Fault); ok {
			err = fault
		}
	}()
	return backing.Fingerprint(), nil
}

func text1(s string) json.RawMessage { return canon.AppendString(nil, s) }

// Accept registers a policy on each store. Its validator asks the adapter over the connection of the call.
func (c *Core) Accept(policy json.RawMessage) error {
	policyName, err := name(policy, "a policy name")
	if err != nil {
		return err
	}
	for _, store := range c.stores {
		store.AcceptHeads(policyName, func(_ context.Context, candidate, receipt, activation string, condition map[string]string) (ops.Decision, map[string]string) {
			act := json.RawMessage("null")
			if activation != "" {
				act = text1(activation)
			}
			decision, read, err := c.validate(policy, text1(candidate), text1(receipt), act, conditionText(condition))
			heads, headsError := headsOf(read)
			if err = errors.Join(err, headsError); err != nil {
				c.failure = err
				return ops.NoAnswer, nil
			}
			switch decision {
			case Accepted:
				return ops.Accepted, heads
			case NoAnswer:
				return ops.NoAnswer, nil
			}
			return ops.Rejected, nil
		})
	}
	return nil
}

// Gate declares a gated collection on each store (PUB-GAT-1).
func (c *Core) Gate(collection json.RawMessage) error {
	collectionName, err := name(collection, "a gated collection")
	if err != nil {
		return err
	}
	for _, store := range c.stores {
		if err := store.Gate(context.Background(), collectionName); err != nil {
			return err
		}
	}
	return nil
}

// conditionText returns the JSON text of a condition, or no bytes for no condition (PUB-RCP-5).
func conditionText(condition map[string]string) json.RawMessage {
	if condition == nil {
		return nil
	}
	heads := make([]ops.ExpectedHead, 0, len(condition))
	for collection, head := range condition {
		heads = append(heads, ops.ExpectedHead{Collection: collection, Head: head})
	}
	return ops.ConditionText(heads)
}

// headsOf reads the heads of an answer of the adapter. No bytes and null are no heads.
func headsOf(text json.RawMessage) (map[string]string, error) {
	if len(text) == 0 || string(text) == "null" {
		return nil, nil
	}
	value, formError := jsontext.Parse(text, jsontext.Strict)
	if formError != nil || !ops.IsCondition(value) {
		return nil, errors.New("the heads of a validator are an object from a collection name to a reference or null")
	}
	out := map[string]string{}
	for _, h := range ops.HeadsOf(value) {
		out[h.Collection] = h.Head
	}
	return out, nil
}

// RequireHeads declares the required names of a target collection on each store (PUB-REQ-1).
func (c *Core) RequireHeads(collection, names json.RawMessage) error {
	target, required, err := RequiredNames(collection, names)
	if err != nil {
		return err
	}
	for _, store := range c.stores {
		if err := store.RequireHeads(context.Background(), target, required); err != nil {
			return err
		}
	}
	return nil
}

// Section declares the section of a collection on the writer store (PUB-SEC-1).
func (c *Core) Section(collection, section json.RawMessage) error {
	collectionName, err := name(collection, "a collection")
	if err != nil {
		return err
	}
	sectionName, err := name(section, "a section")
	if err != nil {
		return err
	}
	store, err := c.store("writer")
	if err != nil {
		return err
	}
	return store.Section(context.Background(), collectionName, sectionName)
}
