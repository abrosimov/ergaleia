package schema_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/suite"
	"google.golang.org/protobuf/encoding/protowire"

	// Registers the pure-Go SQLite driver as "sqlite".
	_ "modernc.org/sqlite"

	"github.com/abrosimov/ergaleia/harness"
	"github.com/abrosimov/ergaleia/harness/agy"
	"github.com/abrosimov/ergaleia/harness/claude"
	"github.com/abrosimov/ergaleia/harness/codex"
	"github.com/abrosimov/ergaleia/internal/schema"
	"github.com/abrosimov/ergaleia/schema/infer"
)

const (
	exitOK      = 0
	exitDrift   = 1
	exitUsage   = 2
	exitIOError = 2

	conforming = `{"type":"user","version":"2.1.351"}`
	drifting   = `{"type":"user","version":"2.1.351","fooBar":1}`
	newType    = `{"type":"foo","version":"2.1.351"}`

	agyVersion         = "1.6.4"
	conversationName   = "0a1b2c3d-4e5f-6789-abcd-ef0123456789.db"
	assumedVersionFlag = "--assume-harness-version"
	assumedKeyPath     = "the assumed harness version"
	createSteps        = "CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_format INTEGER NOT NULL DEFAULT 0, step_payload BLOB)"
)

var vendorLine = map[string]string{
	"antigravity": "<cascade_id>.db conversations of Antigravity (agy); version from agy --version",
	"claude":      "<session>.jsonl and agent-*.jsonl of Claude Code; version from the version key",
	"codex":       "rollout-*.jsonl of Codex; version from payload.cli_version",
}

var versionSource = map[string]string{
	"antigravity": "agy --version",
	"claude":      "the version key",
	"codex":       "payload.cli_version",
}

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

func unknownField() []byte {
	return protowire.AppendVarint(protowire.AppendTag(nil, 999, protowire.VarintType), 1)
}

func (s *SchemaTestSuite) conversation(name string, payloads ...[]byte) string {
	path := filepath.Join(s.dir, name)
	db, err := sql.Open("sqlite", path)
	s.Require().NoError(err)
	db.SetMaxOpenConns(1)
	_, err = db.Exec(createSteps)
	s.Require().NoError(err)
	for idx, payload := range payloads {
		_, err = db.Exec("INSERT INTO steps (idx, step_format, step_payload) VALUES (?, 0, ?)", idx, payload)
		s.Require().NoError(err)
	}
	s.Require().NoError(db.Close())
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
			s.Require().Contains(got.stderr, "want a vendor (antigravity, claude, codex)")
			s.Require().Contains(got.stderr, "antigravity|claude|codex")
		})
	}
}

