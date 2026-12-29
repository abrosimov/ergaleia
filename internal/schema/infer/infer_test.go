package infer_test

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/suite"

	"github.com/abrosimov/ergaleia/internal/schema/infer"
)

const (
	detailNotJSON   = "not valid JSON"
	detailNotObject = "not a JSON object"
	detailTooDeep   = "nested deeper than 10000 levels"
	bigLine         = 5 << 20
)

type RunTestSuite struct {
	InferTestSuite
}

func TestRunTestSuite(t *testing.T) {
	suite.Run(t, new(RunTestSuite))
}

func (s *RunTestSuite) marked(name string) string {
	return claudeRecord("user", claudeVersion, member(name, "1"))
}

func (s *RunTestSuite) markedCodex(name string) string {
	return codexMeta(codexVersion, member(name, "1"))
}

func (s *RunTestSuite) markersOf(report *infer.Report) []string {
	return keyPathsOf(ofKind(report, infer.KindNewKey))
}

func (s *RunTestSuite) TestVendorsListsClaudeAndCodex() {
	s.Require().Equal([]string{claude, codex}, infer.Vendors())
}

func (s *RunTestSuite) TestRunRejectsAnUnknownVendor() {
	path := s.write("a.jsonl", s.marked("m"))

	report, err := infer.Run(s.T().Context(), infer.Options{Vendor: "gemini", Paths: []string{path}})

	s.Require().ErrorIs(err, infer.ErrUnknownVendor)
	s.Require().Nil(report)
}

func (s *RunTestSuite) TestRunFailsForAMissingPath() {
	good := s.write("a.jsonl", s.marked("m"))

	for name, paths := range map[string][]string{
		"only path":      {filepath.Join(s.dir, "missing.jsonl")},
		"after a file":   {good, filepath.Join(s.dir, "missing.jsonl")},
		"missing parent": {filepath.Join(s.dir, "nope", "x.jsonl")},
	} {
		s.Run(name, func() {
			report, err := infer.Run(s.T().Context(), infer.Options{Vendor: claude, Paths: paths})

			s.Require().ErrorIs(err, fs.ErrNotExist)
			s.Require().Nil(report)
		})
	}
}

func (s *RunTestSuite) TestRunWithACancelledContextFailsBeforeReadingAFile() {
	path := s.write("a.jsonl", s.marked("m"))
	ctx, cancel := context.WithCancel(s.T().Context())
	cancel()

	report, err := infer.Run(ctx, infer.Options{Vendor: claude, Paths: []string{path}})

	s.Require().ErrorIs(err, context.Canceled)
	s.Require().Nil(report)
}

func (s *RunTestSuite) TestAnEmptyDirectoryHasNothingToReport() {
	empty := filepath.Join(s.dir, "empty")
	s.Require().NoError(os.MkdirAll(empty, 0o755))

	report := s.run(claude, empty)

	s.Require().Equal(0, report.Files)
	s.Require().Equal(0, report.Records)
	s.Require().Empty(report.Findings)
	s.Require().False(report.Drift())
}

func (s *RunTestSuite) TestAnEmptyFileIsReadWithoutFindings() {
	path := s.writeRaw("a.jsonl", "")

	report := s.run(claude, path)

	s.Require().Equal(1, report.Files)
	s.Require().Equal(0, report.Records)
	s.Require().Empty(report.Findings)
}

func (s *RunTestSuite) TestAClaudeDirectoryYieldsSessionAndSubagentLogsOnly() {
	s.write("projects/proj/"+sessionFile, s.marked("session"))
	s.write("projects/proj/"+strings.TrimSuffix(sessionFile, ".jsonl")+"/subagents/agent-a.jsonl", s.marked("subagent"))
	s.write("projects/proj/"+strings.TrimSuffix(sessionFile, ".jsonl")+"/workflows/x/journal.jsonl", s.marked("journal"))
	s.write("projects/proj/notes.jsonl", s.marked("notes"))
	s.write("projects/proj/"+sessionFile+".bak", s.marked("backup"))
	s.write("projects/proj/"+sessionFile+".txt", s.marked("text"))

	report := s.run(claude, filepath.Join(s.dir, "projects"))

	s.Require().Equal(2, report.Files)
	s.Require().Equal([]string{"session", "subagent"}, s.markersOf(report))
}

