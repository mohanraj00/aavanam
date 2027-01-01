// Command aavanam-server is the backend service: one writer store with two listeners. The store is in
// PostgreSQL. With --storage mem, the store is in memory, for local runs and tests: the data is lost when the
// process stops.
//
// The read listener has the network read binding `aavanam-read/v1` (document 22): the operations that do
// not write content. It uses the loopback address unless --read-addr gives a different one (NET-TRN-5).
// The --read-socket option serves the same read API on a Unix socket in place of TCP.
//
// The write listener has each operation of the operation table, with the same paths. It is not a part of
// the binding. It is a Unix socket that only the user of the service can open, and the service has it only
// with --write-socket.
//
// With --diagnostics, the service writes one JSON line for each request and each call to the standard error output,
// and one line with the counts when it stops. The lines have no content of the store and no content of a request
// (package diagnostics).
//
// Access control is not in the scope of the specification. A deployment puts its access control in front
// of the read listener, and it controls who can open the socket.
//
// The DSN comes from the environment variable AAVANAM_PG_DSN, not from an argument, because the arguments
// of a process are visible to other users. With --storage mem, AAVANAM_PG_DSN must not be set, so one run
// has one storage. The gates, the sections, the policies and the declared
// profiles are store configuration (PUB-GAT-1, PUB-SEC-1, PUB-RCP-1, LYR-PRF-1, IDX-PRF-1). The service
// declares them at each start, before the first call. A validator of a policy is an HTTP address of the host application (api.HTTPValidator). The
// service never loads or runs a stored artifact.
//
// A read context has a life (--context-life). After its end, a call in the context gets `context_expired`,
// and the service removes the context. Thus the calls of `open_context` do not make the database larger
// with no limit in time. A limit for each caller is access control, which the deployment owns. The storage
// in memory has no such life: a read context stays until the process stops. Thus --context-life with
// --storage mem is an error.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mohanraj00/aavanam/backend/api"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/text"
	"github.com/mohanraj00/aavanam/backend/diagnostics"
	"github.com/mohanraj00/aavanam/backend/internal/read"
	"github.com/mohanraj00/aavanam/backend/internal/transfer"
	"github.com/mohanraj00/aavanam/backend/internal/write"
	"github.com/mohanraj00/aavanam/backend/pg"
)

// pairs is a flag that can occur more than one time. Each value is `name` or `name=value`.
type pairs struct {
	valued bool
	list   [][2]string
}

func (p *pairs) String() string { return fmt.Sprint(p.list) }

func (p *pairs) Set(text string) error {
	if !p.valued {
		p.list = append(p.list, [2]string{text, ""})
		return nil
	}
	// The first `=` ends the name, because the URL of a validator can have one. Thus these flags cannot
	// give a name that has `=`.
	name, value, found := strings.Cut(text, "=")
	if !found || name == "" || value == "" {
		return errors.New("the value has the form name=value")
	}
	p.list = append(p.list, [2]string{name, value})
	return nil
}

// options is the configuration of the service.
type options struct {
	storage           string
	readAddr          string
	readSocket        string
	readSocketMode    os.FileMode
	writeSocket       string
	maxBody, writeMax int64
	maxResultBytes    int64
	maxCalls          int
	vectorsCache      int64
	deadline          time.Duration
	validatorDeadline time.Duration
	contextLife       time.Duration
	diagnostics       bool
	observer          *diagnostics.Observer // nil with no --diagnostics
	gates             pairs
	requiredHeads     pairs
	sections          pairs
	profiles          pairs
	policies          pairs
}

