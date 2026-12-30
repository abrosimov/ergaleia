package main_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/suite"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/encoding/protowire"

	// Registers the pure-Go SQLite driver as "sqlite".
	_ "modernc.org/sqlite"

	agenttoolsv1 "github.com/abrosimov/ergaleia/gen/ergaleia/agenttools/v1"
	"github.com/abrosimov/ergaleia/schema/infer"
)

const (
	exitOK     = 0
	exitFailed = 1
	exitUsage  = 2
	indexRel   = "ai/tools/index.json"
	agentTools = "agent-tools"

	schemaCommand    = "schema"
	claudeLog        = "session.log"
	sessionLog       = "11111111-2222-3333-4444-555555555555.jsonl"
	claudeConforming = `{"type":"user","version":"2.1.351"}`
	claudeDrifting   = `{"type":"user","version":"2.1.351","fooBar":1}`

	conversationLog = "0a1b2c3d-4e5f-6789-abcd-ef0123456789.db"
	agyVersion      = "1.6.4"
	assumeFlag      = "--assume-harness-version"
)

type MainTestSuite struct {
	suite.Suite
	binary string
	root   string
}

func TestMainTestSuite(t *testing.T) {
	suite.Run(t, new(MainTestSuite))
}

type outcome struct {
	code   int
	stdout string
	stderr string
}

func (s *MainTestSuite) SetupSuite() {
	s.binary = filepath.Join(s.T().TempDir(), "ergaleia")
	out, err := exec.CommandContext(s.T().Context(), "go", "build", "-o", s.binary, ".").CombinedOutput()
	s.Require().NoError(err, string(out))
}

func (s *MainTestSuite) SetupTest() {
	s.reset()
}

func (s *MainTestSuite) SetupSubTest() {
	s.reset()
}

func (s *MainTestSuite) reset() {
	t := s.T()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	s.root = t.TempDir()
	out, err := exec.CommandContext(t.Context(), "git", "-C", s.root, "init", "-q").CombinedOutput()
	s.Require().NoError(err, string(out))
}