func (s *RunTestSuite) TestACodexDirectoryYieldsRolloutLogsOnly() {
	s.write("sessions/2026/12/29/rollout-2026-12-29T10-00-00-abc.jsonl", s.markedCodex("rollout"))
	s.write("sessions/2026/12/29/other.jsonl", s.markedCodex("other"))
	s.write("sessions/agent-x.jsonl", s.markedCodex("agent"))
	s.write("sessions/"+sessionFile, s.markedCodex("uuid"))
	s.write("sessions/rollout-1.jsonl.gz", s.markedCodex("gzip"))

	report := s.run(codex, filepath.Join(s.dir, "sessions"))

	s.Require().Equal(1, report.Files)
	s.Require().Equal([]string{"rollout"}, s.markersOf(report))
}

func (s *RunTestSuite) TestAClaudeDirectoryIsNotReadAsCodexLogs() {
	s.write("projects/"+sessionFile, s.marked("session"))

	report := s.run(codex, filepath.Join(s.dir, "projects"))

	s.Require().Equal(0, report.Files)
}

func (s *RunTestSuite) TestAnExplicitFileIsReadWhateverItIsNamed() {
	path := s.write("whatever.txt", s.marked("explicit"))

	report := s.run(claude, path)

	s.Require().Equal(1, report.Files)
	s.Require().Equal([]string{"explicit"}, s.markersOf(report))
}

func (s *RunTestSuite) TestAnExplicitFileNextToADirectoryIsReadAlongside() {
	s.write("projects/"+sessionFile, s.marked("inDir"))
	explicit := s.write("loose.log", s.marked("loose"))

	report := s.run(claude, filepath.Join(s.dir, "projects"), explicit)

	s.Require().Equal(2, report.Files)
	s.Require().Equal([]string{"inDir", "loose"}, s.markersOf(report))
}

func (s *RunTestSuite) TestAFileReachedBothThroughItsDirectoryAndByNameIsReadOnce() {
	path := s.write("projects/"+sessionFile, s.marked("m"))
	dir := filepath.Dir(path)

	for name, paths := range map[string][]string{
		"directory first": {dir, path},
		"file first":      {path, dir},
		"file twice":      {path, path},
	} {
		s.Run(name, func() {
			report := s.run(claude, paths...)

			s.Require().Equal([]int{1, 1}, []int{report.Files, report.Records})
			s.Require().Equal(1, s.newKey(report, "m").Count)
		})
	}
}

func (s *RunTestSuite) TestASymlinkedRootDirectoryIsWalked() {
	real := filepath.Join(s.dir, "real")
	s.write("real/"+sessionFile, s.marked("m"))
	link := filepath.Join(s.dir, "link")
	s.Require().NoError(os.Symlink(real, link))

	report := s.run(claude, link)

	s.Require().Equal([]int{1, 1}, []int{report.Files, len(ofKind(report, infer.KindNewKey))})
	s.Require().True(report.Drift())
}

func (s *RunTestSuite) TestASymlinkedRootNamesItsLogsUnderTheLinkNotTheTarget() {
	real := filepath.Join(s.dir, "real")
	s.write("real/proj/"+sessionFile, s.marked("m"))
	s.write("real/agent-x.jsonl", "not json")
	link := filepath.Join(s.dir, "link")
	s.Require().NoError(os.Symlink(real, link))
	chained := filepath.Join(s.dir, "chained")
	s.Require().NoError(os.Symlink(link, chained))

	for name, root := range map[string]string{"a link": link, "a link to a link": chained} {
		s.Run(name, func() {
			report := s.run(claude, root)

			s.Require().Equal(2, report.Files)
			s.Require().Equal(&infer.Location{File: filepath.Join(root, "proj", sessionFile), Line: 1}, s.newKey(report, "m").First)
			s.Require().Equal(&infer.Location{File: filepath.Join(root, "agent-x.jsonl"), Line: 1}, s.one(report, infer.KindInvalidJSON).First)
		})
	}
}

func (s *RunTestSuite) TestARootGivenByLinkAndByTargetIsReadOnceUnderTheFirstNameGiven() {
	real := filepath.Join(s.dir, "real")
	s.write("real/"+sessionFile, s.marked("m"))
	link := filepath.Join(s.dir, "link")
	s.Require().NoError(os.Symlink(real, link))

	cases := []struct {
		name  string
		paths []string
		root  string
	}{
		{name: "link first", paths: []string{link, real}, root: link},
		{name: "target first", paths: []string{real, link}, root: real},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			report := s.run(claude, tc.paths...)

			s.Require().Equal([]int{1, 1}, []int{report.Files, report.Records})
			row := s.newKey(report, "m")
			s.Require().Equal(1, row.Count)
			s.Require().Equal(&infer.Location{File: filepath.Join(tc.root, sessionFile), Line: 1}, row.First)
		})
	}
}

