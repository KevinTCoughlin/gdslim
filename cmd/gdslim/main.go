// Command gdslim builds smaller Godot exports and verifies they still work.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
)

// version is set at release time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `usage: gdslim <command>

Commands:
  analyze   write a build profile for a Godot project (gdslim analyze -h)
  build     build a slim Web export and the official one (gdslim build -h)
  template  build a template from a build profile, or take it from the cache (gdslim template -h)
  verify    play both exports and refuse a preset that fails (gdslim verify -h)
  serve     run build and verify as jobs behind a web interface (gdslim serve -h)
  version   print the gdslim version
  help      show this help

gdslim is a prototype; see docs/design.md for the planned commands.
`

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

// run executes one CLI invocation and returns the process exit code.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "help", "-h", "--help":
		_, _ = fmt.Fprint(stdout, usage)
		return 0
	case "analyze":
		return runAnalyze(args[1:], stdout, stderr)
	case "build":
		return runBuild(args[1:], stdout, stderr)
	case "template":
		return runTemplate(args[1:], stdout, stderr)
	case "verify":
		return runVerify(args[1:], stdout, stderr)
	case "serve":
		return runServe(args[1:], stdout, stderr)
	case "version":
		_, _ = fmt.Fprintf(stdout, "gdslim %s\n", version)
		return 0
	default:
		_, _ = fmt.Fprintf(stderr, "gdslim: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}

// interruptible returns a context cancelled on Ctrl-C or SIGTERM. The tools
// gdslim runs are in process groups of their own, which the terminal's
// Ctrl-C doesn't reach: cancelling the context is what stops them, and
// every process they started.
func interruptible(ctx context.Context) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
}
