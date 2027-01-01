// Command aavanam-conform is the conformance driver of the backend. It connects the Python vector runner
// to the writer store over the line protocol of package conformance.
//
// The storage `pg` is the Go core on PostgreSQL, with the DSN of AAVANAM_PG_DSN. A reset removes each row
// of the database, and the command `restore` replaces its schema, so the DSN must name a database for tests only. The storage `mem` is the Go core on a
// storage in memory. The storage `null` refuses each call.
//
// With the storage `pg` or `mem`, the driver has a user store (document 28) after `declare` of its profile. In PostgreSQL,
// this store is in the schema aavanam_user of the same database.
//
// With the storage `pg` or `mem`, the driver also has the network read binding of the writer store
// (document 22) on a port of the loopback address. Its first line gives the address as `read_url`.
//
// With -write-socket, the driver also has the write listener of the writer store on a Unix socket, with the
// paths, the request bodies and the result envelopes of the write socket of aavanam-server. The example
// examples/write_service uses it, so its test needs no PostgreSQL. The driver sets the mode of the socket to
// 0600 after the bind. Thus put the socket in a directory that only the user of the driver can open.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mohanraj00/aavanam/backend/api"
	"github.com/mohanraj00/aavanam/backend/conformance"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/pg"
	"github.com/mohanraj00/aavanam/backend/userpg"
)

// load replaces the content of the test database with the statements of a dump: the schema and the rows
// that an earlier release wrote (MIG-VER-1). It removes the schema `public` with each table first. The dump
// sets values of its session, so load runs it on a connection of its own.
func load(ctx context.Context, dsn, dump string) error {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return fmt.Errorf("PostgreSQL does not answer: %w", err)
	}
	defer conn.Close(context.WithoutCancel(ctx))
	// The simple protocol sends many statements in one message. The check of a dump reads a backslash in a
	// string as a usual character, so this connection sets that rule for strings (conformance.CheckDump).
	if _, err := conn.Exec(ctx, `DROP SCHEMA IF EXISTS public CASCADE; CREATE SCHEMA public; SET standard_conforming_strings = on`, pgx.QueryExecModeSimpleProtocol); err != nil {
		return fmt.Errorf("cannot remove the schema of the database: %w", err)
	}
	if _, err := conn.Exec(ctx, dump, pgx.QueryExecModeSimpleProtocol); err != nil {
		return fmt.Errorf("the dump did not load: %w", err)
	}
	return nil
}