func parse(args []string, output io.Writer) (*options, error) {
	o := &options{sections: pairs{valued: true}, requiredHeads: pairs{valued: true}, policies: pairs{valued: true}}
	flags := flag.NewFlagSet("aavanam-server", flag.ContinueOnError)
	flags.SetOutput(output)
	flags.StringVar(&o.storage, "storage", "pg", "the storage: pg (PostgreSQL at AAVANAM_PG_DSN) or mem (in memory: the data is lost when the process stops)")
	flags.StringVar(&o.readAddr, "read-addr", "127.0.0.1:8437", "the address of the read listener (NET-TRN-5)")
	flags.StringVar(&o.readSocket, "read-socket", "", "the absolute path of the Unix socket in place of the TCP read listener")
	readSocketMode := flags.String("read-socket-mode", "0600", "the octal file mode of the read socket")
	flags.StringVar(&o.writeSocket, "write-socket", "", "the path of the Unix socket of the write listener (default: no write listener)")
	flags.Int64Var(&o.maxBody, "max-body-bytes", api.DefaultMaxBodyBytes, "the limit of a request body of the read listener (NET-LIM-1)")
	flags.Int64Var(&o.maxResultBytes, "max-result-bytes", 0, "the limit of a result of the read listener in bytes (NET-LIM-3)")
	flags.IntVar(&o.maxCalls, "max-calls", api.DefaultMaxCalls, "the limit of concurrent calls of the read listener")
	flags.Int64Var(&o.writeMax, "write-max-body-bytes", 256<<20, "the limit of a request body of the write listener")
	flags.Int64Var(&o.vectorsCache, "vectors-cache-bytes", ops.DefaultVectorsCacheBytes, "the limit of the bytes of vectors payloads in memory for semantic_search, 67108864 or more (IDX-DEF-5)")
	flags.DurationVar(&o.deadline, "deadline", api.DefaultDeadline, "the deadline of one call (NET-LIM-2)")
	flags.DurationVar(&o.validatorDeadline, "validator-deadline", api.DefaultValidatorDeadline, "the deadline of a validator (PUB-RCP-4)")
	flags.DurationVar(&o.contextLife, "context-life", 24*time.Hour, "the life of a read context, or 0 for no end")
	flags.BoolVar(&o.diagnostics, "diagnostics", false, "write a diagnostic event for each request and each call to the standard error output")
	flags.Var(&o.gates, "gate", "a gated collection (PUB-GAT-1). The flag can occur more than one time")
	flags.Var(&o.requiredHeads, "require-head", "collection=other: each candidate of the collection needs a condition on the head of the other collection (PUB-REQ-1). The flag can occur more than one time")
	flags.Var(&o.profiles, "profile", "a profile that the store declares, for example aavanam/layer/v1 (LYR-PRF-1, IDX-PRF-1). The flag can occur more than one time")
	flags.Var(&o.sections, "section", "collection=serving or collection=evidence (PUB-SEC-1). The flag can occur more than one time")
	flags.Var(&o.policies, "policy", "name=URL: an acceptance policy and the HTTP address of its validator (PUB-RCP-1). The flag can occur more than one time")
	if err := flags.Parse(args); err != nil {
		return nil, err
	}
	if flags.NArg() > 0 {
		return nil, fmt.Errorf("an argument that is not a flag: %q", flags.Arg(0))
	}
	var hasReadAddr, hasReadSocket, hasReadSocketMode, hasContextLife, hasMaxResultBytes bool
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "read-addr":
			hasReadAddr = true
		case "read-socket":
			hasReadSocket = true
		case "read-socket-mode":
			hasReadSocketMode = true
		case "context-life":
			hasContextLife = true
		case "max-result-bytes":
			hasMaxResultBytes = true
		}
	})
	if o.storage != "pg" && o.storage != "mem" {
		return nil, fmt.Errorf("--storage is pg or mem, not %q", o.storage)
	}
	if o.storage == "mem" && hasContextLife {
		return nil, errors.New("--context-life needs --storage pg: the storage in memory keeps each read context until the process stops")
	}
	if hasReadSocket && o.readSocket == "" {
		return nil, errors.New("--read-socket needs a path")
	}
	if hasReadSocket && hasReadAddr {
		return nil, errors.New("use only one of --read-socket and --read-addr")
	}
	if hasReadSocketMode && !hasReadSocket {
		return nil, errors.New("--read-socket-mode needs --read-socket")
	}
	mode, err := strconv.ParseUint(*readSocketMode, 8, 9)
	if err != nil {
		return nil, errors.New("--read-socket-mode needs an octal mode from 0000 to 0777")
	}
	o.readSocketMode = os.FileMode(mode)
	if o.maxBody <= 0 || o.writeMax <= 0 || o.deadline <= 0 || o.validatorDeadline <= 0 {
		return nil, errors.New("a limit and a deadline are more than zero")
	}
	if o.maxCalls < 1 {
		return nil, errors.New("--max-calls must be at least 1")
	}
	if hasMaxResultBytes && o.maxResultBytes <= 0 {
		return nil, errors.New("--max-result-bytes must be at least 1")
	}
	if o.vectorsCache < ops.MinVectorsCacheBytes {
		return nil, fmt.Errorf("--vectors-cache-bytes is %d or more: the largest size of one vectors payload (IDX-VEC-2)", int64(ops.MinVectorsCacheBytes))
	}
	if o.contextLife < 0 {
		return nil, errors.New("the life of a read context is zero or more")
	}
	return o, nil
}