func (s *RunTestSuite) TestSeveralNamesForOneFileInADirectoryReadItOnceUnderTheFirstNameMet() {
	const (
		early = "00000000-2222-3333-4444-555555555555.jsonl"
		late  = sessionFile
	)
	cases := []struct {
		name  string
		real  string
		links []string
		want  string
	}{
		{name: "two links to a file elsewhere", real: "elsewhere/data.txt", links: []string{late, early}, want: early},
		{name: "a link sorting before the file", real: "projects/" + late, links: []string{early}, want: early},
		{name: "a link sorting after the file", real: "projects/" + early, links: []string{late}, want: early},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			target := s.write(tc.real, s.marked("m"))
			projects := filepath.Join(s.dir, "projects")
			s.Require().NoError(os.MkdirAll(projects, 0o755))
			for _, link := range tc.links {
				s.Require().NoError(os.Symlink(target, filepath.Join(projects, link)))
			}

			report := s.run(claude, projects)

			s.Require().Equal([]int{1, 1}, []int{report.Files, report.Records})
			row := s.newKey(report, "m")
			s.Require().Equal(1, row.Count)
			s.Require().Equal(&infer.Location{File: filepath.Join(projects, tc.want), Line: 1}, row.First)
		})
	}
}

func (s *RunTestSuite) TestASymlinkedLogInADirectoryIsRead() {
	target := s.write("elsewhere/data.txt", s.marked("linked"))
	link := filepath.Join(s.dir, "projects", sessionFile)
	s.Require().NoError(os.MkdirAll(filepath.Dir(link), 0o755))
	s.Require().NoError(os.Symlink(target, link))

	report := s.run(claude, filepath.Join(s.dir, "projects"))

	s.Require().Equal(1, report.Files)
	s.Require().Equal([]string{"linked"}, s.markersOf(report))
}

func (s *RunTestSuite) TestADanglingSymlinkMetWhileWalkingADirectoryIsSkipped() {
	good := s.write("projects/00000000-2222-3333-4444-555555555555.jsonl", s.marked("m"))
	dangling := filepath.Join(s.dir, "projects", sessionFile)
	s.Require().NoError(os.Symlink(filepath.Join(s.dir, "nowhere"), dangling))

	report := s.run(claude, filepath.Dir(good))

	s.Require().Equal(1, report.Files)
	s.Require().Equal([]string{"m"}, s.markersOf(report))
}

func (s *RunTestSuite) TestADanglingSymlinkNamedOnTheCommandLineFails() {
	good := s.write("a.jsonl", s.marked("m"))
	dangling := filepath.Join(s.dir, sessionFile)
	s.Require().NoError(os.Symlink(filepath.Join(s.dir, "nowhere"), dangling))

	for name, paths := range map[string][]string{
		"alone":        {dangling},
		"after a file": {good, dangling},
	} {
		s.Run(name, func() {
			report, err := infer.Run(s.T().Context(), infer.Options{Vendor: claude, Paths: paths})

			s.Require().ErrorIs(err, fs.ErrNotExist)
			s.Require().Nil(report)
		})
	}
}

func (s *RunTestSuite) TestASymlinkLoopMetWhileWalkingADirectoryAbortsTheRunWithoutAReport() {
	good := s.write("projects/00000000-2222-3333-4444-555555555555.jsonl", s.marked("m"))
	loop := filepath.Join(s.dir, "projects", sessionFile)
	s.Require().NoError(os.Symlink(loop, loop))

	report, err := infer.Run(s.T().Context(), infer.Options{Vendor: claude, Paths: []string{filepath.Dir(good)}})

	s.Require().ErrorIs(err, syscall.ELOOP)
	s.Require().Nil(report)
}

