package userpg

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ownDatabase makes an empty database for one test, because the job locks the tables of all stores. The role of the test
// must be a superuser: the tests read the files of the server.
func ownDatabase(t *testing.T) (string, *Database) {
	t.Helper()
	ctx, main := context.Background(), database(t)
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		t.Fatal(err)
	}
	name := "user_cleanup_" + hex.EncodeToString(random)
	if _, err := main.pool.Exec(ctx, `CREATE DATABASE `+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := main.pool.Exec(ctx, `DROP DATABASE `+name+` WITH (FORCE)`); err != nil {
			t.Error(err)
		}
	})
	dsn := os.Getenv("AAVANAM_PG_DSN")
	if strings.Contains(dsn, "://") {
		parsed, err := url.Parse(dsn)
		if err != nil {
			t.Fatal("the DSN of the test is not a URL")
		}
		query := parsed.Query()
		query.Del("dbname") // a name in the query has priority over the path
		query.Del("database")
		parsed.Path, parsed.RawQuery = "/"+name, query.Encode()
		dsn = parsed.String()
	} else {
		dsn += " dbname=" + name // the last value of a keyword applies
	}
	d, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	var current string
	if err := d.pool.QueryRow(ctx, `SELECT current_database()`).Scan(&current); err != nil || current != name {
		t.Fatalf("the test uses the database %q: %v", current, err)
	}
	return dsn, d
}

