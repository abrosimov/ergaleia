package codex_test

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/suite"

	"github.com/abrosimov/ergaleia/harness/codex"
	"github.com/abrosimov/ergaleia/schema/infer"
)

const (
	codexVersion = "0.162.1"
	sessionFile  = "11111111-2222-3333-4444-555555555555.jsonl"
)

type CodexTestSuite struct {
	suite.Suite
	dir string
}

func TestCodexTestSuite(t *testing.T) {
	suite.Run(t, new(CodexTestSuite))
}

func (s *CodexTestSuite) SetupTest() {
	s.dir = s.T().TempDir()
}

func (s *CodexTestSuite) SetupSubTest() {
	s.dir = s.T().TempDir()
}

func (s *CodexTestSuite) write(rel string, lines ...string) string {
	full := filepath.Join(s.dir, filepath.FromSlash(rel))
	s.Require().NoError(os.MkdirAll(filepath.Dir(full), 0o755))
	s.Require().NoError(os.WriteFile(full, []byte(strings.Join(lines, "\n")+"\n"), 0o644))
	return full
}

func (s *CodexTestSuite) run(paths ...string) *infer.Report {
	report, err := infer.Run(s.T().Context(), codex.New(), infer.Options{Paths: paths})
	s.Require().NoError(err)
	return report
}

func (s *CodexTestSuite) ofKind(report *infer.Report, kind infer.Kind) []infer.Finding {
	var found []infer.Finding
	for _, f := range report.Findings {
		if f.Kind == kind {
			found = append(found, f)
		}
	}
	return found
}

func (s *CodexTestSuite) newKey(report *infer.Report, keyPath string) infer.Finding {
	var found []infer.Finding
	for _, f := range s.ofKind(report, infer.KindNewKey) {
		if f.KeyPath == keyPath {
			found = append(found, f)
		}
	}
	s.Require().Len(found, 1, "new_key findings for %q in %v", keyPath, s.ofKind(report, infer.KindNewKey))
	return found[0]
}

func (s *CodexTestSuite) markersOf(report *infer.Report) []string {
	var paths []string
	for _, f := range s.ofKind(report, infer.KindNewKey) {
		paths = append(paths, f.KeyPath)
	}
	slices.Sort(paths)
	return paths
}

func member(key, raw string) string {
	return strconv.Quote(key) + ":" + raw
}

func object(members ...string) string {
	return "{" + strings.Join(members, ",") + "}"
}

func meta(version string, members ...string) string {
	payload := object(member("cli_version", strconv.Quote(version)))
	return object(append([]string{member("type", strconv.Quote("session_meta")), member("payload", payload)}, members...)...)
}

func rollout(recordType, payload string, members ...string) string {
	all := []string{member("timestamp", strconv.Quote("t")), member("type", strconv.Quote(recordType)), member("ordinal", "1")}
	if payload != "" {
		all = append(all, member("payload", payload))
	}
	return object(append(all, members...)...)
}

func markedMeta(name string) string {
	return meta(codexVersion, member(name, "1"))
}

func (s *CodexTestSuite) TestTheHarnessIsCodex() {
	h := codex.New()

	s.Require().Equal("codex", h.Name())
	s.Require().Equal("rollout-*.jsonl of Codex; version from payload.cli_version", h.Describe())
	s.Require().Equal("payload.cli_version", h.VersionKey())
}

func (s *CodexTestSuite) TestIsLogAcceptsRolloutLogsOnly() {
	cases := map[string]bool{
		"rollout-a.jsonl":                       true,
		"rollout-2026-12-29T10-00-00-abc.jsonl": true,
		"rollout-.jsonl":                        false,
		"rollout.jsonl":                         false,
		"rollout-1.jsonl.gz":                    false,
		"rollout-1.json":                        false,
		"Rollout-1.jsonl":                       false,
		"xrollout-1.jsonl":                      false,
		"other.jsonl":                           false,
		"agent-x.jsonl":                         false,
		sessionFile:                             false,
		"":                                      false,
	}
	h := codex.New()
	for name, want := range cases {
		s.Run(name, func() {
			s.Require().Equal(want, h.IsLog(name))
		})
	}
}

func (s *CodexTestSuite) TestACodexDirectoryYieldsRolloutLogsOnly() {
	s.write("sessions/2026/12/29/rollout-2026-12-29T10-00-00-abc.jsonl", markedMeta("rollout"))
	s.write("sessions/2026/12/29/other.jsonl", markedMeta("other"))
	s.write("sessions/agent-x.jsonl", markedMeta("agent"))
	s.write("sessions/"+sessionFile, markedMeta("uuid"))
	s.write("sessions/rollout-1.jsonl.gz", markedMeta("gzip"))

	report := s.run(filepath.Join(s.dir, "sessions"))

	s.Require().Equal(1, report.Files)
	s.Require().Equal([]string{"rollout"}, s.markersOf(report))
}

func (s *CodexTestSuite) TestAClaudeDirectoryIsNotReadAsCodexLogs() {
	s.write("projects/"+sessionFile, `{"type":"user","version":"2.1.351","session":1}`)

	report := s.run(filepath.Join(s.dir, "projects"))

	s.Require().Equal(0, report.Files)
}

func (s *CodexTestSuite) TestACodexRolloutWithoutSessionMetaIsUnresolved() {
	path := s.write("rollout-a.jsonl",
		rollout("turn_context", object(member("turn_id", strconv.Quote("t")))),
		rollout("compacted", object(member("message", strconv.Quote("m")))),
	)

	report := s.run(path)

	unresolved := s.ofKind(report, infer.KindUnresolvedVersion)
	s.Require().Len(unresolved, 1)
	row := unresolved[0]
	s.Require().Equal(2, row.Count)
	s.Require().Equal("no version in the record or its file", row.Detail)
	s.Require().Equal("payload.cli_version", row.KeyPath)
	s.Require().Equal(1, row.First.Line)
}

func (s *CodexTestSuite) TestCodexLinesAfterSessionMetaResolveThroughItsVersion() {
	path := s.write("rollout-a.jsonl",
		meta(codexVersion),
		rollout("turn_context", object(member("turn_id", strconv.Quote("t")), member("extra", "1")), member("topExtra", "1")),
	)

	report := s.run(path)

	s.Require().Empty(s.ofKind(report, infer.KindUnresolvedVersion))
	s.Require().Equal(codexVersion, s.newKey(report, "topExtra").AppVersion)
	s.Require().Equal(codexVersion, s.newKey(report, "payload.extra").AppVersion)
}

func (s *CodexTestSuite) TestACodexRecordWithoutAVersionTakesTheLastSessionMetaVersionSeenBeforeIt() {
	path := s.write("rollout-a.jsonl",
		meta(codexVersion),
		meta("0.200.0"),
		rollout("turn_context", object(member("turn_id", strconv.Quote("t"))), member("topExtra", "1")),
	)

	report := s.run(path)

	s.Require().Equal("0.200.0", s.newKey(report, "topExtra").AppVersion)
}
