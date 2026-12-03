// Command aavanam-device-check checks the integrity of a device store or of its local output store
// (docs/how-to/check-a-store.md).
//
// The command opens the two SQLite files of the directory without write access (DEV-RO-1). It reads one
// state of the store in one transaction, and it prints the report as JSON on the standard output.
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

	"github.com/mohanraj00/aavanam/backend/cmd/aavanam-check/storecheck"
	"github.com/mohanraj00/aavanam/reference/device"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("aavanam-device-check", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dir := flags.String("dir", "", "the directory of device.sqlite and output.sqlite")
	which := flags.String("store", "device", "the store of the check: device or output")
	var bound storecheck.Bound
	flags.StringVar(&bound.Collection, "collection", "", "check only the snapshots of this collection")
	deadline := flags.Duration("deadline", 0, "the maximum time of the check, for example 30m. 0 is no limit")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	flags.Visit(func(f *flag.Flag) { bound.HasCollection = bound.HasCollection || f.Name == "collection" })
	fail := func(format string, values ...any) int {
		fmt.Fprintf(stderr, "the check did not run: "+format+"\n", values...)
		return 2
	}
	switch {
	case flags.NArg() > 0:
		return fail("the command takes no argument: %q", flags.Arg(0))
	case *dir == "":
		return fail("the command needs the directory of the store in --dir")
	case *which != "device" && *which != "output":
		return fail("the store is %q, not device or output", *which)
	case *deadline < 0:
		return fail("the deadline is less than 0")
	}
	ctx := context.Background()
	if *deadline > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *deadline)
		defer cancel()
	}
	dev, out, err := device.OpenReadOnly(*dir)
	if err != nil {
		return fail("%v", err)
	}
	defer dev.Close()
	defer out.Close()
	store := dev
	if *which == "output" {
		store = out
	}
	report, err := store.CheckIntegrity(ctx, bound)
	if err != nil {
		return fail("%v", err)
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
