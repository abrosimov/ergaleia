package infer_test

import (
	"testing"

	"github.com/stretchr/testify/suite"

	"github.com/abrosimov/ergaleia/internal/schema/infer"
)

const (
	reasonNoVersion      = "no version in the record or its file"
	reasonUnparseable    = "version is not dotted numbers"
	reasonBelowCatalogue = "version below every catalogue entry"
)

type VersionTestSuite struct {
	InferTestSuite
}

func TestVersionTestSuite(t *testing.T) {
	suite.Run(t, new(VersionTestSuite))
}

type versionCase struct {
	name       string
	line       string
	appVersion string
	reason     string
}

func (s *VersionTestSuite) check(vendor, versionKey string, cases []versionCase) {
	for _, tc := range cases {
		s.Run(tc.name, func() {
			path := s.write("a.jsonl", tc.line)

			report := s.run(vendor, path)

			if tc.reason == "" {
				s.Require().Empty(ofKind(report, infer.KindUnresolvedVersion))
				s.Require().Equal([]string{revisionV1}, revisionsOf(report))
				return
			}
			row := s.one(report, infer.KindUnresolvedVersion)
			s.Require().Equal(tc.reason, row.Detail)
			s.Require().Equal(tc.appVersion, row.AppVersion)
			s.Require().Equal(versionKey, row.KeyPath)
			s.Require().Empty(row.Revision)
			s.Require().Equal(1, row.Count)
			s.Require().Equal(1, row.First.Line)
			s.Require().True(row.Drift)
			s.Require().Empty(revisionsOf(report))
		})
	}
}

func (s *VersionTestSuite) TestClaudeVersionsResolveThroughTheCatalogue() {
	user := func(version string) string { return claudeRecord("user", version) }
	s.check(claude, "version", []versionCase{
		{name: "the first catalogue entry", line: user("2.1.132")},
		{name: "the next patch", line: user("2.1.133")},
		{name: "a current version", line: user("2.1.351")},
		{name: "a later minor", line: user("2.2.0")},
		{name: "a later major", line: user("3.0.0")},
		{name: "with build metadata", line: user("2.1.132+build.5")},
		{name: "a prerelease of a later patch", line: user("2.1.133-rc.1")},
		{name: "trailing zero part", line: user("2.1.132.0")},
		{name: "one below the entry", line: user("2.1.131"), appVersion: "2.1.131", reason: reasonBelowCatalogue},
		{name: "an earlier minor", line: user("2.0.999"), appVersion: "2.0.999", reason: reasonBelowCatalogue},
		{name: "two parts only", line: user("1.0"), appVersion: "1.0", reason: reasonBelowCatalogue},
		{name: "a prerelease of the entry", line: user("2.1.132-rc.1"), appVersion: "2.1.132-rc.1", reason: reasonBelowCatalogue},
		{name: "letters", line: user("abc"), appVersion: "abc", reason: reasonUnparseable},
		{name: "a v prefix", line: user("v2.1.351"), appVersion: "v2.1.351", reason: reasonUnparseable},
		{name: "a letter part", line: user("2.1.x"), appVersion: "2.1.x", reason: reasonUnparseable},
		{name: "an empty part", line: user("2..1"), appVersion: "2..1", reason: reasonUnparseable},
		{name: "trailing space", line: user("2.1.351 "), appVersion: "2.1.351 ", reason: reasonUnparseable},
		{name: "a negative part", line: user("2.1.-1"), appVersion: "2.1.-1", reason: reasonUnparseable},
		{name: "no version key", line: user(""), reason: reasonNoVersion},
		{name: "an empty version", line: claudeRecord("user", "", member("version", `""`)), reason: reasonNoVersion},
		{name: "a numeric version", line: claudeRecord("user", "", member("version", "2")), reason: reasonNoVersion},
		{name: "a null version", line: claudeRecord("user", "", member("version", "null")), reason: reasonNoVersion},
	})
}

func (s *VersionTestSuite) TestCodexVersionsResolveThroughTheCatalogue() {
	meta := func(version string) string { return codexMeta(version) }
	s.check(codex, "payload.cli_version", []versionCase{
		{name: "the first catalogue entry", line: meta("0.162.1")},
		{name: "the next patch", line: meta("0.162.2")},
		{name: "a later minor", line: meta("0.200.0")},
		{name: "a later major", line: meta("1.0.0")},
		{name: "with build metadata", line: meta("0.162.1+meta")},
		{name: "a prerelease of a later patch", line: meta("0.162.2-alpha.1")},
		{name: "an earlier patch", line: meta("0.162.0"), appVersion: "0.162.0", reason: reasonBelowCatalogue},
		{name: "a prerelease of an earlier minor", line: meta("0.154.0-alpha.6.2"), appVersion: "0.154.0-alpha.6.2", reason: reasonBelowCatalogue},
		{name: "a prerelease of the entry", line: meta("0.162.1-alpha"), appVersion: "0.162.1-alpha", reason: reasonBelowCatalogue},
		{name: "letters", line: meta("latest"), appVersion: "latest", reason: reasonUnparseable},
		{name: "no cli_version", line: codexRecord("session_meta", object(member("id", str("x")))), reason: reasonNoVersion},
		{name: "no payload", line: codexRecord("session_meta", ""), reason: reasonNoVersion},
		{name: "a payload that is not an object", line: codexRecord("session_meta", `"x"`), reason: reasonNoVersion},
	})
}

