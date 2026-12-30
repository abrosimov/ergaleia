package claude_test

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/suite"

	"github.com/abrosimov/ergaleia/harness/claude"
	"github.com/abrosimov/ergaleia/schema/infer"
)

const (
	claudeVersion = "2.1.351"
	sessionFile   = "11111111-2222-3333-4444-555555555555.jsonl"
	bigLine       = 5 << 20
)

type ClaudeTestSuite struct {
	suite.Suite
	dir string
}

func TestClaudeTestSuite(t *testing.T) {
	suite.Run(t, new(ClaudeTestSuite))
}

func (s *ClaudeTestSuite) SetupTest() {
	s.dir = s.T().TempDir()
}

func (s *ClaudeTestSuite) SetupSubTest() {
	s.dir = s.T().TempDir()
}

func (s *ClaudeTestSuite) write(rel string, lines ...string) string {
	full := filepath.Join(s.dir, filepath.FromSlash(rel))
	s.Require().NoError(os.MkdirAll(filepath.Dir(full), 0o755))
	s.Require().NoError(os.WriteFile(full, []byte(strings.Join(lines, "\n")+"\n"), 0o644))
	return full
}

func (s *ClaudeTestSuite) run(paths ...string) *infer.Report {
	report, err := infer.Run(s.T().Context(), claude.New(), infer.Options{Paths: paths})
	s.Require().NoError(err)
	return report
}

func (s *ClaudeTestSuite) newKeys(report *infer.Report) []infer.Finding {
	var found []infer.Finding
	for _, f := range report.Findings {
		if f.Kind == infer.KindNewKey {
			found = append(found, f)
		}
	}
	return found
}

func (s *ClaudeTestSuite) newKey(report *infer.Report, keyPath string) infer.Finding {
	var found []infer.Finding
	for _, f := range s.newKeys(report) {
		if f.KeyPath == keyPath {
			found = append(found, f)
		}
	}
	s.Require().Len(found, 1, "new_key findings for %q in %v", keyPath, s.newKeys(report))
	return found[0]
}

func (s *ClaudeTestSuite) markersOf(report *infer.Report) []string {
	var paths []string
	for _, f := range s.newKeys(report) {
		paths = append(paths, f.KeyPath)
	}
	slices.Sort(paths)
	return paths
}

func (s *ClaudeTestSuite) unresolved(report *infer.Report) infer.Finding {
	var found []infer.Finding
	for _, f := range report.Findings {
		if f.Kind == infer.KindUnresolvedVersion {
			found = append(found, f)
		}
	}
	s.Require().Len(found, 1, "unresolved_version findings: %v", found)
	return found[0]
}

func (s *ClaudeTestSuite) invalid(report *infer.Report) infer.Finding {
	var found []infer.Finding
	for _, f := range report.Findings {
		if f.Kind == infer.KindInvalidJSON {
			found = append(found, f)
		}
	}
	s.Require().Len(found, 1, "invalid_json findings: %v", found)
	return found[0]
}

func member(key, raw string) string {
	return strconv.Quote(key) + ":" + raw
}

func record(recordType, version string, members ...string) string {
	all := []string{member("type", strconv.Quote(recordType))}
	if version != "" {
		all = append(all, member("version", strconv.Quote(version)))
	}
	return "{" + strings.Join(append(all, members...), ",") + "}"
}

func marked(name string) string {
	return record("user", claudeVersion, member(name, "1"))
}

func (s *ClaudeTestSuite) TestTheHarnessIsClaude() {
	h := claude.New()

	s.Require().Equal("claude", h.Name())
	s.Require().Equal("<session>.jsonl and agent-*.jsonl of Claude Code; version from the version key", h.Describe())
	s.Require().Equal("version", h.VersionKey())
}

func (s *ClaudeTestSuite) TestIsLogAcceptsSessionAndSubagentLogsOnly() {
	cases := map[string]bool{
		sessionFile: true,
		"abcdef01-2345-6789-abcd-ef0123456789.jsonl": true,
		"agent-a.jsonl":          true,
		"agent-abc123-def.jsonl": true,
		"agent-.jsonl":           false,
		"agent.jsonl":            false,
		"notes.jsonl":            false,
		"journal.jsonl":          false,
		"ABCDEF01-2345-6789-ABCD-EF0123456789.jsonl":    false,
		"11111111222233334444555555555555.jsonl":        false,
		"11111111-2222-3333-4444-555555555555.jsonl.gz": false,
		sessionFile + ".bak":                            false,
		sessionFile + ".txt":                            false,
		"x" + sessionFile:                               false,
		"11111111-2222-3333-4444-555555555555.json":     false,
		"rollout-2026-12-29T10-00-00-abc.jsonl":         false,
		"":                                              false,
	}
	h := claude.New()
	for name, want := range cases {
		s.Run(name, func() {
			s.Require().Equal(want, h.IsLog(name))
		})
	}
}