func (s *MainTestSuite) run(dir string, args ...string) outcome {
	cmd := exec.CommandContext(s.T().Context(), s.binary, args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := exitOK
	if err != nil {
		var exitErr *exec.ExitError
		s.Require().ErrorAs(err, &exitErr)
		code = exitErr.ExitCode()
	}
	return outcome{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func (s *MainTestSuite) runAgentTools(dir string, args ...string) outcome {
	return s.run(dir, append([]string{agentTools}, args...)...)
}

func (s *MainTestSuite) runInRoot(args ...string) outcome {
	return s.runAgentTools(s.T().TempDir(), append(args, "--root", s.root)...)
}

func (s *MainTestSuite) writeFile(rel, content string) {
	full := filepath.Join(s.root, filepath.FromSlash(rel))
	s.Require().NoError(os.MkdirAll(filepath.Dir(full), 0o755))
	s.Require().NoError(os.WriteFile(full, []byte(content), 0o644))
}

func (s *MainTestSuite) writeConversation(rel string, payloads ...[]byte) {
	full := filepath.Join(s.root, filepath.FromSlash(rel))
	s.Require().NoError(os.MkdirAll(filepath.Dir(full), 0o755))
	db, err := sql.Open("sqlite", full)
	s.Require().NoError(err)
	db.SetMaxOpenConns(1)
	_, err = db.Exec("CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_format INTEGER NOT NULL DEFAULT 0, step_payload BLOB)")
	s.Require().NoError(err)
	for idx, payload := range payloads {
		_, err = db.Exec("INSERT INTO steps (idx, step_format, step_payload) VALUES (?, 0, ?)", idx, payload)
		s.Require().NoError(err)
	}
	s.Require().NoError(db.Close())
}

func (s *MainTestSuite) addTool(slug string, edit func(*agenttoolsv1.Tool)) {
	tool := &agenttoolsv1.Tool{
		Slug:     slug,
		Title:    "A tool",
		Purpose:  "Does one thing",
		Status:   agenttoolsv1.Status_STATUS_REUSABLE,
		Language: "python",
		Run:      []string{"python3", "main.py"},
		Test:     []string{s.binary, "help"},
		Created:  "2026-12-15",
	}
	if edit != nil {
		edit(tool)
	}
	data, err := protojson.Marshal(tool)
	s.Require().NoError(err)
	s.writeFile("ai/tools/area/"+slug+"/tool.json", string(data))
}

func (s *MainTestSuite) TestUsage() {
	cases := []struct {
		name string
		args []string
		code int
	}{
		{name: "no arguments", args: nil, code: exitUsage},
		{name: "help", args: []string{"help"}, code: exitOK},
		{name: "-h", args: []string{"-h"}, code: exitOK},
		{name: "-help", args: []string{"-help"}, code: exitOK},
		{name: "--help", args: []string{"--help"}, code: exitOK},
		{name: "unknown command", args: []string{"frobnicate"}, code: exitUsage},
		{name: "flag before the command", args: []string{"--root", ".", "check"}, code: exitUsage},
		{name: "extra positional argument to check", args: []string{"check", "extra"}, code: exitUsage},
		{name: "extra positional argument to index", args: []string{"index", "extra"}, code: exitUsage},
		{name: "extra positional argument to test", args: []string{"test", "extra"}, code: exitUsage},
		{name: "unknown flag", args: []string{"check", "--bogus"}, code: exitUsage},
		{name: "root without a value", args: []string{"check", "--root"}, code: exitUsage},
		{name: "help for a command", args: []string{"check", "-h"}, code: exitOK},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			got := s.runAgentTools(s.root, tc.args...)

			s.Require().Equal(tc.code, got.code)
		})
	}
}

func (s *MainTestSuite) TestAgentToolsHelpPrintsUsageToStdout() {
	got := s.runAgentTools(s.root, "help")

	s.Require().Equal(exitOK, got.code)
	s.Require().NotEmpty(got.stdout)
	s.Require().Empty(got.stderr)
}

func (s *MainTestSuite) TestAgentToolsMisuseReportsOnStderrOnly() {
	got := s.runAgentTools(s.root, "frobnicate")

	s.Require().Equal(exitUsage, got.code)
	s.Require().Empty(got.stdout)
	s.Require().NotEmpty(got.stderr)
}

func (s *MainTestSuite) TestAgentToolsWithoutACommandIsAUsageError() {
	got := s.runAgentTools(s.root)

	s.Require().Equal(exitUsage, got.code)
	s.Require().Empty(got.stdout)
	s.Require().NotEmpty(got.stderr)
}

func (s *MainTestSuite) TestNoArgumentsPrintsUsageToStderrOnly() {
	got := s.run(s.root)

	s.Require().Equal(exitUsage, got.code)
	s.Require().Empty(got.stdout)
	s.Require().Contains(got.stderr, agentTools)
}

func (s *MainTestSuite) TestHelpListsAgentToolsOnStdoutOnly() {
	for _, arg := range []string{"help", "-h", "-help", "--help"} {
		s.Run(arg, func() {
			got := s.run(s.root, arg)

			s.Require().Equal(exitOK, got.code)
			s.Require().Contains(got.stdout, agentTools)
			s.Require().Empty(got.stderr)
		})
	}
}

func (s *MainTestSuite) TestUnknownCommandReportsItOnStderrOnly() {
	got := s.run(s.root, "frobnicate")

	s.Require().Equal(exitUsage, got.code)
	s.Require().Empty(got.stdout)
	s.Require().Contains(got.stderr, "frobnicate")
}

func (s *MainTestSuite) TestSubcommandsOfAgentToolsAreNotTopLevelCommands() {
	for _, command := range []string{"index", "check", "test"} {
		s.Run(command, func() {
			got := s.run(s.root, command)

			s.Require().Equal(exitUsage, got.code)
			s.Require().Empty(got.stdout)
			s.Require().Contains(got.stderr, command)
		})
	}
}

func (s *MainTestSuite) TestRootThatIsNotAGitWorkTreeFails() {
	outside := s.T().TempDir()
	s.T().Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(outside))

	for _, command := range []string{"index", "check", "test"} {
		s.Run(command, func() {
			got := s.runAgentTools(s.T().TempDir(), command, "--root", outside)

			s.Require().Equal(exitFailed, got.code)
			s.Require().NotEmpty(got.stderr)
		})
	}
}

func (s *MainTestSuite) TestMissingRootFails() {
	got := s.runAgentTools(s.root, "check", "--root", filepath.Join(s.root, "does-not-exist"))

	s.Require().Equal(exitFailed, got.code)
}

