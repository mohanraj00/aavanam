//go:build aavanam_conform

// This file is the conformance driver of the server. Build it with `go build -tags aavanam_conform`. The
// command without the tag does not have it.
//
// The driver has the line protocol of package conformance, as aavanam-conform has. But each call goes to a
// service of this command with --storage mem, with its listeners: a write goes to the write socket, and the
// read listener is the `read_url` of the first line. The driver gives the profiles, the gates, the sections
// and the policies to the service as flags. The validator address of each policy is an HTTP listener of the
// driver, which asks the adapter over the line protocol. The flags of a service apply at its start. Thus the
// driver starts a new service on a new store at the first call or fingerprint after a reset.
//
// Three parts do not use a listener. The driver reads the fingerprint from the storage in memory, plants a fault
// in a stored descriptor (CTX-CHK-1), and moves the store clock with prepare (CTX-LIF-2). The command without the tag has a prepare that changes
// nothing (prepare_default.go), so it has no setter of the store clock. The service has no listener for
// the raw form of a bundle (BUN-RAW-4), so a raw import fails. backend/conformance/server-mem-skip.txt names
// each vector that this driver does not pass, with the reason.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mohanraj00/aavanam/backend/conformance"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

func init() { entry = conformMain }

// ahead is the time that the store clock is ahead of the system clock, in nanoseconds (CTX-LIF-2).
var ahead atomic.Int64

// live is the store of the service that runs, for the planted faults of the driver.
var live atomic.Pointer[ops.Store]

// prepare gives the store of each service the clock of the driver.
func prepare(store *ops.Store) {
	live.Store(store)
	store.Clock = func() time.Time { return time.Now().Add(time.Duration(ahead.Load())) }
}

// served is a conformance.Store on a service of this command with --storage mem. It has only the writer
// store. The device store is a different driver.
type served struct {
	folder    string // the folder of the write socket
	readAddr  string // the address of the read listener: each service uses the same port
	validator string // the URL of the validator listener of the driver

	profiles []string
	gates    []string
	required [][2]string
	sections [][2]string
	policies []string

	storage *memstore.Store
	service *service
	client  *http.Client

	mu       sync.Mutex
	validate conformance.Validate // the validator connection of the call in progress
	failure  error                // a failure of the validator connection in the call in progress
}

func conformMain(args []string) error {
	if len(args) > 0 {
		return errors.New("the conformance driver of the server has no arguments")
	}
	folder, err := os.MkdirTemp("", "avs")
	if err != nil {
		return err
	}
	defer os.RemoveAll(folder)
	// The loopback address and a port that the system gives (NET-TRN-5). The driver closes the port, and each
	// service opens it again, because the adapter reads the read URL only from the first line.
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	s := &served{folder: folder, readAddr: reserved.Addr().String()}
	_ = reserved.Close()
	validators, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	server := &http.Server{Handler: http.HandlerFunc(s.decide), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = server.Serve(validators) }()
	defer server.Close()
	s.validator = "http://" + validators.Addr().String() + "/"
	defer s.stop()
	if err := s.Reset(); err != nil {
		return err
	}
	return conformance.Serve(os.Stdin, os.Stdout, s, conformance.Hello{Ready: true, ReadURL: "http://" + s.readAddr})
}

// stop stops the service, if one runs.
func (s *served) stop() {
	if s.service != nil {
		s.service.stop()
		s.client.CloseIdleConnections()
		s.service, s.client = nil, nil
	}
}

// running starts the service with the configuration of the driver, if no service runs.
func (s *served) running() error {
	if s.service != nil {
		return nil
	}
	socket := filepath.Join(s.folder, "w.sock")
	args := []string{"--storage", "mem", "--read-addr", s.readAddr, "--write-socket", socket}
	for _, profile := range s.profiles {
		args = append(args, "--profile", profile)
	}
	for _, gate := range s.gates {
		args = append(args, "--gate", gate)
	}
	for _, required := range s.required {
		args = append(args, "--require-head", required[0]+"="+required[1])
	}
	for _, section := range s.sections {
		args = append(args, "--section", section[0]+"="+section[1])
	}
	for _, policy := range s.policies {
		args = append(args, "--policy", policy+"="+s.validator+url.PathEscape(policy))
	}
	o, err := parse(args, io.Discard)
	if err != nil {
		return err
	}
	service, err := start(context.Background(), o, s.storage)
	if err != nil {
		return err
	}
	s.service = service
	s.client = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	return nil
}

// fresh stops the service and makes an empty store with no policy, gate or section.
func (s *served) fresh(profiles []string) {
	s.stop()
	s.profiles, s.gates, s.required, s.sections, s.policies = profiles, nil, nil, nil, nil
	s.storage = memstore.New()
}

// configure refuses a change of the configuration while a service runs: the flags apply at its start.
func (s *served) configure() error {
	if s.service != nil {
		return errors.New("the server takes its configuration at start, before the first call")
	}
	return nil
}

// Reset makes the store empty, with no profile, policy, gate or section. The store clock is the system clock.
func (s *served) Reset() error {
	ahead.Store(0)
	s.fresh(nil)
	return nil
}

// Declare makes the store empty, and the next service declares the profiles (LYR-PRF-1, IDX-PRF-1).
func (s *served) Declare(profiles []string) error {
	if _, ok := kinds.DeclaredProfiles(profiles...); !ok {
		return fmt.Errorf("the server does not have each profile of %v", profiles)
	}
	s.fresh(profiles)
	return nil
}

