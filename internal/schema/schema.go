package schema

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/abrosimov/ergaleia/internal/schema/infer"
)

const (
	exitOK      = 0
	exitDrift   = 1
	exitUsage   = 2
	exitIOError = 2
	usage       = `Usage: ergaleia schema <command> [arguments]

Commands:
  infer   compare vendor session logs with the published vendor schema

`
	inferUsage = `Usage: ergaleia schema infer [--json] [--draft] <%s> <path>...

Reads vendor session logs and reports where they depart from the vendor schema
released in github.com/abrosimov/ergaleia-proto. Each path is a log file, or a
directory searched for the vendor's logs: <session>.jsonl and agent-*.jsonl
for Claude Code, rollout-*.jsonl for Codex. Logs are only read.

Exit status: 0 no drift, 1 drift found, 2 usage or I/O error.

Flags:
`
)

func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = io.WriteString(stderr, usage)
		return exitUsage
	}
	switch command := args[0]; command {
	case "infer":
		return runInfer(ctx, args[1:], stdout, stderr)
	case "help", "-h", "-help", "--help":
		if _, err := io.WriteString(stdout, usage); err != nil {
			return exitIOError
		}
		return exitOK
	default:
		_, _ = fmt.Fprintf(stderr, "ergaleia schema: unknown command %q\n\n%s", command, usage)
		return exitUsage
	}
}

func runInfer(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	vendors := infer.Vendors()
	flags := flag.NewFlagSet("ergaleia schema infer", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		_, _ = fmt.Fprintf(stderr, inferUsage, strings.Join(vendors, "|"))
		flags.PrintDefaults()
	}
	asJSON := flags.Bool("json", false, "print the report as JSON")
	draft := flags.Bool("draft", false, "also print draft proto for unknown record types and new keys")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if flags.NArg() < 2 || !slices.Contains(vendors, flags.Arg(0)) {
		_, _ = fmt.Fprintf(stderr, "ergaleia schema infer: want a vendor (%s) and at least one path, got %q\n\n",
			strings.Join(vendors, ", "), flags.Args())
		flags.Usage()
		return exitUsage
	}

	report, err := infer.Run(ctx, infer.Options{Vendor: flags.Arg(0), Paths: flags.Args()[1:], Draft: *draft})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "ergaleia schema infer: %v\n", err)
		return exitIOError
	}
	write := report.WriteText
	if *asJSON {
		write = report.WriteJSON
	}
	if err := write(stdout); err != nil {
		_, _ = fmt.Fprintf(stderr, "ergaleia schema infer: %v\n", err)
		return exitIOError
	}
	if report.Drift() {
		return exitDrift
	}
	return exitOK
}