func (s *MainTestSuite) TestRootDefaultsToTheWorkingDirectory() {
	s.addTool("foo", nil)

	indexed := s.runAgentTools(s.root, "index")
	checked := s.runAgentTools(s.root, "check")

	s.Require().Equal(exitOK, indexed.code)
	s.Require().Equal(exitOK, checked.code)
	s.Require().FileExists(filepath.Join(s.root, indexRel))
}

func (s *MainTestSuite) TestIndexThenCheckSucceeds() {
	s.addTool("foo", nil)

	missing := s.runInRoot("check")
	indexed := s.runInRoot("index")
	checked := s.runInRoot("check")

	s.Require().Equal(exitFailed, missing.code)
	s.Require().Contains(missing.stderr, indexRel)
	s.Require().Equal(exitOK, indexed.code)
	s.Require().FileExists(filepath.Join(s.root, indexRel))
	s.Require().Equal(exitOK, checked.code)
}

func (s *MainTestSuite) TestIndexOfAnEmptyRepositoryIsAnEmptyObject() {
	got := s.runInRoot("index")

	s.Require().Equal(exitOK, got.code)
	data, err := os.ReadFile(filepath.Join(s.root, indexRel))
	s.Require().NoError(err)
	s.Require().Equal("{}\n", string(data))
}

func (s *MainTestSuite) TestCheckReportsEachProblemWithItsPath() {
	s.addTool("foo", func(t *agenttoolsv1.Tool) { t.Title = "" })
	s.writeFile("ai/tools/stray.txt", "x")

	got := s.runInRoot("check")

	s.Require().Equal(exitFailed, got.code)
	s.Require().Contains(got.stderr, "ai/tools/area/foo/tool.json")
	s.Require().Contains(got.stderr, "ai/tools/stray.txt")
}

func (s *MainTestSuite) TestIndexRefusesToWriteWhenAManifestFailsToParse() {
	s.addTool("foo", nil)
	s.writeFile("ai/tools/area/broken/tool.json", "{")

	got := s.runInRoot("index")

	s.Require().Equal(exitFailed, got.code)
	s.Require().NoFileExists(filepath.Join(s.root, indexRel))
}

func (s *MainTestSuite) TestIndexRefusalLeavesAnExistingIndexUntouched() {
	s.addTool("foo", nil)
	s.Require().Equal(exitOK, s.runInRoot("index").code)
	before, err := os.ReadFile(filepath.Join(s.root, indexRel))
	s.Require().NoError(err)
	s.writeFile("ai/tools/area/broken/tool.json", "{")

	got := s.runInRoot("index")

	after, err := os.ReadFile(filepath.Join(s.root, indexRel))
	s.Require().NoError(err)
	s.Require().Equal(exitFailed, got.code)
	s.Require().Equal(string(before), string(after))
}

func (s *MainTestSuite) TestTestCommandSucceedsWhenEveryTestPasses() {
	s.addTool("foo", nil)
	s.addTool("bar", nil)

	got := s.runInRoot("test")

	s.Require().Equal(exitOK, got.code)
}

func (s *MainTestSuite) TestTestCommandFailsWhenOneTestFails() {
	s.addTool("a-passing", nil)
	s.addTool("b-failing", func(t *agenttoolsv1.Tool) { t.Test = []string{s.binary, "frobnicate"} })
	s.addTool("c-passing", nil)

	got := s.runInRoot("test")

	s.Require().Equal(exitFailed, got.code)
	s.Require().Contains(got.stderr, "ai/tools/area/b-failing")
	s.Require().NotContains(got.stderr, "ai/tools/area/a-passing")
	s.Require().NotContains(got.stderr, "ai/tools/area/c-passing")
}

func (s *MainTestSuite) TestToolWithoutATestIsListedAndDoesNotFailTheRun() {
	s.addTool("foo", func(t *agenttoolsv1.Tool) {
		t.Status = agenttoolsv1.Status_STATUS_SUPERSEDED
		t.Test = nil
	})

	got := s.runInRoot("test")

	s.Require().Equal(exitOK, got.code)
	s.Require().Contains(got.stdout, "ai/tools/area/foo")
}

func (s *MainTestSuite) TestTestCommandFailsOnAManifestThatDoesNotParse() {
	s.addTool("foo", nil)
	s.writeFile("ai/tools/area/broken/tool.json", "{")

	got := s.runInRoot("test")

	s.Require().Equal(exitFailed, got.code)
	s.Require().Contains(got.stderr, "ai/tools/area/broken/tool.json")
}