func jsonText(raw json.RawMessage, what string) (string, error) {
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", fmt.Errorf("%s is a JSON string", what)
	}
	return value, nil
}

func (s *served) Accept(policy json.RawMessage) error {
	name, err := jsonText(policy, "a policy name")
	if err != nil {
		return err
	}
	if err := s.configure(); err != nil {
		return err
	}
	s.policies = append(s.policies, name)
	return nil
}

func (s *served) Gate(collection json.RawMessage) error {
	name, err := jsonText(collection, "a gated collection")
	if err != nil {
		return err
	}
	if err := s.configure(); err != nil {
		return err
	}
	s.gates = append(s.gates, name)
	return nil
}

// RequireHeads declares required names with the flag --require-head (conformance.HeadsRequirer).
func (s *served) RequireHeads(collection, names json.RawMessage) error {
	target, required, err := conformance.RequiredNames(collection, names)
	if err != nil {
		return err
	}
	if err := s.configure(); err != nil {
		return err
	}
	for _, name := range required {
		s.required = append(s.required, [2]string{target, name})
	}
	return nil
}

func (s *served) Section(collection, section json.RawMessage) error {
	collectionName, err := jsonText(collection, "a collection")
	if err != nil {
		return err
	}
	sectionName, err := jsonText(section, "a section")
	if err != nil {
		return err
	}
	if err := s.configure(); err != nil {
		return err
	}
	s.sections = append(s.sections, [2]string{collectionName, sectionName})
	return nil
}

// Advance moves the store clock forward (CTX-LIF-2).
func (s *served) Advance(seconds int64) error {
	ahead.Add(seconds * int64(time.Second))
	return nil
}

func writer(store string) error {
	if store != "writer" {
		return fmt.Errorf("the conformance driver of the server has only the writer store, not %q", store)
	}
	return nil
}

// Call sends one operation to the write socket of the service. The request text goes to the service with no
// decode.
func (s *served) Call(store string, operation, request json.RawMessage, validate conformance.Validate) (json.RawMessage, error) {
	if err := writer(store); err != nil {
		return nil, err
	}
	name, err := jsonText(operation, "an operation name")
	if err != nil {
		return nil, err
	}
	if err := s.running(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.validate, s.failure = validate, nil
	s.mu.Unlock()
	response, err := s.client.Post("http://socket/v1/op/"+url.PathEscape(name), "application/json", bytes.NewReader(request))
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	s.mu.Lock()
	failure := s.failure
	s.validate, s.failure = nil, nil
	s.mu.Unlock()
	switch {
	case failure != nil:
		return nil, failure
	case err != nil:
		return nil, err
	case response.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("the write socket gave HTTP %d for %s", response.StatusCode, name)
	}
	return body, nil
}

// decide is the validator listener of the driver (api.HTTPValidator). It asks the adapter over the
// connection of the call in progress. A decision of no answer, or a failure, gives HTTP 503: the service
// then has no answer (PUB-RCP-4).
func (s *served) decide(w http.ResponseWriter, r *http.Request) {
	var call struct {
		Policy, Candidate, Receipt, Activation json.RawMessage
		ExpectedHeads                          json.RawMessage `json:"expected_heads"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&call); err != nil {
		http.Error(w, "the body is not a validator call", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.validate == nil {
		http.Error(w, "no call is in progress", http.StatusServiceUnavailable)
		return
	}
	decision, heads, err := s.validate(call.Policy, call.Candidate, call.Receipt, call.Activation, call.ExpectedHeads)
	switch {
	case err != nil:
		s.failure = err
	case decision == conformance.Accepted:
		if len(heads) == 0 {
			heads = json.RawMessage("null")
		}
		_, _ = fmt.Fprintf(w, `{"accepted":true,"heads":%s}`, heads)
		return
	case decision == conformance.Rejected:
		_, _ = w.Write([]byte(`{"accepted":false}`))
		return
	}
	http.Error(w, "no answer", http.StatusServiceUnavailable)
}

// Fingerprint reads the fingerprint of the storage in memory of the service.
func (s *served) Fingerprint(store string) (fingerprint string, err error) {
	if err := writer(store); err != nil {
		return "", err
	}
	if err := s.running(); err != nil {
		return "", err
	}
	defer func() {
		if fault, ok := recover().(*ops.Fault); ok {
			err = fault
		}
	}()
	return s.storage.Fingerprint(), nil
}

// Damage plants a fault in a stored descriptor (conformance.Damager).
func (s *served) Damage(store, ref string) error {
	if err := writer(store); err != nil {
		return err
	}
	if err := s.running(); err != nil {
		return err
	}
	return conformance.Damage(live.Load(), ref)
}

// RawBundle returns a raw form of a bundle (BUN-RAW-3). It reads no store.
func (s *served) RawBundle(bundle json.RawMessage) ([]byte, error) {
	return (&conformance.Core{}).RawBundle(bundle)
}

// ImportRaw fails: the service has no listener for the raw form of a bundle (BUN-RAW-4).
func (s *served) ImportRaw(string, []byte, conformance.Validate) (json.RawMessage, error) {
	return nil, errors.New("the server has no listener for the raw form of a bundle (BUN-RAW-4)")
}
