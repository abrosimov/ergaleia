package schema_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/suite"

	"github.com/abrosimov/ergaleia/internal/schema"
	"github.com/abrosimov/ergaleia/internal/schema/infer"
)

const (
	exitOK      = 0
	exitDrift   = 1
	exitUsage   = 2
	exitIOError = 2

	conforming = `{"type":"user","version":"2.1.351"}`
	drifting   = `{"type":"user","version":"2.1.351","fooBar":1}`
	newType    = `{"type":"foo","version":"2.1.351"}`
)

var errSink = errors.New("sink failed")

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errSink }

type SchemaTestSuite struct {
	suite.Suite
	dir string
}

func TestSchemaTestSuite(t *testing.T) {
	suite.Run(t, new(SchemaTestSuite))
}

type outcome struct {
	code   int
	stdout string
	stderr string
}

func (s *SchemaTestSuite) SetupTest() {
	s.dir = s.T().TempDir()
}

func (s *SchemaTestSuite) SetupSubTest() {
	s.dir = s.T().TempDir()
}

func (s *SchemaTestSuite) log(name string, lines ...string) string {
	path := filepath.Join(s.dir, name)
	s.Require().NoError(os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644))
	return path
}

func (s *SchemaTestSuite) run(args ...string) outcome {
	return s.runWith(s.T().Context(), args...)
}