func (s *MainTestSuite) TestTestCommandDoesNotRunAForbiddenInterpreter() {
	sentinel := filepath.Join(s.root, "sentinel")
	s.addTool("foo", func(t *agenttoolsv1.Tool) { t.Test = []string{"sh", "-c", "touch " + sentinel} })

	got := s.runInRoot("test")

	s.Require().Equal(exitFailed, got.code)
	s.Require().NoFileExists(sentinel)
}

func (s *MainTestSuite) TestCheckOfARepositoryWithoutToolsSucceeds() {
	got := s.runInRoot("check")

	s.Require().Equal(exitOK, got.code)
	s.Require().Empty(got.stderr)
}

func (s *MainTestSuite) TestHelpListsSchema() {
	for _, arg := range []string{"help", "-h", "-help", "--help"} {
		s.Run(arg, func() {
			got := s.run(s.root, arg)

			s.Require().Equal(exitOK, got.code)
			s.Require().Contains(got.stdout, schemaCommand)
			s.Require().Empty(got.stderr)
		})
	}
}

func (s *MainTestSuite) TestSchemaWithoutACommandPrintsUsageToStderrOnly() {
	got := s.run(s.root, schemaCommand)

	s.Require().Equal(exitUsage, got.code)
	s.Require().Empty(got.stdout)
	s.Require().Contains(got.stderr, "ergaleia schema <command>")
}

func (s *MainTestSuite) TestSchemaHelpPrintsUsageToStdoutOnly() {
	got := s.run(s.root, schemaCommand, "help")

	s.Require().Equal(exitOK, got.code)
	s.Require().Contains(got.stdout, "ergaleia schema <command>")
	s.Require().Empty(got.stderr)
}

func (s *MainTestSuite) TestSchemaInferMisuseIsAUsageError() {
	cases := map[string][]string{
		"no arguments":              {"infer"},
		"a vendor without a path":   {"infer", "claude"},
		"an unknown vendor":         {"infer", "gemini", claudeLog},
		"a flag after the vendor":   {"infer", "claude", "--json", claudeLog},
		"an unknown flag":           {"infer", "--bogus", "claude", claudeLog},
		"an unknown schema command": {"frobnicate"},
	}
	for name, args := range cases {
		s.Run(name, func() {
			s.writeFile(claudeLog, claudeConforming)

			got := s.run(s.root, append([]string{schemaCommand}, args...)...)

			s.Require().Equal(exitUsage, got.code)
			s.Require().Empty(got.stdout)
			s.Require().NotEmpty(got.stderr)
		})
	}
}

func (s *MainTestSuite) TestSchemaInferOfAMissingPathFailsWithExitTwo() {
	got := s.run(s.root, schemaCommand, "infer", "claude", filepath.Join(s.root, "missing.jsonl"))

	s.Require().Equal(exitUsage, got.code)
	s.Require().Empty(got.stdout)
	s.Require().Contains(got.stderr, "missing.jsonl")
}

func (s *MainTestSuite) TestSchemaInferOfAConformingLogExitsZero() {
	s.writeFile(claudeLog, claudeConforming)

	got := s.run(s.root, schemaCommand, "infer", "claude", claudeLog)

	s.Require().Equal(exitOK, got.code)
	s.Require().Empty(got.stderr)
	s.Require().Contains(got.stdout, "claude: 1 files, 1 records, 0 drift findings")
}

func (s *MainTestSuite) TestSchemaInferOfADriftingLogExitsOne() {
	s.writeFile(claudeLog, claudeDrifting)

	got := s.run(s.root, schemaCommand, "infer", "claude", claudeLog)

	s.Require().Equal(exitFailed, got.code)
	s.Require().Empty(got.stderr)
	s.Require().Contains(got.stdout, "new key")
	s.Require().Contains(got.stdout, "fooBar")
}

func (s *MainTestSuite) TestSchemaInferSearchesADirectoryForTheVendorsLogs() {
	s.writeFile("projects/proj/"+sessionLog, claudeDrifting)
	s.writeFile("projects/proj/notes.jsonl", "not json")

	got := s.run(s.root, schemaCommand, "infer", "claude", "projects")

	s.Require().Equal(exitFailed, got.code)
	s.Require().Contains(got.stdout, "claude: 1 files, 1 records")
}

