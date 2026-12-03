// Command aavanam-check checks the integrity of the server storage in PostgreSQL
// (docs/how-to/check-a-store.md).
//
// The command reads the DSN from the environment variable AAVANAM_PG_DSN, as aavanam-server does. It opens
// the database for reads only, it applies no schema change, and it reads one state of the store in one
// read-only transaction. It prints the report as JSON on the standard output.
//
// Exit status 0: the report has no problem. 1: the report has one problem or more. 2: the check did not run.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/mohanraj00/aavanam/backend/cmd/aavanam-check/storecheck"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/pg"
)

func main() { os.Exit(run(os.Args[1:], os.Getenv("AAVANAM_PG_DSN"), os.Stdout, os.Stderr)) }

func run(args []string, dsn string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("aavanam-check", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var bound storecheck.Bound
	flags.StringVar(&bound.Collection, "collection", "", "check only the snapshots of this collection")
	flags.StringVar(&bound.Section, "section", "", "check only the snapshots of the collections of this section")
	deadline := flags.Duration("deadline", 0, "the maximum time of the check, for example 30m. 0 is no limit")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	flags.Visit(func(f *flag.Flag) {
		bound.HasCollection = bound.HasCollection || f.Name == "collection"
		bound.HasSection = bound.HasSection || f.Name == "section"
	})
	fail := func(format string, values ...any) int {
		fmt.Fprintf(stderr, "the check did not run: "+format+"\n", values...)
		return 2
	}
	switch {
	case flags.NArg() > 0:
		return fail("the command takes no argument: %q", flags.Arg(0))
	case bound.HasCollection && bound.HasSection:
		return fail("a check has one bound: a collection or a section")
	case *deadline < 0:
		return fail("the deadline is less than 0")
	}
	ctx := context.Background()
	if *deadline > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *deadline)
		defer cancel()
	}
	opening, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	store, err := pg.OpenReadOnly(opening, dsn)
	if err != nil {
		return fail("%v", err)
	}
	defer store.Close()
	var report storecheck.Report
	var checkErr error
	if err := store.Snapshot(ctx, func(r ops.Reader) { report, checkErr = storecheck.Run(r, bound) }); err != nil {
		return fail("%v", err)
	}
	if checkErr != nil {
		return fail("%v", checkErr)
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(report); err != nil {
		return fail("%v", err)
	}
	if len(report.Problems) > 0 {
		return 1
	}
	return 0
}
