package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/abrosimov/ergaleia/internal/agenttools"
	"github.com/abrosimov/ergaleia/internal/schema"
)

const (
	exitOK     = 0
	exitFailed = 1
	exitUsage  = 2
	usage      = `Usage: ergaleia <command> [arguments]

Commands:
  agent-tools   keep the agent-written tools under ai/tools/ in order
  schema        compare vendor session logs with the published vendor schemas

Run 'ergaleia <command> help' for the usage of a command.
`
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = io.WriteString(stderr, usage)
		return exitUsage
	}
	switch command := args[0]; command {
	case "agent-tools":
		return agenttools.Run(ctx, args[1:], stdout, stderr)
	case "schema":
		return schema.Run(ctx, args[1:], stdout, stderr)
	case "help", "-h", "-help", "--help":
		if _, err := io.WriteString(stdout, usage); err != nil {
			return exitFailed
		}
		return exitOK
	default:
		_, _ = fmt.Fprintf(stderr, "ergaleia: unknown command %q\n\n%s", command, usage)
		return exitUsage
	}
}