func (s *ClaudeTestSuite) TestAClaudeDirectoryYieldsSessionAndSubagentLogsOnly() {
	s.write("projects/proj/"+sessionFile, marked("session"))
	s.write("projects/proj/"+strings.TrimSuffix(sessionFile, ".jsonl")+"/subagents/agent-a.jsonl", marked("subagent"))
	s.write("projects/proj/"+strings.TrimSuffix(sessionFile, ".jsonl")+"/workflows/x/journal.jsonl", marked("journal"))
	s.write("projects/proj/notes.jsonl", marked("notes"))
	s.write("projects/proj/"+sessionFile+".bak", marked("backup"))
	s.write("projects/proj/"+sessionFile+".txt", marked("text"))

	report := s.run(filepath.Join(s.dir, "projects"))

	s.Require().Equal(2, report.Files)
	s.Require().Equal([]string{"session", "subagent"}, s.markersOf(report))
}

func (s *ClaudeTestSuite) TestARecordWithoutAVersionTakesTheLastOneSeenEarlierInItsFile() {
	path := s.write("a.jsonl",
		record("user", claudeVersion),
		record("user", "2.1.200"),
		record("user", "", member("zzz", "1")),
	)

	report := s.run(path)

	s.Require().Equal("2.1.200", s.newKey(report, "zzz").AppVersion)
}

func (s *ClaudeTestSuite) TestARecordWithoutAVersionBeforeAnyTakesTheFirstOneInItsFile() {
	path := s.write("a.jsonl",
		record("user", "", member("zzz", "1")),
		record("user", "2.1.200"),
		record("user", claudeVersion),
	)

	report := s.run(path)

	s.Require().Equal("2.1.200", s.newKey(report, "zzz").AppVersion)
}

func (s *ClaudeTestSuite) TestTheFirstVersionIsFoundPastInvalidAndBlankLines() {
	path := s.write("a.jsonl",
		"not json",
		"",
		"[1]",
		record("user", "", member("zzz", "1")),
		record("user", "2.1.200"),
	)

	report := s.run(path)

	s.Require().Equal("2.1.200", s.newKey(report, "zzz").AppVersion)
}

func (s *ClaudeTestSuite) TestAVersionNeverCrossesFromOneFileToAnother() {
	versioned := s.write("a.jsonl", record("user", claudeVersion))
	bare := s.write("b.jsonl", record("user", "", member("zzz", "1")))

	for name, paths := range map[string][]string{
		"versioned first": {versioned, bare},
		"bare first":      {bare, versioned},
	} {
		s.Run(name, func() {
			report := s.run(paths...)

			row := s.unresolved(report)
			s.Require().Empty(row.AppVersion)
			s.Require().Equal("no version in the record or its file", row.Detail)
			s.Require().Equal("version", row.KeyPath)
			s.Require().Equal(1, row.Count)
			s.Require().Equal(bare, row.First.File)
			s.Require().Empty(s.newKeys(report))
		})
	}
}

func (s *ClaudeTestSuite) TestAVersionFreeLineOfSeveralMegabytesStillFindsTheFilesVersion() {
	huge := strings.Repeat("a", bigLine)
	path := s.write("a.jsonl",
		record("user", "", member("cwd", strconv.Quote(huge)), member("zzz", "1")),
		record("user", "2.1.200"),
	)

	report := s.run(path)

	s.Require().Equal("2.1.200", s.newKey(report, "zzz").AppVersion)
}

func (s *ClaudeTestSuite) TestAVersionFreeLineNestedBeyondTheLimitDoesNotHideTheFilesVersion() {
	deep := strings.Repeat(`{"a":`, 20_000) + "1" + strings.Repeat("}", 20_000)
	path := s.write("a.jsonl",
		deep,
		record("user", "", member("zzz", "1")),
		record("user", "2.1.200"),
	)

	report := s.run(path)

	s.Require().Equal("2.1.200", s.newKey(report, "zzz").AppVersion)
	s.Require().Equal("nested deeper than 10000 levels", s.invalid(report).Detail)
}
