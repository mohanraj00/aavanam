// Command aavanam-user-cleanup does the part of the cleanup after an erase that a client of PostgreSQL can do for the user
// stores of the package userpg (docs/how-to/back-up-and-restore.md, section "User stores").
//
// The command reads the DSN from the environment variable AAVANAM_PG_DSN, as aavanam-server does. It writes each table of the
// schema aavanam_user again, and it stops each access to a table while it writes the table. Thus it needs the flag
// --rewrite-tables. It prints the report as JSON on the standard output.
//
// Exit status 0: the cleanup is complete. 1: it started, and it is not complete. 2: it did not start.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/mohanraj00/aavanam/backend/userpg"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Getenv("AAVANAM_PG_DSN"), os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, dsn string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("aavanam-user-cleanup", flag.ContinueOnError)
	flags.SetOutput(stderr)
	rewrite := flags.Bool("rewrite-tables", false, "write the tables of the user stores again. This stops each access to a table while the command writes it")
	lockWait := flags.Duration("lock-wait", 10*time.Second, "the maximum wait for the lock of one table. Other calls wait behind the command during this time")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	fail := func(format string, values ...any) int {
		fmt.Fprintf(stderr, "the cleanup did not start: "+format+"\n", values...)
		return 2
	}
	switch {
	case flags.NArg() > 0:
		return fail("the command takes no argument: %q", flags.Arg(0))
	case !*rewrite:
		return fail("the command stops the access to the user stores while it runs. Use --rewrite-tables to permit this")
	}
	report, err := userpg.CleanUp(ctx, dsn, *lockWait)
	if report == nil {
		return fail("%v", err)
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	if printErr := encoder.Encode(report); err == nil {
		err = printErr
	}
	switch {
	case err != nil:
		fmt.Fprintf(stderr, "the cleanup is not complete: %v\n", err)
		return 1
	case !report.Complete:
		fmt.Fprintln(stderr, "the cleanup is not complete: an old transaction, a prepared transaction or a replication slot keeps old row versions. End it, then run the command again")
		return 1
	}
	return 0
}