func (s *RunTestSuite) TestEachKindOfLineIsClassifiedAsInvalidJSONOrNotAnObject() {
	cases := []struct {
		line   string
		detail string
	}{
		{line: `not json`, detail: detailNotJSON},
		{line: `{"a":`, detail: detailNotJSON},
		{line: `{} x`, detail: detailNotJSON},
		{line: `{"a":1}}`, detail: detailNotJSON},
		{line: `{"a":1,}`, detail: detailNotJSON},
		{line: `{'a':1}`, detail: detailNotJSON},
		{line: `{1:2}`, detail: detailNotJSON},
		{line: `[1`, detail: detailNotJSON},
		{line: "\xff\xfe", detail: detailNotJSON},
		{line: `{"a":1} {"b":2}`, detail: detailNotJSON},
		{line: `{"a":1} 7`, detail: detailNotJSON},
		{line: `[1]`, detail: detailNotObject},
		{line: `[]`, detail: detailNotObject},
		{line: `7`, detail: detailNotObject},
		{line: `"text"`, detail: detailNotObject},
		{line: `null`, detail: detailNotObject},
		{line: `true`, detail: detailNotObject},
	}
	for _, tc := range cases {
		s.Run(tc.line, func() {
			path := s.write("a.jsonl", tc.line)

			report := s.run(claude, path)

			row := s.one(report, infer.KindInvalidJSON)
			s.Require().Equal(tc.detail, row.Detail)
			s.Require().Equal(1, row.Count)
			s.Require().Empty(ofKind(report, infer.KindUnresolvedVersion))
			s.Require().Empty(ofKind(report, infer.KindNewKey))
		})
	}
}

func (s *RunTestSuite) TestFilesAreWalkedInPathOrderAndLexicallyWithinADirectory() {
	s.write("p/b/"+sessionFile, s.marked("shared"))
	s.write("p/a/"+sessionFile, s.marked("shared"))
	s.write("q/"+sessionFile, s.marked("shared"))
	p, q := filepath.Join(s.dir, "p"), filepath.Join(s.dir, "q")

	forward := s.newKey(s.run(claude, p, q), "shared")
	reversed := s.newKey(s.run(claude, q, p), "shared")

	s.Require().Equal(3, forward.Count)
	s.Require().Equal(filepath.Join(p, "a", sessionFile), forward.First.File)
	s.Require().Equal(filepath.Join(q, sessionFile), reversed.First.File)
}

func (s *RunTestSuite) TestRecordsCountsEveryNonBlankLineIncludingInvalidOnes() {
	path := s.writeRaw("a.jsonl", "not json\n\n"+claudeRecord("user", claudeVersion)+"\n   \n[1]\n")

	report := s.run(claude, path)

	s.Require().Equal(1, report.Files)
	s.Require().Equal(3, report.Records)
}

func (s *RunTestSuite) TestInvalidLinesAreAggregatedPerFileAndDetail() {
	path := s.writeRaw("a.jsonl", strings.Join([]string{
		"not json",
		claudeRecord("user", claudeVersion),
		"",
		"not json again",
		"[1]",
		"5",
		`"text"`,
		"null",
		claudeRecord("user", claudeVersion) + " " + claudeRecord("user", claudeVersion),
		"   ",
		`{"a":`,
	}, "\n")+"\n")

	report := s.run(claude, path)

	invalid := ofKind(report, infer.KindInvalidJSON)
	s.Require().Len(invalid, 2)
	var notJSON, notObject infer.Finding
	for _, f := range invalid {
		switch f.Detail {
		case detailNotJSON:
			notJSON = f
		case detailNotObject:
			notObject = f
		}
	}
	s.Require().Equal(4, notJSON.Count)
	s.Require().Equal(&infer.Location{File: path, Line: 1}, notJSON.First)
	s.Require().Equal(4, notObject.Count)
	s.Require().Equal(&infer.Location{File: path, Line: 5}, notObject.First)
	s.Require().Equal([]string{"array", "null", "number", "string"}, notObject.Observed)
	s.Require().True(notJSON.Drift)
	s.Require().True(report.Drift())
}

func (s *RunTestSuite) TestInvalidLinesInTwoFilesGiveOneRowEach() {
	a := s.writeRaw("a.jsonl", "not json\nnot json\n")
	b := s.writeRaw("b.jsonl", "oops\n")

	report := s.run(claude, a, b)

	invalid := ofKind(report, infer.KindInvalidJSON)
	s.Require().Len(invalid, 2)
	counts := map[string]int{}
	for _, f := range invalid {
		counts[f.First.File] = f.Count
	}
	s.Require().Equal(map[string]int{a: 2, b: 1}, counts)
}

