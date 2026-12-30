package schema

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/abrosimov/ergaleia/harness"
	"github.com/abrosimov/ergaleia/harness/agy"
	"github.com/abrosimov/ergaleia/harness/claude"
	"github.com/abrosimov/ergaleia/harness/codex"
	"github.com/abrosimov/ergaleia/schema/infer"
)

const (
	exitOK      = 0
	exitDrift   = 1
	exitUsage   = 2
	exitIOError = 2
	tabPadding  = 2
	usage       = `Usage: ergaleia schema <command> [arguments]

Commands:
  infer   compare vendor session logs with the published vendor schema

`
	inferUsage = `Usage: ergaleia schema infer [--json] [--draft] [--assume-harness-version <version>] <%s> <path>...

Reads vendor session logs and reports where they depart from the vendor schema
released in github.com/abrosimov/ergaleia-proto. Each path is a log file, or a
directory searched for the vendor's logs. Logs are only read. Flags come before
the vendor.

Vendors and the logs they read:
%s
Exit status: 0 no drift, 1 drift found, 2 usage or I/O error.

Flags:
`
)

func harnesses() []harness.Harness {
	return []harness.Harness{agy.New(), claude.New(), codex.New()}
}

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
	listed := sortedByName(harnesses())
	vendors := make([]string, 0, len(listed))
	for _, h := range listed {
		vendors = append(vendors, h.Name())
	}
	flags := flag.NewFlagSet("ergaleia schema infer", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		_, _ = fmt.Fprintf(stderr, inferUsage, strings.Join(vendors, "|"), describeVendors(listed))
		flags.PrintDefaults()
	}
	asJSON := flags.Bool("json", false, "print the report as JSON")
	draft := flags.Bool("draft", false, "also print draft proto for unknown record types and new keys of JSON logs")
	assumedVersion := flags.String("assume-harness-version", "",
		"resolve every record as written by this harness `version` (default: the version the harness finds: "+
			"version in claude, payload.cli_version in codex, the catalogue entry carrying the SHA-256 of the "+
			"agy executable on PATH in antigravity)")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	h, found := vendorNamed(listed, flags.Arg(0))
	if flags.NArg() < 2 || !found {
		_, _ = fmt.Fprintf(stderr, "ergaleia schema infer: want a vendor (%s) and at least one path, got %q\n\n",
			strings.Join(vendors, ", "), flags.Args())
		flags.Usage()
		return exitUsage
	}

	report, err := infer.Run(ctx, h, infer.Options{
		Paths:                flags.Args()[1:],
		Draft:                *draft,
		AssumeHarnessVersion: *assumedVersion,
	})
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

func sortedByName(hs []harness.Harness) []harness.Harness {
	return slices.SortedFunc(slices.Values(hs), func(a, b harness.Harness) int {
		return strings.Compare(a.Name(), b.Name())
	})
}

func vendorNamed(hs []harness.Harness, name string) (harness.Harness, bool) {
	i := slices.IndexFunc(hs, func(h harness.Harness) bool { return h.Name() == name })
	if i < 0 {
		return nil, false
	}
	return hs[i], true
}

func describeVendors(hs []harness.Harness) string {
	var b strings.Builder
	table := tabwriter.NewWriter(&b, 0, 0, tabPadding, ' ', 0)
	for _, h := range hs {
		_, _ = fmt.Fprintf(table, "  %s\t%s\n", h.Name(), h.Describe())
	}
	_ = table.Flush()
	return b.String()
}
