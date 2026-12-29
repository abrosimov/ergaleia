package infer_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/suite"

	"github.com/abrosimov/ergaleia/internal/schema/infer"
)

type RevisionTestSuite struct {
	InferTestSuite
}

func TestRevisionTestSuite(t *testing.T) {
	suite.Run(t, new(RevisionTestSuite))
}

func (s *RevisionTestSuite) TestClaudeRecordsNameTheirUnknownTypeByTheDiscriminatorsTheySatisfy() {
	cases := []struct {
		name string
		line string
		want string
	}{
		{name: "a new type", line: claudeRecord("foo", claudeVersion), want: "type=foo"},
		{name: "a new subtype of system", line: claudeRecord("system", claudeVersion, member("subtype", str("new"))), want: "type=system,subtype=new"},
		{name: "system without a subtype", line: claudeRecord("system", claudeVersion), want: "type=system"},
		{name: "system with a subtype that is not a string", line: claudeRecord("system", claudeVersion, member("subtype", "5")), want: "type=system"},
		{name: "a new type does not take the subtype of another", line: claudeRecord("newtop", claudeVersion, member("subtype", str("x"))), want: "type=newtop"},
		{name: "a known type in another case", line: claudeRecord("User", claudeVersion), want: "type=User"},
		{name: "no type", line: object(member("version", str(claudeVersion)), member("x", "1")), want: "(none)"},
		{name: "a type that is not a string", line: object(member("type", "5"), member("version", str(claudeVersion))), want: "(none)"},
		{name: "an empty type", line: claudeRecord("", claudeVersion), want: "type="},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			path := s.write("a.jsonl", tc.line)

			report := s.run(claude, path)

			row := s.one(report, infer.KindUnknownRecordType)
			s.Require().Equal(tc.want, row.RecordType)
			s.Require().Equal(revisionV1, row.Revision)
			s.Require().Equal(claudeVersion, row.AppVersion)
			s.Require().Equal(1, row.Count)
			s.Require().True(row.Drift)
			s.Require().Equal(&infer.Location{File: path, Line: 1}, row.First)
			s.Require().Empty(row.Message)
		})
	}
}

func (s *RevisionTestSuite) TestKnownClaudeRecordTypesAreNotUnknown() {
	path := s.write("a.jsonl",
		claudeRecord("user", claudeVersion),
		claudeRecord("assistant", claudeVersion),
		claudeRecord("system", claudeVersion, member("subtype", str("turn_duration"))),
		claudeRecord("queue-operation", ""),
	)

	report := s.run(claude, path)

	s.Require().Empty(driftOf(report))
}

func (s *RevisionTestSuite) TestTheMoreSpecificMessageWinsForASystemRecord() {
	path := s.write("a.jsonl",
		claudeRecord("system", claudeVersion, member("subtype", str("turn_duration")), member("zzz", "1")),
	)

	report := s.run(claude, path)

	s.Require().Equal("TurnDurationRecord", s.newKey(report, "zzz").Message)
	s.Require().Equal("type=system,subtype=turn_duration", s.newKey(report, "zzz").RecordType)
}

func (s *RevisionTestSuite) TestUnknownRecordsAreCountedPerTypeAndVersion() {
	path := s.write("a.jsonl",
		claudeRecord("foo", claudeVersion),
		claudeRecord("bar", claudeVersion),
		claudeRecord("foo", claudeVersion),
		claudeRecord("foo", "2.1.200"),
		claudeRecord("foo", claudeVersion),
	)

	report := s.run(claude, path)

	type row struct {
		recordType string
		version    string
		count      int
		line       int
	}
	var got []row
	for _, f := range ofKind(report, infer.KindUnknownRecordType) {
		got = append(got, row{f.RecordType, f.AppVersion, f.Count, f.First.Line})
	}
	s.Require().ElementsMatch([]row{
		{"type=foo", "2.1.200", 1, 4},
		{"type=bar", claudeVersion, 1, 2},
		{"type=foo", claudeVersion, 3, 1},
	}, got)
}

func (s *RevisionTestSuite) TestCodexRecordsNameTheirUnknownTypeByTheDiscriminatorsTheySatisfy() {
	cases := []struct {
		name string
		line string
		want string
	}{
		{name: "a new payload type of response_item", line: codexRecord("response_item", object(member("type", str("bar")))), want: "type=response_item,payload.type=bar"},
		{name: "a new payload type of event_msg", line: codexRecord("event_msg", object(member("type", str("zzz")))), want: "type=event_msg,payload.type=zzz"},
		{name: "a new top level type with a typed payload", line: codexRecord("newtop", object(member("type", str("x")))), want: "type=newtop"},
		{name: "response_item without a payload", line: codexRecord("response_item", ""), want: "type=response_item"},
		{name: "response_item with an untyped payload", line: codexRecord("response_item", object()), want: "type=response_item"},
		{name: "no type and no payload type", line: object(member("payload", object())), want: "(none)"},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			path := s.write("rollout-a.jsonl", codexMeta(codexVersion), tc.line)

			report := s.run(codex, path)

			row := s.one(report, infer.KindUnknownRecordType)
			s.Require().Equal(tc.want, row.RecordType)
			s.Require().Equal(revisionV1, row.Revision)
			s.Require().Equal(codexVersion, row.AppVersion)
			s.Require().Equal(&infer.Location{File: path, Line: 2}, row.First)
		})
	}
}

func (s *RevisionTestSuite) TestARecordWithoutATypeIsNamedNoneEvenWhenItHoldsASubtypeKey() {
	cases := []struct {
		name string
		path string
		line string
	}{
		{name: "claude subtype", path: "a.jsonl", line: object(member("subtype", str("x")), member("version", str(claudeVersion)))},
		{name: "codex payload type", path: "rollout-a.jsonl", line: object(member("payload", object(member("type", str("message")))))},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			vendor, lines := claude, []string{tc.line}
			if strings.HasPrefix(tc.path, "rollout") {
				vendor, lines = codex, []string{codexMeta(codexVersion), tc.line}
			}
			path := s.write(tc.path, lines...)

			report := s.runDraft(vendor, path)

			s.Require().Equal("(none)", s.one(report, infer.KindUnknownRecordType).RecordType)
			s.Require().Contains(report.Draft, "not drafted")
		})
	}
}

func (s *RevisionTestSuite) TestKnownCodexRecordTypesAreNotUnknown() {
	path := s.write("rollout-a.jsonl",
		codexMeta(codexVersion),
		codexRecord("turn_context", object(member("turn_id", str("t")))),
		codexRecord("response_item", object(member("type", str("message")), member("role", str("user")))),
		codexRecord("event_msg", object(member("type", str("task_started")))),
	)

	report := s.run(codex, path)

	s.Require().Empty(ofKind(report, infer.KindUnknownRecordType))
	s.Require().Empty(driftOf(report))
}

func (s *RevisionTestSuite) TestACodexMessageIsMatchedByBothDiscriminators() {
	path := s.write("rollout-a.jsonl",
		codexMeta(codexVersion),
		codexRecord("response_item", object(member("type", str("message")), member("zzz", "1"))),
	)

	report := s.run(codex, path)

	row := s.newKey(report, "payload.zzz")
	s.Require().Equal("MessageLine", row.Message)
	s.Require().Equal("type=response_item,payload.type=message", row.RecordType)
}
