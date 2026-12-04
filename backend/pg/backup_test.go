package pg

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mohanraj00/aavanam/backend/cmd/aavanam-check/storecheck"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// restoreDatabase gives a new name for the database that the test restores into. The name has a random part.
// Thus the test does not use or drop a database that it did not make, and two runs do not share a database.
func restoreDatabase(t *testing.T) string {
	t.Helper()
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		t.Fatal(err)
	}
	return "aavanam_restore_test_" + hex.EncodeToString(random)
}

// pgTool runs a PostgreSQL client program on the server of the test, with `stdin` as its input. It returns
// the standard output of the program.
type pgTool func(ctx context.Context, stdin []byte, program string, args ...string) ([]byte, error)

// clientTools finds pg_dump and pg_restore for the server of the pool. It uses the programs of this machine,
// if their major version is not less than the version of the server. If not, it uses the programs of the
// Docker container that publishes the port of the server, through the local socket of the container.
func clientTools(t *testing.T, ctx context.Context, pool *pgxpool.Pool) pgTool {
	t.Helper()
	conn := pool.Config().ConnConfig
	var setting string
	if err := pool.QueryRow(ctx, `SHOW server_version_num`).Scan(&setting); err != nil {
		t.Fatal(err)
	}
	number, err := strconv.Atoi(setting)
	if err != nil {
		t.Fatal(err)
	}
	server := number / 10000
	run := func(ctx context.Context, stdin []byte, env []string, name string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Env = append(os.Environ(), env...)
		cmd.Stdin = bytes.NewReader(stdin)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("%s: %v: %s", name, err, strings.TrimSpace(stderr.String()))
		}
		return stdout.Bytes(), nil
	}
	if out, err := run(ctx, nil, nil, "pg_dump", "--version"); err == nil {
		// The output is "pg_dump (PostgreSQL) 17.2", and other text can follow the version.
		if fields := strings.Fields(string(out)); len(fields) >= 3 {
			if major, err := strconv.Atoi(strings.SplitN(fields[2], ".", 2)[0]); err == nil && major >= server {
				env := []string{"PGHOST=" + conn.Host, "PGPORT=" + strconv.Itoa(int(conn.Port)), "PGUSER=" + conn.User, "PGPASSWORD=" + conn.Password}
				return func(ctx context.Context, stdin []byte, program string, args ...string) ([]byte, error) {
					return run(ctx, stdin, env, program, args...)
				}
			}
		}
	}
	if out, err := run(ctx, nil, nil, "docker", "ps", "--quiet", "--filter", "publish="+strconv.Itoa(int(conn.Port))); err == nil {
		if ids := strings.Fields(string(out)); len(ids) == 1 {
			return func(ctx context.Context, stdin []byte, program string, args ...string) ([]byte, error) {
				return run(ctx, stdin, nil, "docker", append([]string{"exec", "--interactive", ids[0], program, "--username=" + conn.User}, args...)...)
			}
		}
	}
	message := fmt.Sprintf("the example needs pg_dump and pg_restore of PostgreSQL %d, on this machine or in the Docker container of the server", server)
	if os.Getenv("GITHUB_ACTIONS") == "true" {
		t.Fatal(message) // the CI must run the example
	}
	t.Skip(message)
	return nil
}

// withDatabase returns the DSN with a different database name. In a URL, the name can be in the path and in the
// query, and the name in the query has priority.
func withDatabase(t *testing.T, dsn, name string) string {
	t.Helper()
	if !strings.Contains(dsn, "://") {
		return dsn + " dbname=" + name // the last value of a keyword applies
	}
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatal("the DSN of the test is not a URL")
	}
	parsed.Path = "/" + name
	query := parsed.Query()
	query.Del("dbname")
	query.Del("database")
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

// inDatabase stops the test if the pool does not use the database with this name.
func inDatabase(t *testing.T, ctx context.Context, pool *pgxpool.Pool, name string) {
	t.Helper()
	var current string
	if err := pool.QueryRow(ctx, `SELECT current_database()`).Scan(&current); err != nil {
		t.Fatal(err)
	}
	if current != name {
		t.Fatalf("the pool uses the database %s, not %s", current, name)
	}
}

// The restore DSN names the restore database for each form of the DSN of the test. A database name in the query
// of a URL has priority over the path, so the restore DSN must not keep it.
func TestRestoreDSNNamesTheRestoreDatabase(t *testing.T) {
	for _, dsn := range []string{
		"postgres://sample:secret@127.0.0.1:5432/aavanam?sslmode=disable",
		"postgres://sample:secret@127.0.0.1:5432/aavanam?dbname=aavanam&sslmode=disable",
		"postgres://sample:secret@127.0.0.1:5432/?database=aavanam&sslmode=disable",
		"postgresql://sample:secret@127.0.0.1:5432?dbname=aavanam",
		"host=127.0.0.1 port=5432 user=sample password=secret dbname=aavanam sslmode=disable",
	} {
		config, err := pgxpool.ParseConfig(withDatabase(t, dsn, "restore_copy"))
		if err != nil {
			t.Fatal(dsn, err)
		}
		if conn := config.ConnConfig; conn.Database != "restore_copy" || conn.Host != "127.0.0.1" || conn.Port != 5432 || conn.User != "sample" {
			t.Errorf("the restore DSN of %q names the database %q on %s:%d for the user %q", dsn, conn.Database, conn.Host, conn.Port, conn.User)
		}
	}
}

