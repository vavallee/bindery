// Command dbshards is the single source of truth for how the internal/db test
// package is split across the race detector jobs in .github/workflows/ci.yml.
//
//	go run ./tools/dbshards -shard db-1         prints the -run pattern for a shard
//	go run ./tools/dbshards -shard db-1 -skip   prints its -skip pattern (may be empty)
//	go run ./tools/dbshards -list               prints every shard name, one per line
//
// The CI jobs and `make test-race` both read their patterns from here, and
// main_test.go fails when any Test, Fuzz or Example function in internal/db
// matches no shard or more than one, so a new test cannot silently stop
// running under the race detector.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
)

// shard is one `go test -race -run Pattern -skip Skip ./internal/db` run. A
// test belongs to the shard when Pattern matches its name and Skip does not.
type shard struct {
	Name    string
	Pattern string
	Skip    string
}

// shards partition the test names. One test,
// TestApplyPendingRestore_KillAtEverySeamWhileRefusingALogNeverInstallsTheFile,
// took 519 of the 1571 seconds the package needed under the race detector when
// measured on 2026-12-22, and TestApplyPendingRestore_ as a whole took 845. The
// first shard is that one test, the second is the rest of A to C, and the
// third is everything from D on plus Fuzz, Example and Test followed by a
// non-letter. Measured: 519, 495 and 557 seconds. If a new test is slow enough
// to unbalance them, move a letter range between the last two.
var shards = []shard{
	{"db-1", `^TestApplyPendingRestore_KillAtEverySeam`, ``},
	{"db-2", `^Test[A-C]`, `^TestApplyPendingRestore_KillAtEverySeam`},
	{"db-3", `^(Test([^A-C]|$)|Fuzz|Example)`, ``},
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is main without the process globals so the tests can drive it. It
// returns the exit status.
func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("dbshards", flag.ContinueOnError)
	fs.SetOutput(stderr)
	name := fs.String("shard", "", "print the -run pattern for this shard")
	skip := fs.Bool("skip", false, "with -shard, print the -skip pattern instead of -run")
	list := fs.Bool("list", false, "print all shard names")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	switch {
	case *list:
		for _, s := range shards {
			if _, err := fmt.Fprintln(stdout, s.Name); err != nil {
				return 1
			}
		}
		return 0
	case *name != "":
		for _, s := range shards {
			if s.Name != *name {
				continue
			}
			text := s.Pattern
			if *skip {
				text = s.Skip
			}
			if _, err := fmt.Fprintln(stdout, text); err != nil {
				return 1
			}
			return 0
		}
		_, _ = fmt.Fprintf(stderr, "dbshards: unknown shard %q\n", *name)
		return 1
	default:
		fs.Usage()
		return 2
	}
}
