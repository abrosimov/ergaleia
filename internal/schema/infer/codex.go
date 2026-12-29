package infer

import (
	"regexp"

	// Registers the Codex record messages that loadRevision finds by package.
	_ "github.com/abrosimov/ergaleia-proto/ergaleia/third_party/codex/v1"
)

func init() {
	register(jsonlHarness{
		vendor:      "codex",
		logFile:     regexp.MustCompile(`^rollout-.+\.jsonl$`),
		versionPath: []string{"payload", "cli_version"},
	})
}