// stored gives the function that makes the store of the driver from a dump. The stored form of this storage
// is a dump of a database that an earlier release wrote. The open after the load applies the schema changes
// that the dump does not have (MIG-VER-1, MIG-STG-1). database is the pool of the driver, which the function
// replaces.
func stored(dsn string, database **pg.Store) func(path string) (map[string]conformance.Backing, error) {
	return func(path string) (map[string]conformance.Backing, error) {
		dump, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		// The check comes before each use of the database. Thus a refused dump changes nothing (issue #179).
		if err := conformance.CheckDump(string(dump)); err != nil {
			return nil, fmt.Errorf("the dump has a statement that is not permitted: %w", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		(*database).Close() // the load removes each table, so no connection of the pool stays open
		err = load(ctx, dsn, string(dump))
		opened := *database
		if err == nil {
			opened, err = pg.Open(ctx, dsn)
		}
		if err != nil {
			// The database has no schema, or a part of one. It gets an empty schema again, so that the
			// next reset finds its tables. Only the vector of this command fails.
			failure := load(ctx, dsn, `SELECT 1`)
			if failure == nil {
				opened, failure = pg.Open(ctx, dsn)
			}
			if failure != nil {
				fmt.Fprintln(os.Stderr, "aavanam-conform: the database does not open after a restore that failed:", failure)
				os.Exit(2)
			}
			*database = opened
			return nil, err
		}
		*database = opened
		return map[string]conformance.Backing{"writer": *database}, nil
	}
}

// userName is the name of the user store of the driver in the database.
const userName = "aavanam-conform"

func openUsers(dsn string) (*userpg.Database, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return userpg.Open(ctx, dsn)
}

// usersOn returns the driver with a user store in the database. The driver removes only the user store with its own name.
func usersOn(database *userpg.Database, core *conformance.Core) *conformance.UserDriver {
	return &conformance.UserDriver{Core: core,
		New: func() (conformance.UserBacking, error) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			store, err := database.Create(ctx, userName)
			if err != nil {
				return nil, err
			}
			return store, nil
		},
		Drop: func() error {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := database.Delete(ctx, userName); err != nil && !errors.Is(err, userpg.ErrNoStore) {
				return err
			}
			return nil
		}}
}

func main() {
	fallback := os.Getenv("AAVANAM_STORAGE")
	if fallback == "" {
		fallback = "pg"
	}
	storage := flag.String("storage", fallback, "the storage: pg, mem or null (default: AAVANAM_STORAGE, then pg)")
	writeSocket := flag.String("write-socket", "", "the absolute path of a Unix socket for the write listener of the writer store (storage pg or mem)")
	flag.Parse()
	debug := os.Getenv("AAVANAM_DEBUG") != ""
	var store conformance.Store
	var core *conformance.Core
	var users *conformance.UserDriver
	switch *storage {
	case "null":
		store = conformance.Null{}
	case "mem":
		core = &conformance.Core{Debug: debug, Open: func() (map[string]conformance.Backing, error) {
			device := memstore.New()
			return map[string]conformance.Backing{"writer": memstore.New(), "device": device, "output": device.Output()}, nil
		}}
		users = &conformance.UserDriver{Core: core, Drop: func() error { return nil },
			New: func() (conformance.UserBacking, error) { return memstore.NewUser(), nil }}
	case "pg":
		dsn := os.Getenv("AAVANAM_PG_DSN")
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		database, err := pg.Open(ctx, dsn)
		cancel()
		if err != nil {
			fmt.Fprintln(os.Stderr, "aavanam-conform:", err)
			os.Exit(2)
		}
		defer func() { database.Close() }()
		core = &conformance.Core{Debug: debug, Open: func() (map[string]conformance.Backing, error) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			return map[string]conformance.Backing{"writer": database}, database.Truncate(ctx)
		}}
		core.Stored = stored(dsn, &database)
		userDatabase, err := openUsers(dsn)
		if err != nil {
			fmt.Fprintln(os.Stderr, "aavanam-conform:", err)
			os.Exit(2)
		}
		defer userDatabase.Close()
		users = usersOn(userDatabase, core)
	default:
		fmt.Fprintf(os.Stderr, "aavanam-conform: unknown storage %q\n", *storage)
		os.Exit(2)
	}
	if users != nil {
		store = users
	}
	if err := store.Reset(); err != nil {
		fmt.Fprintln(os.Stderr, "aavanam-conform:", err)
		os.Exit(2)
	}
	hello := conformance.Hello{Ready: true}
	if core != nil {
		// The loopback address and a port that the system gives (NET-TRN-5). The listener has only the
		// operations of the read binding.
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			fmt.Fprintln(os.Stderr, "aavanam-conform:", err)
			os.Exit(2)
		}
		server := api.Server(api.Read(api.Config{Store: core.Writer}), 0)
		go func() { _ = server.Serve(listener) }()
		defer server.Close()
		hello.ReadURL = "http://" + listener.Addr().String()
	}
	if *writeSocket != "" {
		writes, err := listenWrites(*writeSocket, core)
		if err != nil {
			fmt.Fprintln(os.Stderr, "aavanam-conform:", err)
			os.Exit(2)
		}
		defer writes.Close()
	}
	if err := conformance.Serve(os.Stdin, os.Stdout, store, hello); err != nil {
		fmt.Fprintln(os.Stderr, "aavanam-conform:", err)
		os.Exit(1)
	}
}

// listenWrites serves each operation of the operation table of the writer store on a Unix socket (api.Write).
func listenWrites(path string, core *conformance.Core) (*http.Server, error) {
	if core == nil {
		return nil, fmt.Errorf("-write-socket needs the storage pg or mem")
	}
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("the path of the write socket must be absolute: %q", path)
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		listener.Close()
		return nil, err
	}
	server := api.Server(api.Write(api.Config{Store: core.Writer}), 0)
	go func() { _ = server.Serve(listener) }()
	return server, nil
}