func (s *VersionTestSuite) TestACodexRolloutWithoutSessionMetaIsUnresolved() {
	path := s.write("rollout-a.jsonl",
		codexRecord("turn_context", object(member("turn_id", str("t")))),
		codexRecord("compacted", object(member("message", str("m")))),
	)

	report := s.run(codex, path)

	row := s.one(report, infer.KindUnresolvedVersion)
	s.Require().Equal(2, row.Count)
	s.Require().Equal(reasonNoVersion, row.Detail)
	s.Require().Equal("payload.cli_version", row.KeyPath)
	s.Require().Equal(1, row.First.Line)
}

func (s *VersionTestSuite) TestCodexLinesAfterSessionMetaResolveThroughItsVersion() {
	path := s.write("rollout-a.jsonl",
		codexMeta(codexVersion),
		codexRecord("turn_context", object(member("turn_id", str("t")), member("extra", "1")), member("topExtra", "1")),
	)

	report := s.run(codex, path)

	s.Require().Empty(ofKind(report, infer.KindUnresolvedVersion))
	s.Require().Equal(codexVersion, s.newKey(report, "topExtra").AppVersion)
	s.Require().Equal(codexVersion, s.newKey(report, "payload.extra").AppVersion)
}

func (s *VersionTestSuite) TestARecordWithoutAVersionTakesTheLastOneSeenEarlierInItsFile() {
	path := s.write("a.jsonl",
		claudeRecord("user", claudeVersion),
		claudeRecord("user", "2.1.200"),
		claudeRecord("user", "", member("zzz", "1")),
	)

	report := s.run(claude, path)

	s.Require().Equal("2.1.200", s.newKey(report, "zzz").AppVersion)
}

func (s *VersionTestSuite) TestARecordWithoutAVersionBeforeAnyTakesTheFirstOneInItsFile() {
	path := s.write("a.jsonl",
		claudeRecord("user", "", member("zzz", "1")),
		claudeRecord("user", "2.1.200"),
		claudeRecord("user", claudeVersion),
	)

	report := s.run(claude, path)

	s.Require().Equal("2.1.200", s.newKey(report, "zzz").AppVersion)
}

func (s *VersionTestSuite) TestTheFirstVersionIsFoundPastInvalidAndBlankLines() {
	path := s.write("a.jsonl",
		"not json",
		"",
		"[1]",
		claudeRecord("user", "", member("zzz", "1")),
		claudeRecord("user", "2.1.200"),
	)

	report := s.run(claude, path)

	s.Require().Equal("2.1.200", s.newKey(report, "zzz").AppVersion)
}

func (s *VersionTestSuite) TestAnUnresolvableFileVersionIsInheritedAndReported() {
	path := s.write("a.jsonl",
		claudeRecord("user", "2.1.100"),
		claudeRecord("user", "", member("zzz", "1")),
	)

	report := s.run(claude, path)

	row := s.one(report, infer.KindUnresolvedVersion)
	s.Require().Equal("2.1.100", row.AppVersion)
	s.Require().Equal(2, row.Count)
	s.Require().Empty(ofKind(report, infer.KindNewKey))
}

func (s *VersionTestSuite) TestAVersionNeverCrossesFromOneFileToAnother() {
	versioned := s.write("a.jsonl", claudeRecord("user", claudeVersion))
	bare := s.write("b.jsonl", claudeRecord("user", "", member("zzz", "1")))

	for name, paths := range map[string][]string{
		"versioned first": {versioned, bare},
		"bare first":      {bare, versioned},
	} {
		s.Run(name, func() {
			report := s.run(claude, paths...)

			row := s.one(report, infer.KindUnresolvedVersion)
			s.Require().Empty(row.AppVersion)
			s.Require().Equal(reasonNoVersion, row.Detail)
			s.Require().Equal(1, row.Count)
			s.Require().Equal(bare, row.First.File)
			s.Require().Empty(ofKind(report, infer.KindNewKey))
		})
	}
}

func (s *VersionTestSuite) TestDifferentVersionsInOneFileGiveSeparateRows() {
	path := s.write("a.jsonl",
		claudeRecord("user", claudeVersion, member("zzz", "1")),
		claudeRecord("user", "2.1.200", member("zzz", "1")),
		claudeRecord("user", claudeVersion, member("zzz", "1")),
	)

	report := s.run(claude, path)

	rows := ofKind(report, infer.KindNewKey)
	s.Require().Len(rows, 2)
	s.Require().Equal("2.1.200", rows[0].AppVersion)
	s.Require().Equal(1, rows[0].Count)
	s.Require().Equal(claudeVersion, rows[1].AppVersion)
	s.Require().Equal(2, rows[1].Count)
}