func (s *SchemaTestSuite) TestInferWithAnUnknownVendorIsAUsageError() {
	log := s.log("a.jsonl", conforming)

	for _, vendor := range []string{"gemini", "Claude", "Antigravity", "agy", "claude ", ""} {
		s.Run(vendor, func() {
			got := s.run("infer", vendor, log)

			s.Require().Equal(exitUsage, got.code)
			s.Require().Empty(got.stdout)
			s.Require().Contains(got.stderr, "want a vendor (antigravity, claude, codex)")
			s.Require().Contains(got.stderr, "antigravity|claude|codex")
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
	s.Require().Empty(got.stdout)
	s.Require().Contains(got.stderr, "antigravity|claude|codex")
	s.Require().Contains(got.stderr, "-json")
	s.Require().Contains(got.stderr, "-draft")
	s.Require().Contains(got.stderr, "-assume-harness-version version")
	s.Require().Contains(got.stderr, "[--assume-harness-version <version>]")
}

func (s *SchemaTestSuite) TestInferUsageListsEveryVendorWithItsDescriptionInNameOrder() {
	for _, args := range [][]string{{"infer", "-h"}, {"infer", "--bogus", "claude", "x"}, {"infer"}} {
		s.Run(strings.Join(args, " "), func() {
			got := s.run(args...)

			previous := -1
			for _, vendor := range []string{"antigravity", "claude", "codex"} {
				line := regexp.MustCompile(`(?m)^  ` + regexp.QuoteMeta(vendor) + ` +` + regexp.QuoteMeta(vendorLine[vendor]) + `$`)
				found := line.FindStringIndex(got.stderr)
				s.Require().NotNil(found, "no usage line for %s in %q", vendor, got.stderr)
				s.Require().Greater(found[0], previous)
				previous = found[0]
			}
		})
	}
}

func (s *SchemaTestSuite) TestInferUsageDescribesWhereEachVendorsVersionComesFrom() {
	got := s.run("infer", "-h")

	for _, h := range []harness.Harness{agy.New(), claude.New(), codex.New()} {
		s.Run(h.Name(), func() {
			s.Require().Contains(h.Describe(), versionSource[h.Name()], "the vendor's own description does not name its version source")
			line := regexp.MustCompile(`(?m)^  ` + regexp.QuoteMeta(h.Name()) + ` +` + regexp.QuoteMeta(h.Describe()) + `$`)
			s.Require().Regexp(line, got.stderr)
		})
	}
}

func (s *SchemaTestSuite) TestTheAssumedVersionFlagHelpNamesNoVendor() {
	got := s.run("infer", "-h")

	help := regexp.MustCompile(`(?s)-assume-harness-version version\n(.*?)\n  -draft`).FindStringSubmatch(got.stderr)
	s.Require().Len(help, 2, "no help text for the flag in %q", got.stderr)
	s.Require().Contains(help[1], "harness version")
	for _, vendor := range []string{"antigravity", "agy", "claude", "codex", "payload", "SHA-256"} {
		s.Require().NotContains(strings.ToLower(help[1]), strings.ToLower(vendor))
	}
}

func (s *SchemaTestSuite) TestTheAssumedVersionFlagNeedsAValueAndComesBeforeTheVendor() {
	log := s.log("a.jsonl", conforming)

	cases := map[string][]string{
		"without a value":       {"infer", assumedVersionFlag},
		"flag takes the vendor": {"infer", assumedVersionFlag, "claude", log},
		"after the vendor":      {"infer", "claude", assumedVersionFlag, "2.1.351", log},
		"after the vendor, =":   {"infer", "claude", assumedVersionFlag + "=2.1.351", log},
	}
	for name, args := range cases {
		s.Run(name, func() {
			got := s.run(args...)

			s.Require().Equal(exitUsage, got.code)
			s.Require().Empty(got.stdout)
			s.Require().NotEmpty(got.stderr)
		})
	}
}

func (s *SchemaTestSuite) TestTheAssumedVersionReplacesTheVersionOfEveryClaudeRecord() {
	carrying := s.log("a.jsonl", `{"type":"user","version":"1.0.0"}`, `{"type":"user"}`)

	without := s.run("infer", "claude", carrying)
	assuming := s.run("infer", assumedVersionFlag, "2.1.351", "claude", carrying)
	assumingEquals := s.run("infer", assumedVersionFlag+"=2.1.351", "claude", carrying)
	single := s.run("infer", "-assume-harness-version", "2.1.351", "claude", carrying)

	s.Require().Equal(exitDrift, without.code)
	s.Require().Contains(without.stdout, "unresolved version")
	for _, got := range []outcome{assuming, assumingEquals, single} {
		s.Require().Equal(exitOK, got.code)
		s.Require().Empty(got.stderr)
		s.Require().Contains(got.stdout, "claude: 1 files, 2 records, 0 drift findings")
	}
}

func (s *SchemaTestSuite) TestAnAssumedVersionWithoutACatalogueEntryIsReportedAtTheAssumption() {
	log := s.log("a.jsonl", conforming)

	got := s.run("infer", assumedVersionFlag, "1.0.0", "claude", log)

	s.Require().Equal(exitDrift, got.code)
	s.Require().Contains(got.stdout, "unresolved version")
	s.Require().Contains(got.stdout, assumedKeyPath)
	s.Require().Contains(got.stdout, "version below every catalogue entry")
}

func (s *SchemaTestSuite) TestTheAssumedVersionReplacesTheCliVersionOfCodexRollouts() {
	log := s.log("rollout-a.jsonl", `{"type":"session_meta","payload":{"cli_version":"0.100.0"}}`)

	without := s.run("infer", "codex", log)
	assuming := s.run("infer", assumedVersionFlag, "0.162.1", "codex", log)

	s.Require().Equal(exitDrift, without.code)
	s.Require().Contains(without.stdout, "payload.cli_version")
	s.Require().Equal(exitOK, assuming.code)
	s.Require().Contains(assuming.stdout, "codex: 1 files, 1 records, 0 drift findings")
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

func (s *SchemaTestSuite) TestInferReadsAntigravityConversations() {
	conversation := s.conversation(conversationName, []byte{}, []byte{})

	got := s.run("infer", assumedVersionFlag, agyVersion, "antigravity", conversation)

	s.Require().Equal(exitOK, got.code)
	s.Require().Empty(got.stderr)
	s.Require().Equal("antigravity: 1 files, 2 records, 0 drift findings, 0 informational\n", got.stdout)
}

func (s *SchemaTestSuite) TestInferOfAnAntigravityConversationWithAnUnknownFieldExitsWithOne() {
	conversation := s.conversation(conversationName, []byte{}, unknownField())

	text := s.run("infer", assumedVersionFlag, agyVersion, "antigravity", conversation)
	asJSON := s.run("infer", "--json", assumedVersionFlag, agyVersion, "antigravity", conversation)

	s.Require().Equal(exitDrift, text.code)
	s.Require().Empty(text.stderr)
	s.Require().Contains(text.stdout, "1 drift findings")
	s.Require().Contains(text.stdout, "unknown field")
	s.Require().Contains(text.stdout, "antigravity.v1_6_4.gemini_coder.Step")
	s.Require().Equal(exitDrift, asJSON.code)
	var report infer.Report
	s.Require().NoError(json.Unmarshal([]byte(asJSON.stdout), &report))
	s.Require().Equal("antigravity", report.Vendor)
	s.Require().Len(report.Findings, 1)
	finding := report.Findings[0]
	s.Require().Equal(infer.KindUnknownField, finding.Kind)
	s.Require().Equal("999", finding.KeyPath)
	s.Require().Equal([]string{"varint"}, finding.Observed)
	s.Require().Equal(&infer.Location{File: conversation, Line: 2}, finding.First)
}

func (s *SchemaTestSuite) TestInferSearchesADirectoryForConversationDatabasesOnly() {
	s.conversation(conversationName, []byte{})
	s.Require().NoError(os.WriteFile(filepath.Join(s.dir, "conversation_summaries.db"), []byte(strings.Repeat("not a database ", 100)), 0o644))

	got := s.run("infer", assumedVersionFlag, agyVersion, "antigravity", s.dir)

	s.Require().Equal(exitOK, got.code)
	s.Require().Contains(got.stdout, "antigravity: 1 files, 1 records")
}

func (s *SchemaTestSuite) TestInferWithDraftOfAnAntigravityConversationPrintsNoDraft() {
	conversation := s.conversation(conversationName, unknownField())

	plain := s.run("infer", assumedVersionFlag, agyVersion, "antigravity", conversation)
	drafted := s.run("infer", "--draft", assumedVersionFlag, agyVersion, "antigravity", conversation)
	draftedJSON := s.run("infer", "--json", "--draft", assumedVersionFlag, agyVersion, "antigravity", conversation)

	s.Require().Equal(exitDrift, drafted.code)
	s.Require().Equal(plain.stdout, drafted.stdout)
	s.Require().Empty(drafted.stderr)
	var report infer.Report
	s.Require().NoError(json.Unmarshal([]byte(draftedJSON.stdout), &report))
	s.Require().Empty(report.Draft)
}

func (s *SchemaTestSuite) TestInferOfAnAntigravityConversationWithoutAgyOnThePathNamesWhereTheVersionWasLooked() {
	s.T().Setenv("PATH", s.T().TempDir())
	conversation := s.conversation(conversationName, []byte{})

	got := s.run("infer", "antigravity", conversation)

	s.Require().Equal(exitDrift, got.code)
	s.Require().Contains(got.stdout, "unresolved version")
	s.Require().Contains(got.stdout, "agy executable (not found on PATH)")
}

func (s *SchemaTestSuite) TestInferOfAnAntigravityGarbageStepIsUndecodable() {
	conversation := s.conversation(conversationName, []byte{0xff, 0xff, 0xff})

	got := s.run("infer", assumedVersionFlag, agyVersion, "antigravity", conversation)

	s.Require().Equal(exitDrift, got.code)
	s.Require().Contains(got.stdout, "undecodable")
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