// service is the running listeners of one store.
type service struct {
	servers   []*http.Server
	listeners []net.Listener
	ReadURL   string
	failed    chan error
	stopped   chan struct{}
}

// expirer is a storage whose read contexts have a life (pg.Store).
type expirer interface {
	SetContextLife(life time.Duration)
	ExpireContexts(ctx context.Context, grace time.Duration) (int64, error)
}

var _ expirer = (*pg.Store)(nil)

// expire removes the read contexts after their life, again and again, until the service stops. The grace
// time is longer than a call, so a call in progress keeps the content list of its context. A removal that
// fails has no effect on a call: the next run does it again.
func (s *service) expire(storage expirer, every, grace time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopped:
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			_, _ = storage.ExpireContexts(ctx, grace)
			cancel()
		}
	}
}

// start declares the configuration on the store and opens the listeners.
func start(ctx context.Context, o *options, storage ops.Storage) (*service, error) {
	registry := ops.NewRegistry()
	read.Register(registry)
	text.Register(registry)
	transfer.Register(registry)
	write.Register(registry)
	store := ops.New(ops.Writer, storage, registry)
	var names []string
	for _, profile := range o.profiles.list {
		names = append(names, profile[0])
	}
	declared, known := kinds.DeclaredProfiles(names...)
	if !known {
		return nil, fmt.Errorf("the service has only these profiles: %s, %s, %s, %s", kinds.LayerProfile, kinds.IndexProfile, kinds.SignedProfile,
			kinds.FilterMetadataProfile)
	}
	store.Profiles = declared // LYR-PRF-1, IDX-PRF-1: before the first call
	store.VectorsCacheBytes = o.vectorsCache
	store.Observer = o.observer
	prepare(store)
	for _, policy := range o.policies.list {
		validate, err := api.HTTPHeadsValidator(policy[0], policy[1], o.validatorDeadline)
		if err != nil {
			return nil, fmt.Errorf("the policy %q: %w", policy[0], err)
		}
		store.AcceptHeads(policy[0], validate)
	}
	for _, gate := range o.gates.list {
		if err := store.Gate(ctx, gate[0]); err != nil {
			return nil, fmt.Errorf("the gate %q: %w", gate[0], err)
		}
	}
	for _, required := range o.requiredHeads.list {
		if err := store.RequireHeads(ctx, required[0], []string{required[1]}); err != nil {
			return nil, fmt.Errorf("the required head %q of %q: %w", required[1], required[0], err)
		}
	}
	for _, section := range o.sections.list {
		if err := store.Section(ctx, section[0], section[1]); err != nil {
			return nil, fmt.Errorf("the section of %q: %w", section[0], err)
		}
	}
	current := func() *ops.Store { return store }
	s := &service{failed: make(chan error, 2), stopped: make(chan struct{})}
	serve := func(listener net.Listener, handler http.Handler) {
		server := api.Server(handler, o.deadline)
		s.servers, s.listeners = append(s.servers, server), append(s.listeners, listener)
		go func() {
			if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
				s.failed <- err
			}
		}()
	}
	// Open both listeners before either server starts. Socket creation changes the process file mode mask.
	var readListener net.Listener
	var err error
	if o.readSocket == "" {
		readListener, err = net.Listen("tcp", o.readAddr)
	} else {
		readListener, err = listenSocket(o.readSocket, o.readSocketMode)
	}
	if err != nil {
		return nil, fmt.Errorf("the read listener: %w", err)
	}
	var writeListener net.Listener
	if o.writeSocket != "" {
		if writeListener, err = listenSocket(o.writeSocket, 0o600); err != nil {
			_ = readListener.Close()
			return nil, fmt.Errorf("the write listener: %w", err)
		}
	}
	if o.readSocket == "" {
		s.ReadURL = "http://" + readListener.Addr().String()
	}
	serve(readListener, api.Read(api.Config{Store: current, MaxBodyBytes: o.maxBody, Deadline: o.deadline,
		MaxCalls: o.maxCalls, MaxResultBytes: o.maxResultBytes}))
	if writeListener != nil {
		serve(writeListener, api.Write(api.Config{Store: current, MaxBodyBytes: o.writeMax, Deadline: o.deadline}))
	}
	if contexts, has := storage.(expirer); has && o.contextLife > 0 {
		contexts.SetContextLife(o.contextLife)
		every := o.contextLife / 4
		if every > 5*time.Minute {
			every = 5 * time.Minute
		}
		go s.expire(contexts, every, 2*o.deadline+time.Minute)
	}
	return s, nil
}

