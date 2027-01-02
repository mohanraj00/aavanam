package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mohanraj00/aavanam/backend/userpg"
)

// No run of this test has a server.
func TestACommandThatDoesNotStart(t *testing.T) {
	const dsn = "postgres://nobody:secret-word@127.0.0.1:1/none?connect_timeout=1"
	for _, c := range []struct {
		name, dsn, message string
		args               []string
	}{
		{"no flag", dsn, "--rewrite-tables", nil},
		{"an argument", dsn, "takes no argument", []string{"--rewrite-tables", "all"}},
		{"an unknown flag", dsn, "not defined", []string{"--all"}},
		{"no DSN", "", "needs a DSN", []string{"--rewrite-tables"}},
		{"no limit of the wait", dsn, "1 ms or more", []string{"--rewrite-tables", "--lock-wait", "0"}},
		{"no server", dsn, "does not answer", []string{"--rewrite-tables"}},
	} {
		var stdout, stderr bytes.Buffer
		if status := run(context.Background(), c.args, c.dsn, &stdout, &stderr); status != 2 || stdout.Len() > 0 {
			t.Errorf("%s: status %d, output %q", c.name, status, stdout.String())
		}
		if !strings.Contains(stderr.String(), c.message) || strings.Contains(stderr.String(), "secret-word") {
			t.Errorf("%s: %q", c.name, stderr.String())
		}
	}
}

// The exit status and the report of a run that stops at a lock, and then of a run that completes.
func TestTheCommandOnPostgreSQL(t *testing.T) {
	dsn := os.Getenv("AAVANAM_PG_DSN")
	if dsn == "" {
		t.Skip("AAVANAM_PG_DSN is not set")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	name := fmt.Sprintf("user_cleanup_command_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, `CREATE DATABASE `+name); err != nil { // the job locks the tables of all stores
		t.Fatal(err)
	}
	defer func() {
		if _, err := admin.Exec(ctx, `DROP DATABASE `+name+` WITH (FORCE)`); err != nil {
			t.Error(err)
		}
	}()
	config := admin.Config()
	own := fmt.Sprintf("host=%s port=%d user=%s dbname=%s sslmode=disable", config.Host, config.Port, config.User, name)
	if config.Password != "" {
		own += " password=" + config.Password
	}
	database, err := userpg.Open(ctx, own)
	if err != nil {
		t.Fatal(err)
	}
	database.Close()
	reader, err := pgx.Connect(ctx, own)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close(ctx)
	if _, err := reader.Exec(ctx, `BEGIN; LOCK TABLE aavanam_user.revisions IN ACCESS SHARE MODE`, pgx.QueryExecModeSimpleProtocol); err != nil {
		t.Fatal(err)
	}
	command := func() (int, userpg.CleanupReport) {
		var stdout, stderr bytes.Buffer
		status := run(ctx, []string{"--rewrite-tables", "--lock-wait", "100ms"}, own, &stdout, &stderr)
		var report userpg.CleanupReport
		if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
			t.Fatalf("%v: %q, %q", err, stdout.String(), stderr.String())
		}
		if (status == 0) != (stderr.Len() == 0) {
			t.Errorf("status %d with the message %q", status, stderr.String())
		}
		return status, report
	}
	if status, report := command(); status != 1 || report.Complete || len(report.Tables) != 0 {
		t.Errorf("a table with a lock: status %d, %+v", status, report)
	}
	if _, err := reader.Exec(ctx, `ROLLBACK`); err != nil {
		t.Fatal(err)
	}
	if status, report := command(); status != 0 || !report.Complete || report.Format != userpg.CleanupFormat || len(report.Tables) != 4 {
		t.Errorf("a database with no lock: status %d, %+v", status, report)
	}
}