func (s *RunTestSuite) TestBlankLinesAreSkippedButCountedInLineNumbers() {
	path := s.writeRaw("a.jsonl", "\n\n   \t\nnot json\n")

	report := s.run(claude, path)

	s.Require().Equal(4, s.one(report, infer.KindInvalidJSON).First.Line)
}

func (s *RunTestSuite) TestInvalidLinesDoNotStopLaterRecordsFromBeingAnalysed() {
	path := s.write("a.jsonl", "not json", "[1]", s.marked("after"))

	report := s.run(claude, path)

	s.Require().Equal(3, s.newKey(report, "after").First.Line)
}

func (s *RunTestSuite) TestALastLineWithoutANewlineIsRead() {
	for name, tail := range map[string]string{
		"record":  s.marked("last"),
		"invalid": "not json",
	} {
		s.Run(name, func() {
			path := s.writeRaw("a.jsonl", s.marked("first")+"\n"+tail)

			report := s.run(claude, path)

			s.Require().Equal(2, report.Records)
			if name == "record" {
				s.Require().Equal(2, s.newKey(report, "last").First.Line)
				return
			}
			s.Require().Equal(2, s.one(report, infer.KindInvalidJSON).First.Line)
		})
	}
}

func (s *RunTestSuite) TestCRLFLineEndingsAreAccepted() {
	path := s.writeRaw("a.jsonl", s.marked("one")+"\r\n"+s.marked("two")+"\r\n")

	report := s.run(claude, path)

	s.Require().Empty(ofKind(report, infer.KindInvalidJSON))
	s.Require().Equal([]string{"one", "two"}, s.markersOf(report))
	s.Require().Equal(2, s.newKey(report, "two").First.Line)
}

func (s *RunTestSuite) TestALineOfSeveralMegabytesIsAnalysedNotFailed() {
	huge := strings.Repeat("a", bigLine)
	path := s.write("a.jsonl",
		claudeRecord("user", claudeVersion, member("cwd", str(huge))),
		s.marked("after"),
	)

	report := s.run(claude, path)

	s.Require().Equal(2, report.Records)
	s.Require().Empty(ofKind(report, infer.KindInvalidJSON))
	s.Require().Equal(2, s.newKey(report, "after").First.Line)
	s.Require().Empty(ofKind(report, infer.KindTypeMismatch))
}

func (s *RunTestSuite) TestAnInvalidLineOfSeveralMegabytesIsReportedAtItsLine() {
	path := s.write("a.jsonl", strings.Repeat("x", bigLine), s.marked("after"))

	report := s.run(claude, path)

	s.Require().Equal(1, s.one(report, infer.KindInvalidJSON).First.Line)
	s.Require().Equal(2, s.newKey(report, "after").First.Line)
}

func (s *RunTestSuite) TestAVersionFreeLineOfSeveralMegabytesStillFindsTheFilesVersion() {
	huge := strings.Repeat("a", bigLine)
	path := s.write("a.jsonl",
		claudeRecord("user", "", member("cwd", str(huge)), member("zzz", "1")),
		claudeRecord("user", "2.1.200"),
	)

	report := s.run(claude, path)

	s.Require().Equal("2.1.200", s.newKey(report, "zzz").AppVersion)
}

func (s *RunTestSuite) TestJSONNestedBeyondTheLimitIsInvalidAndTheLimitItselfIsRead() {
	const limit = 10_000
	objects := func(levels int) string {
		return strings.Repeat(`{"a":`, levels) + "1" + strings.Repeat("}", levels)
	}
	arrays := func(levels int) string {
		return strings.Repeat("[", levels) + strings.Repeat("]", levels)
	}
	// The record's own object is the first level.
	record := func(levels int) string {
		return claudeRecord("user", claudeVersion, member("toolUseResult", objects(levels-1)))
	}
	cases := []struct {
		name   string
		line   string
		detail string
	}{
		{name: "record at the limit", line: record(limit)},
		{name: "record one level beyond", line: record(limit + 1), detail: detailTooDeep},
		{name: "record far beyond", line: record(50_000), detail: detailTooDeep},
		{name: "array at the limit", line: arrays(limit), detail: detailNotObject},
		{name: "array one level beyond", line: arrays(limit + 1), detail: detailTooDeep},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			path := s.write("a.jsonl", tc.line, s.marked("after"))

			report := s.run(claude, path)

			s.Require().Equal(2, report.Records)
			s.Require().Equal(2, s.newKey(report, "after").First.Line)
			s.Require().Empty(ofKind(report, infer.KindUnresolvedVersion))
			s.Require().Empty(ofKind(report, infer.KindTypeMismatch))
			if tc.detail == "" {
				s.Require().Empty(ofKind(report, infer.KindInvalidJSON))
				s.Require().Empty(ofKind(report, infer.KindUnknownRecordType))
				return
			}
			row := s.one(report, infer.KindInvalidJSON)
			s.Require().Equal(tc.detail, row.Detail)
			s.Require().Equal(1, row.Count)
			s.Require().Equal(&infer.Location{File: path, Line: 1}, row.First)
			s.Require().True(row.Drift)
		})
	}
}