// inFiles tells which files of the tables have a text. The files are of the tables, their TOAST tables and all their indexes.
func inFiles(t *testing.T, d *Database, text string) (found []string) {
	t.Helper()
	ctx := context.Background()
	if _, err := d.pool.Exec(ctx, `CHECKPOINT`); err != nil { // PostgreSQL writes each changed page to its file
		t.Fatal(err)
	}
	rows, err := d.pool.Query(ctx, `
		WITH tables AS (SELECT oid, reltoastrelid FROM pg_class WHERE relnamespace = 'aavanam_user'::regnamespace AND relkind = 'r'),
		heaps AS (SELECT oid FROM tables UNION SELECT reltoastrelid FROM tables WHERE reltoastrelid <> 0),
		files AS (SELECT oid FROM heaps UNION SELECT indexrelid FROM pg_index WHERE indrelid IN (SELECT oid FROM heaps))
		SELECT oid::regclass::text, pg_read_binary_file(pg_relation_filepath(oid)) FROM files ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	files := 0
	for rows.Next() {
		var name string
		var content []byte
		if err := rows.Scan(&name, &content); err != nil {
			t.Fatal(err)
		}
		files++
		if bytes.Contains(content, []byte(text)) {
			found = append(found, name)
		}
	}
	if rows.Err() != nil || files < 10 {
		t.Fatalf("%d files: %v", files, rows.Err())
	}
	return found
}

// erasable makes a store with a small value and a large value of the key k, in a record and in an intent, and a different
// record that stays. It returns the two values and a function that erases k.
func erasable(t *testing.T, d *Database) (s *Store, small, large string, erase func()) {
	t.Helper()
	random := make([]byte, 20016) // random text, so PostgreSQL keeps the large value in the TOAST table
	if _, err := rand.Read(random); err != nil {
		t.Fatal(err)
	}
	small, large = "small-"+hex.EncodeToString(random[:16]), "large-"+hex.EncodeToString(random[16:])
	_, s = create(t, d)
	grant := acquire(t, s)
	want(t, call(t, s, "user_intent", intent("r1", small, "k")), "ok")
	want(t, call(t, s, "user_commit", commit(grant, "r1", "stored", []object{write("k", 0, large), write("stays", 0, "branch-17")}, nil)), "ok")
	return s, small, large[:64], func() { want(t, call(t, s, "user_commit", decision(grant)), "ok") }
}

// complete runs the job until it is complete. A transaction of a different test on the server can keep old row versions.
func complete(t *testing.T, dsn string) *CleanupReport {
	t.Helper()
	for end := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
		report, err := CleanUp(context.Background(), dsn, 10*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if report.Complete {
			return report
		}
		if time.Now().After(end) {
			t.Fatalf("the cleanup did not complete: %+v", report)
		}
	}
}

func TestACleanupRemovesTheErasedBytesFromTheFiles(t *testing.T) { // USR-SEA-10
	dsn, d := ownDatabase(t)
	s, small, large, erase := erasable(t, d)
	_, other := create(t, d)
	want(t, call(t, other, "user_intent", intent("r1", "other-input", "k")), "ok")
	want(t, call(t, other, "user_commit", commit(acquire(t, other), "r1", "stored", []object{write("k", 0, "other-value")}, nil)), "ok")
	for _, text := range []string{small, large} {
		if len(inFiles(t, d, text)) == 0 {
			t.Fatalf("no file has %.12s before the erase, so this test shows nothing", text)
		}
	}
	erase()
	if len(inFiles(t, d, small))+len(inFiles(t, d, large)) == 0 {
		t.Fatal("the erase alone removed the bytes, so this test does not show the work of the job")
	}
	before := []string{s.Fingerprint(), other.Fingerprint()}
	report := complete(t, dsn)
	for _, text := range []string{small, large} {
		if found := inFiles(t, d, text); len(found) > 0 {
			t.Errorf("%v have %.12s after the cleanup", found, text)
		}
	}
	for _, text := range []string{"branch-17", "other-value"} { // the live values stay, and the search of the files finds them
		if len(inFiles(t, d, text)) == 0 {
			t.Errorf("no file has the live value %s", text)
		}
	}
	if after := []string{s.Fingerprint(), other.Fingerprint()}; !reflect.DeepEqual(before, after) {
		t.Error("the cleanup changed a store")
	}
	if got := call(t, s, "user_info", object{}); got["cleanup"] != "pending" {
		t.Errorf("cleanup %v after the job", got["cleanup"])
	}
	if got := call(t, other, "user_info", object{}); got["cleanup"] != "complete" {
		t.Errorf("cleanup %v of a store with no erase", got["cleanup"])
	}
	if len(report.Tables) != 4 || report.Ended == nil || report.Ended.Before(report.Started) || len(report.NotReached) != 5 {
		t.Errorf("report %+v", report)
	}
	// The job knows each table. A new table with content needs a place in cleanupTables.
	var tables []string
	if err := d.pool.QueryRow(context.Background(), `SELECT array_agg(relname::text ORDER BY relname) FROM pg_class
		WHERE relnamespace = 'aavanam_user'::regnamespace AND relkind = 'r'`).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(tables, []string{"erases", "requests", "revisions", "schema_migrations", "stores"}) {
		t.Errorf("tables %v", tables)
	}
}

// A transaction from before the erase can read the old row versions, so PostgreSQL keeps them.
func TestACleanupIsNotCompleteDuringAnOldTransaction(t *testing.T) {
	ctx := context.Background()
	dsn, d := ownDatabase(t)
	_, _, large, erase := erasable(t, d)
	old, err := d.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
	defer old.Rollback(ctx)
	if _, err := old.Exec(ctx, `SELECT 1`); err != nil { // the snapshot starts here, with no lock of a table
		t.Fatal(err)
	}
	erase()
	report, err := CleanUp(ctx, dsn, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if report.Complete || len(report.Tables) != 4 || report.Tables[0].OldRowVersions == 0 || report.Tables[1].OldRowVersions == 0 {
		t.Fatalf("report %+v", report)
	}
	if len(inFiles(t, d, large)) == 0 {
		t.Fatal("the files do not have the value, so the report is not correct")
	}
	if err := old.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	complete(t, dsn)
	if found := inFiles(t, d, large); len(found) > 0 {
		t.Fatalf("%v have the value after the cleanup", found)
	}
}

// A job that stops between two tables says so, and a second run completes it.
func TestACleanupThatStops(t *testing.T) {
	ctx := context.Background()
	dsn, d := ownDatabase(t)
	s, small, large, erase := erasable(t, d)
	erase()
	before := s.Fingerprint()
	reader, err := d.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Rollback(ctx)
	if _, err := reader.Exec(ctx, `LOCK TABLE aavanam_user.requests IN ACCESS SHARE MODE`); err != nil { // the second table
		t.Fatal(err)
	}
	stopped, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for name, run := range map[string]func() (*CleanupReport, error){
		"the lock is not free":     func() (*CleanupReport, error) { return CleanUp(ctx, dsn, 100*time.Millisecond) },
		"the caller stops the job": func() (*CleanupReport, error) { return CleanUp(stopped, dsn, time.Minute) },
	} {
		report, err := run()
		if err == nil || report == nil || report.Complete || report.Ended != nil || len(report.Tables) != 1 || report.Tables[0].Name != "revisions" {
			t.Errorf("%s: %+v, %v", name, report, err)
		}
		var refused *pgconn.PgError
		if name == "the lock is not free" && (!errors.As(err, &refused) || refused.Code != "55P03") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if s.Fingerprint() != before {
		t.Error("a stopped cleanup changed the store")
	}
	if err := reader.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	complete(t, dsn)
	if found := append(inFiles(t, d, small), inFiles(t, d, large)...); len(found) > 0 || s.Fingerprint() != before {
		t.Errorf("after the second run, %v have the value", found)
	}
}

func TestACleanupThatDoesNotStart(t *testing.T) {
	ctx := context.Background()
	dsn, d := ownDatabase(t)
	if report, err := CleanUp(ctx, dsn, 0); report != nil || err == nil {
		t.Errorf("a wait with no limit: %+v, %v", report, err)
	}
	if _, err := d.pool.Exec(ctx, `INSERT INTO aavanam_user.schema_migrations (version) VALUES ($1)`, len(migrations)+1); err != nil {
		t.Fatal(err)
	}
	if report, err := CleanUp(ctx, dsn, time.Second); report != nil || err == nil {
		t.Errorf("a later schema version: %+v, %v", report, err)
	}
	if _, err := d.pool.Exec(ctx, `DROP SCHEMA aavanam_user CASCADE`); err != nil {
		t.Fatal(err)
	}
	if report, err := CleanUp(ctx, dsn, time.Second); report != nil || err == nil {
		t.Errorf("a database with no user stores: %+v, %v", report, err)
	}
}

// A role with no right to do the vacuum gets a warning from PostgreSQL, not an error. The job does not say that it is complete.
func TestACleanupOfARoleWithNoRight(t *testing.T) {
	ctx := context.Background()
	dsn, d := ownDatabase(t)
	var role string
	if err := d.pool.QueryRow(ctx, `SELECT current_database() || '_reader'`).Scan(&role); err != nil {
		t.Fatal(err)
	}
	if _, err := d.pool.Exec(ctx, `CREATE ROLE `+role+`; GRANT USAGE ON SCHEMA aavanam_user TO `+role+`;
		GRANT SELECT ON ALL TABLES IN SCHEMA aavanam_user TO `+role, pgx.QueryExecModeSimpleProtocol); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := d.pool.Exec(ctx, `DROP OWNED BY `+role+`; DROP ROLE `+role, pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Error(err)
		}
	})
	separator := " "
	if strings.Contains(dsn, "://") {
		separator = "?"
		if strings.Contains(dsn, "?") {
			separator = "&"
		}
	}
	report, err := CleanUp(ctx, dsn+separator+"role="+role, time.Second)
	if err == nil || report == nil || report.Complete || len(report.Tables) != 0 {
		t.Errorf("report %+v, %v", report, err)
	}
}

func TestOldRowVersions(t *testing.T) {
	for detail, expected := range map[string]int64{
		"0 dead row versions cannot be removed yet.\nCPU: user: 0.00 s, system: 0.00 s, elapsed: 0.01 s.":  0,
		"12 dead row versions cannot be removed yet.\nCPU: user: 0.00 s, system: 0.00 s, elapsed: 0.01 s.": 12,
		"Synthetischer Text: 3 Versionen bleiben.\nCPU: user: 0.00 s, system: 0.00 s, elapsed: 0.01 s.":    3,
	} {
		if n, err := oldRowVersions([]string{detail}); err != nil || n != expected {
			t.Errorf("%q: %d, %v", detail, n, err)
		}
	}
	for _, details := range [][]string{nil, {"no number"}, {"1 of 2 row versions"}, {"1 row version", "2 row versions"}} {
		if n, err := oldRowVersions(details); err == nil {
			t.Errorf("%q: %d", details, n)
		}
	}
}
