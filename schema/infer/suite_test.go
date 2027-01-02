package infer_test

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/stretchr/testify/suite"

	"github.com/abrosimov/ergaleia/harness"
	claudeharness "github.com/abrosimov/ergaleia/harness/claude"
	codexharness "github.com/abrosimov/ergaleia/harness/codex"
	"github.com/abrosimov/ergaleia/schema/infer"
)

const (
	claude        = "claude"
	codex         = "codex"
	claudeVersion = "2.1.351"
	codexVersion  = "0.162.1"
	revisionV1    = "v1"
	sessionFile   = "11111111-2222-3333-4444-555555555555.jsonl"
)

type InferTestSuite struct {
	suite.Suite
	dir string
}

func (s *InferTestSuite) harnessFor(vendor string) harness.Harness {
	switch vendor {
	case claude:
		return claudeharness.New()
	case codex:
		return codexharness.New()
	default:
		s.Require().Failf("no harness", "vendor %q", vendor)
		return nil
	}
}

func (s *InferTestSuite) SetupTest() {
	s.dir = s.T().TempDir()
}

func (s *InferTestSuite) SetupSubTest() {
	s.dir = s.T().TempDir()
}

func (s *InferTestSuite) write(rel string, lines ...string) string {
	return s.writeRaw(rel, strings.Join(lines, "\n")+"\n")
}

func (s *InferTestSuite) writeRaw(rel, content string) string {
	full := filepath.Join(s.dir, filepath.FromSlash(rel))
	s.Require().NoError(os.MkdirAll(filepath.Dir(full), 0o755))
	s.Require().NoError(os.WriteFile(full, []byte(content), 0o644))
	return full
}

func (s *InferTestSuite) run(vendor string, paths ...string) *infer.Report {
	report, err := infer.Run(s.T().Context(), s.harnessFor(vendor), infer.Options{Paths: paths})
	s.Require().NoError(err)
	return report
}

func (s *InferTestSuite) runDraft(vendor string, paths ...string) *infer.Report {
	report, err := infer.Run(s.T().Context(), s.harnessFor(vendor), infer.Options{Paths: paths, Draft: true})
	s.Require().NoError(err)
	return report
}

func (s *InferTestSuite) one(report *infer.Report, kind infer.Kind) infer.Finding {
	found := ofKind(report, kind)
	s.Require().Len(found, 1, "findings of kind %s: %v", kind, found)
	return found[0]
}

func (s *InferTestSuite) newKey(report *infer.Report, keyPath string) infer.Finding {
	var found []infer.Finding
	for _, f := range ofKind(report, infer.KindNewKey) {
		if f.KeyPath == keyPath {
			found = append(found, f)
		}
	}
	s.Require().Len(found, 1, "new_key findings for %q in %v", keyPath, ofKind(report, infer.KindNewKey))
	return found[0]
}

func ofKind(report *infer.Report, kind infer.Kind) []infer.Finding {
	var found []infer.Finding
	for _, f := range report.Findings {
		if f.Kind == kind {
			found = append(found, f)
		}
	}
	return found
}

func driftOf(report *infer.Report) []infer.Finding {
	var found []infer.Finding
	for _, f := range report.Findings {
		if f.Drift {
			found = append(found, f)
		}
	}
	return found
}

func keyPathsOf(findings []infer.Finding) []string {
	paths := make([]string, 0, len(findings))
	for _, f := range findings {
		paths = append(paths, f.KeyPath)
	}
	slices.Sort(paths)
	return paths
}

func revisionsOf(report *infer.Report) []string {
	var revisions []string
	for _, f := range report.Findings {
		if f.Revision != "" && !slices.Contains(revisions, f.Revision) {
			revisions = append(revisions, f.Revision)
		}
	}
	slices.Sort(revisions)
	return revisions
}

func member(key, raw string) string {
	return strconv.Quote(key) + ":" + raw
}

func str(value string) string {
	return strconv.Quote(value)
}

func object(members ...string) string {
	return "{" + strings.Join(members, ",") + "}"
}

func claudeRecord(recordType, version string, members ...string) string {
	all := []string{member("type", str(recordType))}
	if version != "" {
		all = append(all, member("version", str(version)))
	}
	return object(append(all, members...)...)
}

func codexMeta(version string, members ...string) string {
	payload := object(member("cli_version", str(version)))
	return object(append([]string{member("type", str("session_meta")), member("payload", payload)}, members...)...)
}

func codexRecord(recordType, payload string, members ...string) string {
	all := []string{member("timestamp", str("t")), member("type", str(recordType)), member("ordinal", "1")}
	if payload != "" {
		all = append(all, member("payload", payload))
	}
	return object(append(all, members...)...)
}