func (s *RunTestSuite) TestAVersionFreeLineNestedBeyondTheLimitDoesNotHideTheFilesVersion() {
	deep := strings.Repeat(`{"a":`, 20_000) + "1" + strings.Repeat("}", 20_000)
	path := s.write("a.jsonl",
		deep,
		claudeRecord("user", "", member("zzz", "1")),
		claudeRecord("user", "2.1.200"),
	)

	report := s.run(claude, path)

	s.Require().Equal("2.1.200", s.newKey(report, "zzz").AppVersion)
	s.Require().Equal(detailTooDeep, s.one(report, infer.KindInvalidJSON).Detail)
}

func (s *RunTestSuite) TestAKeyRepeatedInsideOneRecordCountsTheRecordOnce() {
	block := object(member("type", str("text")), member("x", "1"))
	path := s.write("a.jsonl", claudeRecord("assistant", claudeVersion,
		member("message", object(member("content", "["+block+","+block+","+block+"]")))))

	report := s.run(claude, path)

	s.Require().Equal(1, s.newKey(report, "message.content[].x").Count)
}

func (s *RunTestSuite) TestAKeyOfDifferentTypesInsideOneRecordIsOneRowThatListsEachType() {
	numeric := object(member("type", str("text")), member("apiErrorStatus", "429"))
	textual := object(member("type", str("text")), member("apiErrorStatus", str("overloaded")))
	path := s.write("a.jsonl", claudeRecord("assistant", claudeVersion,
		member("message", object(member("content", "["+numeric+","+textual+"]")))))

	report := s.run(claude, path)

	row := s.newKey(report, "message.content[].apiErrorStatus")
	s.Require().Equal(1, row.Count)
	s.Require().Equal([]string{"number", "string"}, row.Observed)
	s.Require().Equal(&infer.Location{File: path, Line: 1}, row.First)
}

func (s *RunTestSuite) TestATypeMismatchOfDifferentTypesInsideOneRecordIsOneRowThatListsEachType() {
	asNumber := object(member("type", "5"))
	asBool := object(member("type", "true"))
	path := s.write("a.jsonl", claudeRecord("assistant", claudeVersion,
		member("message", object(member("content", "["+asNumber+","+asBool+"]")))))

	report := s.run(claude, path)

	row := s.one(report, infer.KindTypeMismatch)
	s.Require().Equal(1, row.Count)
	s.Require().Equal([]string{"boolean", "number"}, row.Observed)
}

func (s *RunTestSuite) TestAKeyOfDifferentTypesInTwoRecordsCountsBothRecords() {
	numeric := object(member("type", str("text")), member("apiErrorStatus", "429"))
	textual := object(member("type", str("text")), member("apiErrorStatus", str("overloaded")))
	path := s.write("a.jsonl",
		claudeRecord("assistant", claudeVersion, member("message", object(member("content", "["+numeric+","+textual+"]")))),
		claudeRecord("assistant", claudeVersion, member("message", object(member("content", "["+textual+"]")))),
	)

	report := s.run(claude, path)

	row := s.newKey(report, "message.content[].apiErrorStatus")
	s.Require().Equal(2, row.Count)
	s.Require().Equal([]string{"number", "string"}, row.Observed)
}

func (s *RunTestSuite) TestATypeMismatchRepeatedInsideOneRecordCountsTheRecordOnce() {
	block := object(member("type", "5"))
	path := s.write("a.jsonl", claudeRecord("assistant", claudeVersion,
		member("message", object(member("content", "["+block+","+block+"]")))))

	report := s.run(claude, path)

	s.Require().Equal(1, s.one(report, infer.KindTypeMismatch).Count)
}