// The example of docs/how-to/back-up-and-restore.md: a backup with pg_dump, a restore into an empty database
// with pg_restore, and the integrity check on the restored store. The expected report comes from the content
// that the test writes, not from a run of the check.
func TestBackupAndRestore(t *testing.T) {
	s := open(t)
	dsn := os.Getenv("AAVANAM_PG_DSN")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	tool := clientTools(t, ctx, s.pool)
	database := s.pool.Config().ConnConfig.Database

	// The content: a snapshot of four sources. One source has a withheld payload (BUN-IMP-9), and one is a
	// removed object (REL-RMV-7).
	snap, alpha, beta, gamma, delta := checkRef("1"), checkRef("a"), checkRef("b"), checkRef("c"), checkRef("d")
	update(s, func(tx ops.Tx) {
		tx.DeclareSection("sample-catalog", "evidence")
		for _, o := range []struct{ ref, data string }{{alpha, "alpha"}, {beta, "beta"}, {gamma, "gamma"}} {
			tx.PutObject(ops.Object{Ref: o.ref, Kind: "source", Text: checkSource(o.data)})
		}
		tx.PutBlob(checkDigest("alpha"), []byte("alpha"))
		tx.PutBlob(checkDigest("beta"), []byte("beta"))
		tx.PutDeferred(checkDigest("gamma"), gamma)
		tx.PutRemoval(ops.RemovalRecord{Sequence: 1, Ref: delta, Kind: "source", Time: "2026-01-01T00:00:00Z", Reason: "sample removal"})
		tx.PutObject(ops.Object{Ref: snap, Kind: "snapshot", Collection: "sample-catalog",
			Text:    []byte(`{"collection":"sample-catalog","descriptor_profile":"aavanam/base/v1","kind":"snapshot"}`),
			Targets: []string{alpha, beta, gamma, delta}})
	})
	want := storecheck.Report{
		Format:   storecheck.Format,
		Scope:    map[string]string{},
		Counts:   storecheck.Counts{Snapshots: 1, Objects: 4, Payloads: 2, Withheld: 1, Removed: 1},
		Problems: []storecheck.Problem{},
	}
	before := s.Fingerprint()

	// Step 1 of the guide: the backup. pg_dump reads one snapshot of the database, with the payload bytes.
	dump, err := tool(ctx, nil, "pg_dump", "--format=custom", "--no-owner", "--dbname="+database)
	if err != nil {
		t.Fatal(err)
	}

	// Step 2: an empty database. The test makes a database with a new name, and it drops only that database.
	restoreName := restoreDatabase(t)
	if _, err := s.pool.Exec(ctx, `CREATE DATABASE `+restoreName); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := s.pool.Exec(context.Background(), `DROP DATABASE `+restoreName+` WITH (FORCE)`); err != nil {
			t.Error(err)
		}
	})

	// Step 3: the restore, in one transaction.
	if _, err := tool(ctx, dump, "pg_restore", "--no-owner", "--exit-on-error", "--single-transaction", "--dbname="+restoreName); err != nil {
		t.Fatal(err)
	}

	// Step 4: the integrity check on the restored store, through a read-only open.
	restored, err := OpenReadOnly(ctx, withDatabase(t, dsn, restoreName))
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	inDatabase(t, ctx, restored.pool, restoreName)
	check := func() (report storecheck.Report) {
		t.Helper()
		var checkErr error
		if err := restored.Snapshot(ctx, func(r ops.Reader) { report, checkErr = storecheck.Run(r, storecheck.Bound{}) }); err != nil || checkErr != nil {
			t.Fatal(err, checkErr)
		}
		return report
	}
	if got := check(); !reflect.DeepEqual(got, want) {
		t.Fatalf("the report of the restored store is %+v, not %+v", got, want)
	}
	if restored.Fingerprint() != before {
		t.Fatal("the restored store is not equal to the store of the backup")
	}
	if s.Fingerprint() != before {
		t.Fatal("the backup changed the store")
	}

	// A fault in the restored copy shows in the check. The example is a change of the stored bytes that does
	// not go through the store. The session setting stops the trigger that keeps the table for inserts only.
	writer, err := pgxpool.New(ctx, withDatabase(t, dsn, restoreName))
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	inDatabase(t, ctx, writer, restoreName) // the fault goes into the restored copy, not into the store of the backup
	fault, err := writer.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fault.Rollback(context.Background()) }()
	if _, err := fault.Exec(ctx, `SET LOCAL session_replication_role = replica`); err != nil {
		t.Fatal(err)
	}
	if tag, err := fault.Exec(ctx, `UPDATE payloads SET data = 'different bytes' WHERE data = 'beta'`); err != nil || tag.RowsAffected() != 1 {
		t.Fatal(tag, err)
	}
	if err := fault.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	want.Problems = []storecheck.Problem{{Problem: storecheck.PayloadMismatch, Digest: checkDigest("beta"), Found: checkDigest("different bytes")}}
	if got := check(); !reflect.DeepEqual(got, want) {
		t.Fatalf("the report of the restored store with the fault is %+v, not %+v", got, want)
	}
}
