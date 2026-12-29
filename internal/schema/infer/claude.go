package infer

import (
	"regexp"

	// Registers the Claude Code record messages that loadRevision finds by package.
	_ "github.com/abrosimov/ergaleia-proto/ergaleia/third_party/claude/v1"
)

func init() {
	register(jsonlHarness{
		vendor:      "claude",
		logFile:     regexp.MustCompile(`^([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|agent-.+)\.jsonl$`),
		versionPath: []string{"version"},
	})
}
