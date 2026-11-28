package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mohanraj00/aavanam/backend/pg"
)

// The command `restore` refuses a dump with a statement that is not on the list before it uses the database
// (issue #179). The pool is nil and the address has no server, so a use of the database fails this test.
func TestStoredRefusesADumpBeforeItUsesTheDatabase(t *testing.T) {
	dump, err := os.ReadFile(filepath.Join("..", "..", "..", "fixtures", "releases", "0.6.0", "backend", "postgresql.sql"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "postgresql.sql")
	if err := os.WriteFile(path, append(dump, "\nCOPY public.objects FROM PROGRAM 'id';\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	var database *pg.Store
	backings, err := stored("postgres://127.0.0.1:1/none", &database)(path)
	if err == nil || !strings.Contains(err.Error(), "not a permitted statement") {
		t.Fatalf("the restore of a dump with a statement that is not on the list: %v", err)
	}
	if backings != nil || database != nil {
		t.Error("the refused restore changed the stores of the driver")
	}
}
