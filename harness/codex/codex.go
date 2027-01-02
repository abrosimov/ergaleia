// Package codex reads the session logs of Codex.
package codex

import (
	"regexp"

	// Registers the Codex record messages that schema infer finds by package.
	_ "github.com/abrosimov/ergaleia-proto/ergaleia/third_party/codex/v1"

	"github.com/abrosimov/ergaleia/harness"
	"github.com/abrosimov/ergaleia/harness/internal/jsonl"
)

var logFile *regexp.Regexp

func init() {
	logFile = regexp.MustCompile(`^rollout-.+\.jsonl$`)
}

// New returns the harness for the rollout-*.jsonl logs of Codex, whose records carry their version at
// "payload.cli_version".
func New() harness.Harness {
	return jsonl.New(jsonl.Config{
		Name:        "codex",
		Description: "rollout-*.jsonl of Codex; version from payload.cli_version",
		LogFile:     logFile,
		VersionPath: []string{"payload", "cli_version"},
	})
}