func (s *MainTestSuite) TestSchemaInferJSONPrintsOneParsableDocument() {
	s.writeFile(claudeLog, claudeDrifting)

	got := s.run(s.root, schemaCommand, "infer", "--json", "claude", claudeLog)

	s.Require().Equal(exitFailed, got.code)
	var report infer.Report
	s.Require().NoError(json.Unmarshal([]byte(got.stdout), &report))
	s.Require().Equal("claude", report.Vendor)
	s.Require().True(report.Drift())
}

func (s *MainTestSuite) TestSchemaInferDraftPrintsProtoForTheNewKeys() {
	s.writeFile(claudeLog, claudeDrifting)

	got := s.run(s.root, schemaCommand, "infer", "--draft", "claude", claudeLog)

	s.Require().Equal(exitFailed, got.code)
	s.Require().Contains(got.stdout, `int64 foo_bar = 81 [json_name = "fooBar"];`)
}

func (s *MainTestSuite) TestSchemaInferReadsCodexRollouts() {
	s.writeFile("sessions/rollout-a.jsonl", `{"type":"session_meta","payload":{"cli_version":"0.162.1"}}`)

	got := s.run(s.root, schemaCommand, "infer", "codex", "sessions")

	s.Require().Equal(exitOK, got.code)
	s.Require().Contains(got.stdout, "codex: 1 files, 1 records")
}

func (s *MainTestSuite) TestSchemaInferHelpListsEveryVendorAndTheAssumedVersionFlag() {
	got := s.run(s.root, schemaCommand, "infer", "-h")

	s.Require().Equal(exitOK, got.code)
	s.Require().Empty(got.stdout)
	for _, want := range []string{
		"antigravity|claude|codex",
		"<cascade_id>.db conversations of Antigravity (agy)",
		"<session>.jsonl and agent-*.jsonl of Claude Code",
		"rollout-*.jsonl of Codex",
		"-assume-harness-version",
	} {
		s.Require().Contains(got.stderr, want)
	}
}

func (s *MainTestSuite) TestSchemaInferWithTheRemovedAgyVersionFlagIsAUsageError() {
	s.writeConversation(conversationLog, []byte{})

	got := s.run(s.root, schemaCommand, "infer", "--agy-version", agyVersion, "antigravity", conversationLog)

	s.Require().Equal(exitUsage, got.code)
	s.Require().Empty(got.stdout)
	s.Require().Contains(got.stderr, "agy-version")
}

func (s *MainTestSuite) TestSchemaInferReadsAntigravityConversations() {
	s.writeConversation("conversations/"+conversationLog, []byte{}, []byte{})
	s.writeFile("conversations/conversation_summaries.db", "not a database")

	got := s.run(s.root, schemaCommand, "infer", assumeFlag, agyVersion, "antigravity", "conversations")

	s.Require().Equal(exitOK, got.code)
	s.Require().Empty(got.stderr)
	s.Require().Equal("antigravity: 1 files, 2 records, 0 drift findings, 0 informational\n", got.stdout)
}

func (s *MainTestSuite) TestSchemaInferOfAnAntigravityConversationWithDriftExitsOneAndPrintsNoDraft() {
	unknownField := protowire.AppendVarint(protowire.AppendTag(nil, 999, protowire.VarintType), 1)
	s.writeConversation(conversationLog, unknownField)

	plain := s.run(s.root, schemaCommand, "infer", assumeFlag, agyVersion, "antigravity", conversationLog)
	drafted := s.run(s.root, schemaCommand, "infer", "--draft", assumeFlag, agyVersion, "antigravity", conversationLog)

	s.Require().Equal(exitFailed, plain.code)
	s.Require().Contains(plain.stdout, "unknown field")
	s.Require().Equal(exitFailed, drafted.code)
	s.Require().Equal(plain.stdout, drafted.stdout)
}

func (s *MainTestSuite) TestSchemaInferAssumedVersionResolvesClaudeRecordsOfAnyVersion() {
	s.writeFile(claudeLog, `{"type":"user","version":"1.0.0"}`)

	without := s.run(s.root, schemaCommand, "infer", "claude", claudeLog)
	assuming := s.run(s.root, schemaCommand, "infer", assumeFlag, "2.1.351", "claude", claudeLog)

	s.Require().Equal(exitFailed, without.code)
	s.Require().Equal(exitOK, assuming.code)
	s.Require().Contains(assuming.stdout, "claude: 1 files, 1 records, 0 drift findings")
}