// stop closes the listeners. A call in progress has 10 seconds to end.
func (s *service) stop() {
	close(s.stopped)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for i, server := range s.servers {
		if err := server.Shutdown(ctx); err != nil {
			_ = server.Close()
		}
		_ = s.listeners[i].Close()
	}
}

// openStorage returns the storage of the options and a function that closes it. getenv reads the environment.
func openStorage(ctx context.Context, o *options, getenv func(string) (string, bool), log io.Writer) (ops.Storage, func(), error) {
	dsn, hasDSN := getenv("AAVANAM_PG_DSN")
	if o.storage == "mem" {
		if hasDSN {
			return nil, nil, errors.New("--storage mem does not use AAVANAM_PG_DSN: unset it, or use --storage pg")
		}
		fmt.Fprintln(log, "aavanam-server: the storage is in memory: the data is lost when the process stops")
		return memstore.New(), func() {}, nil
	}
	opening, done := context.WithTimeout(ctx, 30*time.Second)
	defer done()
	database, err := pg.Open(opening, dsn)
	if err != nil {
		return nil, nil, err
	}
	return database, database.Close, nil
}

// observe starts the observer of --diagnostics. It returns a function that writes the last events and the counts.
func observe(o *options, log io.Writer) func() {
	if !o.diagnostics {
		return func() {}
	}
	observer := diagnostics.New(diagnostics.JSONLines(log), 0)
	o.observer = observer
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if observer.Close(ctx) == nil { // after the last event, so two lines never mix
			_ = json.NewEncoder(log).Encode(observer.Snapshot())
		}
	}
}

// run starts the service and stops it at the end of ctx.
func run(ctx context.Context, args []string, log io.Writer) error {
	o, err := parse(args, log)
	if err != nil {
		return err
	}
	storage, closeStorage, err := openStorage(ctx, o, os.LookupEnv, log)
	if err != nil {
		return err
	}
	defer closeStorage()
	defer observe(o, log)()
	s, err := start(ctx, o, storage)
	if err != nil {
		return err
	}
	defer s.stop()
	if o.readSocket == "" {
		fmt.Fprintln(log, "aavanam-server: the read listener is at", s.ReadURL)
	} else {
		fmt.Fprintln(log, "aavanam-server: the read listener is on Unix socket", o.readSocket)
	}
	select {
	case <-ctx.Done():
		return nil
	case err := <-s.failed:
		return err
	}
}

// entry is the function of the command. The conformance driver of the server replaces it (conform_driver.go).
var entry = func(args []string) error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return run(ctx, args, os.Stderr)
}

func main() {
	if err := entry(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(2)
		}
		fmt.Fprintln(os.Stderr, "aavanam-server:", err)
		os.Exit(1)
	}
}