func (s *SchemaTestSuite) runWith(ctx context.Context, args ...string) outcome {
	var stdout, stderr bytes.Buffer
	code := schema.Run(ctx, args, &stdout, &stderr)
	return outcome{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func (s *SchemaTestSuite) TestWithoutACommandItPrintsUsageToStderrAndFails() {
	got := s.run()

	s.Require().Equal(exitUsage, got.code)
	s.Require().Empty(got.stdout)
	s.Require().Contains(got.stderr, "ergaleia schema <command>")
	s.Require().Contains(got.stderr, "infer")
}

func (s *SchemaTestSuite) TestHelpPrintsUsageToStdout() {
	for _, arg := range []string{"help", "-h", "-help", "--help"} {
		s.Run(arg, func() {
			got := s.run(arg)

			s.Require().Equal(exitOK, got.code)
			s.Require().Contains(got.stdout, "ergaleia schema <command>")
			s.Require().Empty(got.stderr)
		})
	}
}

func (s *SchemaTestSuite) TestAnUnknownCommandIsAUsageError() {
	got := s.run("bogus")

	s.Require().Equal(exitUsage, got.code)
	s.Require().Empty(got.stdout)
	s.Require().Contains(got.stderr, `"bogus"`)
}

func (s *SchemaTestSuite) TestInferWithTooFewArgumentsIsAUsageError() {
	log := s.log("a.jsonl", conforming)
	cases := map[string][]string{
		"nothing":            {"infer"},
		"a vendor only":      {"infer", "claude"},
		"a path only":        {"infer", log},
		"flags only":         {"infer", "--json"},
		"flags and a vendor": {"infer", "--json", "--draft", "claude"},
	}
	for name, args := range cases {
		s.Run(name, func() {
			got := s.run(args...)

			s.Require().Equal(exitUsage, got.code)
			s.Require().Empty(got.stdout)
			s.Require().Contains(got.stderr, "claude, codex")
			s.Require().Contains(got.stderr, "claude|codex")
		})
	}
}

func (s *SchemaTestSuite) TestInferWithAnUnknownVendorIsAUsageError() {
	log := s.log("a.jsonl", conforming)

	for _, vendor := range []string{"gemini", "Claude", "agy", ""} {
		s.Run(vendor, func() {
			got := s.run("infer", vendor, log)

			s.Require().Equal(exitUsage, got.code)
			s.Require().Empty(got.stdout)
			s.Require().Contains(got.stderr, "want a vendor")
		})
	}
}

func (s *SchemaTestSuite) TestInferFlagsMustComeBeforeTheVendor() {
	log := s.log("a.jsonl", conforming)

	got := s.run("infer", "claude", "--json", log)

	s.Require().Equal(exitUsage, got.code)
	s.Require().Empty(got.stdout)
	s.Require().Contains(got.stderr, "--json")
}

func (s *SchemaTestSuite) TestInferHelpPrintsUsageAndSucceeds() {
	got := s.run("infer", "-h")

	s.Require().Equal(exitOK, got.code)
	s.Require().Contains(got.stderr, "claude|codex")
	s.Require().Contains(got.stderr, "-json")
	s.Require().Contains(got.stderr, "-draft")
}

func (s *SchemaTestSuite) TestInferWithAnUnknownFlagIsAUsageError() {
	log := s.log("a.jsonl", conforming)

	got := s.run("infer", "--bogus", "claude", log)

	s.Require().Equal(exitUsage, got.code)
	s.Require().Empty(got.stdout)
	s.Require().NotEmpty(got.stderr)
}

func (s *SchemaTestSuite) TestInferOfAMissingPathFailsWithTheErrorOnStderr() {
	missing := filepath.Join(s.dir, "missing.jsonl")

	got := s.run("infer", "claude", missing)

	s.Require().Equal(exitIOError, got.code)
	s.Require().Empty(got.stdout)
	s.Require().Contains(got.stderr, missing)
}

func (s *SchemaTestSuite) TestInferOfAConformingLogSucceeds() {
	log := s.log("a.jsonl", conforming)

	got := s.run("infer", "claude", log)

	s.Require().Equal(exitOK, got.code)
	s.Require().Empty(got.stderr)
	s.Require().Contains(got.stdout, "claude: 1 files, 1 records, 0 drift findings")
}

func (s *SchemaTestSuite) TestInferOfADriftingLogExitsWithOne() {
	for name, line := range map[string]string{
		"a new key":           drifting,
		"an unknown type":     newType,
		"a type mismatch":     `{"type":"user","version":"2.1.351","isMeta":"yes"}`,
		"invalid json":        `not json`,
		"an unresolved":       `{"type":"user","version":"1.0.0"}`,
		"a version-less file": `{"type":"user"}`,
	} {
		s.Run(name, func() {
			log := s.log("a.jsonl", line)

			got := s.run("infer", "claude", log)

			s.Require().Equal(exitDrift, got.code)
			s.Require().Empty(got.stderr)
			s.Require().Contains(got.stdout, "1 drift findings")
		})
	}
}

func (s *SchemaTestSuite) TestInformationalFindingsAloneDoNotMakeTheRunFail() {
	log := s.log("a.jsonl", conforming)

	got := s.run("infer", "claude", log)

	s.Require().Equal(exitOK, got.code)
	s.Require().Contains(got.stdout, "record type never seen")
	s.Require().Contains(got.stdout, "field never seen")
}

func (s *SchemaTestSuite) TestInferWithJSONPrintsAParsableReport() {
	log := s.log("a.jsonl", drifting)

	got := s.run("infer", "--json", "claude", log)

	s.Require().Equal(exitDrift, got.code)
	var report infer.Report
	s.Require().NoError(json.Unmarshal([]byte(got.stdout), &report))
	s.Require().Equal("claude", report.Vendor)
	s.Require().Equal(1, report.Files)
	s.Require().Equal(1, report.Records)
	s.Require().True(report.Drift())
	s.Require().Empty(report.Draft)
}

func (s *SchemaTestSuite) TestInferWithJSONOfAConformingLogIsStillJSONAndExitsZero() {
	log := s.log("a.jsonl", conforming)

	got := s.run("infer", "--json", "claude", log)

	s.Require().Equal(exitOK, got.code)
	s.Require().True(json.Valid([]byte(got.stdout)), got.stdout)
}

func (s *SchemaTestSuite) TestInferWithDraftAppendsTheDraftToTheText() {
	log := s.log("a.jsonl", newType)

	got := s.run("infer", "--draft", "claude", log)

	s.Require().Equal(exitDrift, got.code)
	s.Require().Contains(got.stdout, "message FooRecord {")
	s.Require().Contains(got.stdout, `discriminators: [{key_path: "type", value: "foo"}]`)
}

func (s *SchemaTestSuite) TestInferWithDraftAndJSONCarriesTheDraftInTheReport() {
	log := s.log("a.jsonl", newType)

	got := s.run("infer", "--json", "--draft", "claude", log)

	var report infer.Report
	s.Require().NoError(json.Unmarshal([]byte(got.stdout), &report))
	s.Require().Contains(report.Draft, "message FooRecord {")
}

func (s *SchemaTestSuite) TestInferWithoutDraftPrintsNoDraft() {
	log := s.log("a.jsonl", newType)

	got := s.run("infer", "claude", log)

	s.Require().NotContains(got.stdout, "option (ergaleia.logformat.v1.record)")
}

func (s *SchemaTestSuite) TestInferReadsCodexRollouts() {
	log := s.log("rollout-a.jsonl", `{"type":"session_meta","payload":{"cli_version":"0.162.1"}}`)

	got := s.run("infer", "codex", log)

	s.Require().Equal(exitOK, got.code)
	s.Require().Contains(got.stdout, "codex: 1 files, 1 records")
}

func (s *SchemaTestSuite) TestInferTakesSeveralPaths() {
	a := s.log("a.jsonl", conforming)
	b := s.log("b.jsonl", drifting)

	got := s.run("infer", "claude", a, b)

	s.Require().Equal(exitDrift, got.code)
	s.Require().Contains(got.stdout, "claude: 2 files, 2 records")
}

func (s *SchemaTestSuite) TestInferWithACancelledContextFailsWithTheCancellation() {
	log := s.log("a.jsonl", conforming)
	ctx, cancel := context.WithCancel(s.T().Context())
	cancel()

	got := s.runWith(ctx, "infer", "claude", log)

	s.Require().Equal(exitIOError, got.code)
	s.Require().Empty(got.stdout)
	s.Require().Contains(got.stderr, context.Canceled.Error())
}

func (s *SchemaTestSuite) TestInferFailsWhenTheReportCannotBeWritten() {
	log := s.log("a.jsonl", drifting)

	for _, flags := range [][]string{{}, {"--json"}} {
		s.Run(strings.Join(append([]string{"flags"}, flags...), " "), func() {
			var stderr bytes.Buffer

			code := schema.Run(s.T().Context(), append(append([]string{"infer"}, flags...), "claude", log), failingWriter{}, &stderr)

			s.Require().Equal(exitIOError, code)
			s.Require().Contains(stderr.String(), errSink.Error())
		})
	}
}

func (s *SchemaTestSuite) TestHelpFailsWhenUsageCannotBeWritten() {
	var stderr bytes.Buffer

	code := schema.Run(s.T().Context(), []string{"help"}, failingWriter{}, &stderr)

	s.Require().Equal(exitIOError, code)
}
