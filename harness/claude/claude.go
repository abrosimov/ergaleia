// Package claude reads the session logs of Claude Code.
package claude

import (
	"regexp"

	// Registers the Claude Code record messages that schema infer finds by package.
	_ "github.com/abrosimov/ergaleia-proto/ergaleia/third_party/claude/v1"

	"github.com/abrosimov/ergaleia/harness"
	"github.com/abrosimov/ergaleia/harness/internal/jsonl"
)

var logFile *regexp.Regexp

func init() {
	logFile = regexp.MustCompile(`^([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|agent-.+)\.jsonl$`)
}

// New returns the harness for the <session>.jsonl and agent-*.jsonl logs of Claude Code, whose records carry their
// version at "version".
func New() harness.Harness {
	return jsonl.New(jsonl.Config{
		Name:        "claude",
		Description: "<session>.jsonl and agent-*.jsonl of Claude Code; version from the version key",
		LogFile:     logFile,
		VersionPath: []string{"version"},
	})
}
