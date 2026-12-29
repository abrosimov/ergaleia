package infer_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/suite"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	claudev1 "github.com/abrosimov/ergaleia-proto/ergaleia/third_party/claude/v1"
	codexv1 "github.com/abrosimov/ergaleia-proto/ergaleia/third_party/codex/v1"

	"github.com/abrosimov/ergaleia/internal/schema/infer"
)

type CheckTestSuite struct {
	InferTestSuite
}

func TestCheckTestSuite(t *testing.T) {
	suite.Run(t, new(CheckTestSuite))
}

func (s *CheckTestSuite) user(members ...string) string {
	return claudeRecord("user", claudeVersion, members...)
}

func (s *CheckTestSuite) assistantContent(raw string, members ...string) string {
	return claudeRecord("assistant", claudeVersion,
		append([]string{member("message", object(member("content", raw)))}, members...)...)
}

func (s *CheckTestSuite) TestRecordsThatMatchTheSchemaReportNoDrift() {
	claudePath := s.write("a.jsonl",
		s.user(
			member("uuid", str("u")),
			member("isMeta", "false"),
			member("sentAtMs", "1700000000000"),
			member("toolUseResult", `{"any":[1,{"deep":true}]}`),
			member("toolLimits", `{"free":"form"}`),
			member("message", object(member("role", str("user")), member("content", `[{"type":"text","anything":1}]`))),
		),
		claudeRecord("assistant", claudeVersion, member("message", object(
			member("id", str("m")),
			member("content", `[{"type":"text","text":"hi"},{"type":"tool_use","id":"t","name":"n","input":{"free":1}}]`),
			member("usage", object(member("input_tokens", "3"))),
		))),
	)
	codexPath := s.write("rollout-a.jsonl",
		codexMeta(codexVersion, member("timestamp", str("t")), member("ordinal", "0")),
		codexRecord("response_item", object(member("type", str("message")), member("role", str("user")),
			member("content", `[{"type":"input_text","text":"x"}]`))),
	)

	claudeReport := s.run(claude, claudePath)
	codexReport := s.run(codex, codexPath)

	s.Require().Empty(driftOf(claudeReport))
	s.Require().False(claudeReport.Drift())
	s.Require().Empty(driftOf(codexReport))
	s.Require().False(codexReport.Drift())
}

func (s *CheckTestSuite) TestNewKeysAreReportedWithTheirPathAndObservedType() {
	path := s.write("a.jsonl",
		s.user(member("fooBar", "1"), member("message", object(member("role", str("user")), member("newThing", `{"a":1}`)))),
	)

	report := s.run(claude, path)

	top := s.newKey(report, "fooBar")
	s.Require().Equal(infer.KindNewKey, top.Kind)
	s.Require().True(top.Drift)
	s.Require().Equal("UserRecord", top.Message)
	s.Require().Equal("type=user", top.RecordType)
	s.Require().Equal(revisionV1, top.Revision)
	s.Require().Equal(claudeVersion, top.AppVersion)
	s.Require().Equal([]string{"number"}, top.Observed)
	s.Require().Equal(1, top.Count)
	s.Require().Equal(&infer.Location{File: path, Line: 1}, top.First)
	nested := s.newKey(report, "message.newThing")
	s.Require().Equal([]string{"object"}, nested.Observed)
	s.Require().Equal([]string{"fooBar", "message.newThing"}, keyPathsOf(ofKind(report, infer.KindNewKey)))
}

func (s *CheckTestSuite) TestANewKeyOfSeveralTypesListsEachObservedTypeOnce() {
	path := s.write("a.jsonl",
		s.user(member("fooBar", "1")),
		s.user(member("fooBar", str("s"))),
		s.user(member("fooBar", "2")),
		s.user(member("fooBar", "null")),
		s.user(member("fooBar", "[1]")),
		s.user(member("fooBar", "true")),
	)

	report := s.run(claude, path)

	row := s.newKey(report, "fooBar")
	s.Require().Equal([]string{"array", "boolean", "null", "number", "string"}, row.Observed)
	s.Require().Equal(6, row.Count)
	s.Require().Equal(1, row.First.Line)
}

func (s *CheckTestSuite) TestANewKeyBelowAListIsReportedWithAListMarker() {
	path := s.write("a.jsonl", s.assistantContent(`[{"type":"text","x":1}]`))

	report := s.run(claude, path)

	row := s.newKey(report, "message.content[].x")
	s.Require().Equal("AssistantRecord", row.Message)
	s.Require().Equal([]string{"number"}, row.Observed)
}

func (s *CheckTestSuite) TestKeysInsideStructValueAndListValueFieldsAreNotReported() {
	path := s.write("a.jsonl",
		s.user(
			member("toolLimits", `{"anything":1,"nested":{"deep":[{"x":1}]}}`),
			member("toolUseResult", `{"anything":{"deep":1}}`),
			member("sandboxViolations", `[{"a":1},{"b":2}]`),
			member("permissionDecision", `{"k":"v"}`),
			member("message", object(member("content", `[{"type":"x","anything":1}]`))),
		),
		s.user(member("toolUseResult", `[{"a":1}]`)),
		s.user(member("toolUseResult", str("text"))),
		s.assistantContent(`[{"type":"tool_use","input":{"free":{"form":1}},"caller":{"c":1},"content":[{"z":1}]}]`),
	)

	report := s.run(claude, path)

	s.Require().Empty(ofKind(report, infer.KindNewKey))
	s.Require().Empty(ofKind(report, infer.KindTypeMismatch))
	s.Require().False(report.Drift())
}

func (s *CheckTestSuite) TestNewKeysInNestedCodexPayloadsCarryTheirFullPath() {
	path := s.write("rollout-a.jsonl",
		codexMeta(codexVersion, member("topExtra", "1")),
		codexRecord("session_meta", object(member("cli_version", str(codexVersion)),
			member("extra", str("x")), member("git", object(member("branch", str("b")), member("deeper", "true"))))),
	)

	report := s.run(codex, path)

	s.Require().Equal([]string{"payload.extra", "payload.git.deeper", "topExtra"}, keyPathsOf(ofKind(report, infer.KindNewKey)))
	row := s.newKey(report, "payload.git.deeper")
	s.Require().Equal("SessionMetaLine", row.Message)
	s.Require().Equal("type=session_meta", row.RecordType)
	s.Require().Equal(codexVersion, row.AppVersion)
	s.Require().Equal(2, row.First.Line)
}

func (s *CheckTestSuite) TestTypeMismatchesNameTheExpectedAndObservedType() {
	cases := []struct {
		name     string
		line     string
		keyPath  string
		detail   string
		observed string
	}{
		{name: "bool given a string", line: s.user(member("isMeta", str("yes"))), keyPath: "isMeta", detail: "bool", observed: "string"},
		{name: "bool given the string true", line: s.user(member("isMeta", str("true"))), keyPath: "isMeta", detail: "bool", observed: "string"},
		{name: "bool given a number", line: s.user(member("isMeta", "1")), keyPath: "isMeta", detail: "bool", observed: "number"},
		{name: "int64 given a non-numeric string", line: s.user(member("sentAtMs", str("12x"))), keyPath: "sentAtMs", detail: "int64", observed: "string"},
		{name: "int64 given a fraction", line: s.user(member("sentAtMs", "1.5")), keyPath: "sentAtMs", detail: "int64", observed: "number"},
		{name: "int64 given an array", line: s.user(member("sentAtMs", "[1]")), keyPath: "sentAtMs", detail: "int64", observed: "array"},
		{name: "int64 beyond its range", line: s.user(member("sentAtMs", "9223372036854775808")), keyPath: "sentAtMs", detail: "int64", observed: "number"},
		{name: "string given a number", line: s.user(member("cwd", "5")), keyPath: "cwd", detail: "string", observed: "number"},
		{name: "message given a string", line: s.user(member("message", str("text"))), keyPath: "message", detail: "UserMessage", observed: "string"},
		{name: "message given an array", line: s.user(member("message", "[]")), keyPath: "message", detail: "UserMessage", observed: "array"},
		{name: "a field of a nested message", line: s.user(member("message", object(member("role", "1")))), keyPath: "message.role", detail: "string", observed: "number"},
		{name: "struct given a string", line: s.user(member("toolLimits", str("x"))), keyPath: "toolLimits", detail: "Struct", observed: "string"},
		{name: "struct given an array", line: s.user(member("toolLimits", "[]")), keyPath: "toolLimits", detail: "Struct", observed: "array"},
		{name: "list value given an object", line: s.user(member("sandboxViolations", "{}")), keyPath: "sandboxViolations", detail: "ListValue", observed: "object"},
		{name: "repeated given a string", line: s.assistantContent(str("text")), keyPath: "message.content", detail: "repeated ContentBlock", observed: "string"},
		{name: "repeated given an object", line: s.assistantContent(`{"type":"text"}`), keyPath: "message.content", detail: "repeated ContentBlock", observed: "object"},
		{name: "a repeated message given a number element", line: s.assistantContent(`[1]`), keyPath: "message.content[]", detail: "ContentBlock", observed: "number"},
		{name: "a field of a repeated element", line: s.assistantContent(`[{"type":5}]`), keyPath: "message.content[].type", detail: "string", observed: "number"},
		{name: "an optional int64", line: claudeRecord("assistant", claudeVersion, member("message", object(member("usage", object(member("input_tokens", str("x"))))))), keyPath: "message.usage.input_tokens", detail: "int64", observed: "string"},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			path := s.write("a.jsonl", tc.line)

			report := s.run(claude, path)

			row := s.one(report, infer.KindTypeMismatch)
			s.Require().Equal(tc.keyPath, row.KeyPath)
			s.Require().Equal(tc.detail, row.Detail)
			s.Require().Equal([]string{tc.observed}, row.Observed)
			s.Require().True(row.Drift)
			s.Require().Equal(revisionV1, row.Revision)
			s.Require().Equal(claudeVersion, row.AppVersion)
			s.Require().Equal(1, row.Count)
			s.Require().Equal(&infer.Location{File: path, Line: 1}, row.First)
			s.Require().Empty(ofKind(report, infer.KindNewKey))
		})
	}
}

func (s *CheckTestSuite) TestValuesProtoJSONReadsAreNotMismatches() {
	cases := map[string]string{
		"an integer":                       `1700000000000`,
		"an integer written as a string":   `"12"`,
		"an integral float":                `1e3`,
		"an integral float with a point":   `1.0`,
		"the largest int64":                `9223372036854775807`,
		"the smallest int64":               `-9223372036854775808`,
		"an integral string with exponent": `"1e3"`,
		"zero":                             `0`,
	}
	for name, raw := range cases {
		s.Run(name, func() {
			path := s.write("a.jsonl", s.user(member("sentAtMs", raw)))

			report := s.run(claude, path)

			s.Require().Empty(ofKind(report, infer.KindTypeMismatch))
		})
	}
}

func (s *CheckTestSuite) TestNullIsNeverAMismatch() {
	for _, key := range []string{"isMeta", "sentAtMs", "cwd", "message", "toolLimits", "sandboxViolations", "toolUseResult"} {
		s.Run(key, func() {
			path := s.write("a.jsonl", s.user(member(key, "null")))

			report := s.run(claude, path)

			s.Require().Empty(driftOf(report))
		})
	}
	s.Run("repeated", func() {
		path := s.write("a.jsonl", s.assistantContent("null"))

		report := s.run(claude, path)

		s.Require().Empty(driftOf(report))
	})
}

func (s *CheckTestSuite) TestANullElementOfARepeatedMessageIsAMismatchLikeProtoJSON() {
	line := s.assistantContent("[null]")
	path := s.write("a.jsonl", line)

	report := s.run(claude, path)

	row := s.one(report, infer.KindTypeMismatch)
	s.Require().Equal("message.content[]", row.KeyPath)
	s.Require().Equal("ContentBlock", row.Detail)
	s.Require().Equal([]string{"null"}, row.Observed)
	s.Require().Error(protojson.Unmarshal([]byte(line), &claudev1.AssistantRecord{}))
}

func (s *CheckTestSuite) TestIntegerLiteralsAtTheEdgesOfTheRangeAgreeWithProtoJSON() {
	for _, raw := range []string{`-9223372036854775809`, `9.223372036854775807e18`, `"+5"`, `1e-400`} {
		s.Run(raw, func() {
			line := claudeRecord("user", claudeVersion, member("sentAtMs", raw))
			path := s.write("a.jsonl", line)

			report := s.run(claude, path)

			rejected := protojson.Unmarshal([]byte(line), &claudev1.UserRecord{}) != nil
			s.Require().Equal(rejected, len(ofKind(report, infer.KindTypeMismatch)) > 0, "protojson rejects: %t", rejected)
		})
	}
}

type agreementCase struct {
	name    string
	vendor  string
	before  []string
	prefix  string
	suffix  string
	record  func() proto.Message
	literal string
	values  []string
}

var scalarLiterals = []string{
	`0`, `-0`, `1`, `-1`, `1.0`, `1e3`, `1E3`, `1.5`, `10E-1`, `0.5e1`,
	`9223372036854775807`, `9223372036854775808`, `-9223372036854775808`,
	`1e19`, `-1e19`, `18446744073709551615`,
	`0.000000000000000000001e21`, `1e20`, `100e-2`, `0e99999999999`, `"1E+2"`,
	`"12"`, `"12x"`, `" 12"`, `"12 "`, `""`, `"1e3"`, `"1.0"`, `"1.5"`, `"0x10"`, `"-0"`, `"x"`,
	`true`, `false`, `null`, `[]`, `[1]`, `{}`,
}

func (s *CheckTestSuite) TestTypeMismatchesAgreeWithWhatProtoJSONRejects() {
	user := func() proto.Message { return &claudev1.UserRecord{} }
	assistant := func() proto.Message { return &claudev1.AssistantRecord{} }
	costState := func() proto.Message { return &claudev1.CostStateRecord{} }
	sessionMeta := func() proto.Message { return &codexv1.SessionMetaLine{} }
	turnContext := func() proto.Message { return &codexv1.TurnContextLine{} }
	const (
		userPrefix      = `{"type":"user","version":"2.1.351",`
		assistantPrefix = `{"type":"assistant","version":"2.1.351",`
		metaPrefix      = `{"type":"session_meta",`
		metaPayload     = `,"payload":{"cli_version":"0.162.1"}}`
		turnPrefix      = `{"type":"turn_context",`
	)
	extremes := []string{`1e400`}
	doubles := []string{
		`1e400`, `"1e400"`, `1e-400`, `"1e-400"`, `"Infinity"`, `"-Infinity"`, `"NaN"`,
		`"inf"`, `"Inf"`, `"nan"`, `"+1.5"`, `" 1.5"`, `"1.5 "`,
	}
	cases := []agreementCase{
		{name: "totalCostUSD", vendor: claude, before: []string{claudeRecord("user", claudeVersion)}, prefix: `{"type":"cost-state",`, suffix: `}`, literal: `"totalCostUSD":%s`, record: costState, values: doubles},
		{name: "isMeta", vendor: claude, prefix: userPrefix, suffix: `}`, literal: `"isMeta":%s`, record: user},
		{name: "sentAtMs", vendor: claude, prefix: userPrefix, suffix: `}`, literal: `"sentAtMs":%s`, record: user, values: extremes},
		{name: "cwd", vendor: claude, prefix: userPrefix, suffix: `}`, literal: `"cwd":%s`, record: user},
		{name: "toolLimits", vendor: claude, prefix: userPrefix, suffix: `}`, literal: `"toolLimits":%s`, record: user, values: []string{`{"a":{"b":[1]}}`}},
		{name: "sandboxViolations", vendor: claude, prefix: userPrefix, suffix: `}`, literal: `"sandboxViolations":%s`, record: user, values: []string{`[{"a":1},"x",1,null,[1]]`}},
		{name: "toolUseResult", vendor: claude, prefix: userPrefix, suffix: `}`, literal: `"toolUseResult":%s`, record: user, values: []string{`{"a":{"b":[1]}}`}},
		{name: "message", vendor: claude, prefix: userPrefix, suffix: `}`, literal: `"message":%s`, record: user,
			values: []string{`{"role":1}`, `{"role":"u"}`, `{"role":null}`, `{"content":5}`, `{"content":[1,"x"]}`}},
		{name: "assistant content", vendor: claude, prefix: assistantPrefix, suffix: `}`, literal: `"message":{"content":%s}`, record: assistant,
			values: []string{`[{"type":"text"}]`, `[{"type":5}]`, `[{"type":null}]`, `[{"is_error":"true"}]`, `["x"]`, `[null]`}},
		{name: "assistant is_error", vendor: claude, prefix: assistantPrefix, suffix: `}`, literal: `"message":{"content":[{"is_error":%s}]}`, record: assistant},
		{name: "assistant text", vendor: claude, prefix: assistantPrefix, suffix: `}`, literal: `"message":{"content":[{"text":%s}]}`, record: assistant},
		{name: "assistant input_tokens", vendor: claude, prefix: assistantPrefix, suffix: `}`, literal: `"message":{"usage":{"input_tokens":%s}}`, record: assistant, values: extremes},
		{name: "assistant apiBlockIndex", vendor: claude, prefix: assistantPrefix, suffix: `}`, literal: `"apiBlockIndex":%s`, record: assistant, values: extremes},
		{name: "codex ordinal", vendor: codex, prefix: metaPrefix, suffix: metaPayload, literal: `"ordinal":%s`, record: sessionMeta, values: extremes},
		{name: "codex account_scoped", vendor: codex, prefix: metaPrefix, suffix: `}`, literal: `"payload":{"cli_version":"0.162.1","account_scoped":%s}`, record: sessionMeta},
		{name: "codex subagent_history_start_ordinal", vendor: codex, prefix: metaPrefix, suffix: `}`, literal: `"payload":{"cli_version":"0.162.1","subagent_history_start_ordinal":%s}`, record: sessionMeta, values: extremes},
		{name: "codex payload", vendor: codex, before: []string{codexMeta(codexVersion)}, prefix: turnPrefix, suffix: `}`, literal: `"payload":%s`, record: turnContext,
			values: []string{`{"turn_id":"t"}`, `{"turn_id":5}`}},
	}
	for _, tc := range cases {
		for _, raw := range append(slices.Clone(scalarLiterals), tc.values...) {
			s.Run(fmt.Sprintf("%s=%s", tc.name, raw), func() {
				line := tc.prefix + fmt.Sprintf(tc.literal, raw) + tc.suffix
				path := s.write("rollout-a.jsonl", append(slices.Clone(tc.before), line)...)

				report := s.run(tc.vendor, path)

				rejected := protojson.Unmarshal([]byte(line), tc.record()) != nil
				mismatches := ofKind(report, infer.KindTypeMismatch)
				s.Require().Empty(ofKind(report, infer.KindNewKey), "the case must not carry a key the schema lacks")
				s.Require().Empty(ofKind(report, infer.KindUnresolvedVersion))
				s.Require().Empty(ofKind(report, infer.KindUnknownRecordType), "the case must reach the record's message")
				s.Require().Equal(rejected, len(mismatches) > 0, "protojson rejects: %t, mismatches: %v, line: %s", rejected, mismatches, line)
			})
		}
	}
}

func (s *CheckTestSuite) TestFieldsNoRecordCarriedAreReportedAsInformational() {
	path := s.write("a.jsonl",
		s.user(member("uuid", str("u")), member("message", object(member("content", str("hi"))))),
		s.user(member("uuid", str("v"))),
	)

	report := s.run(claude, path)

	unseen := map[string]infer.Finding{}
	for _, f := range ofKind(report, infer.KindFieldNeverSeen) {
		if f.Message == "UserRecord" {
			unseen[f.KeyPath] = f
		}
	}
	s.Require().Contains(unseen, "agentId")
	s.Require().Contains(unseen, "message.role")
	s.Require().NotContains(unseen, "uuid")
	s.Require().NotContains(unseen, "message")
	s.Require().NotContains(unseen, "message.content")
	row := unseen["agentId"]
	s.Require().False(row.Drift)
	s.Require().Equal("type=user", row.RecordType)
	s.Require().Equal(revisionV1, row.Revision)
	s.Require().Equal(2, row.Count)
	s.Require().Nil(row.First)
	s.Require().Empty(driftOf(report))
	s.Require().False(report.Drift())
}

func (s *CheckTestSuite) TestFieldsBelowAListAreReportedWithAListMarkerOnceTheListWasSeen() {
	path := s.write("a.jsonl", s.assistantContent(`[{"type":"text"}]`))

	report := s.run(claude, path)

	unseen := map[string]bool{}
	for _, f := range ofKind(report, infer.KindFieldNeverSeen) {
		if f.Message == "AssistantRecord" {
			unseen[f.KeyPath] = true
		}
	}
	s.Require().True(unseen["message.content[].text"])
	s.Require().False(unseen["message.content[].type"])
	s.Require().False(unseen["message.content"])
	s.Require().True(unseen["message.id"])
}

func (s *CheckTestSuite) TestFieldsInsideStructAndValueFieldsAreNeverListedAsUnseen() {
	path := s.write("a.jsonl", s.user(member("toolLimits", `{"a":1}`)))

	report := s.run(claude, path)

	for _, f := range ofKind(report, infer.KindFieldNeverSeen) {
		s.Require().NotContains(f.KeyPath, "toolLimits.")
		s.Require().NotContains(f.KeyPath, "toolUseResult.")
	}
}

func (s *CheckTestSuite) TestRecordTypesNoRecordMatchedAreReportedAsInformational() {
	path := s.write("a.jsonl", s.user())

	report := s.run(claude, path)

	byType := map[string]infer.Finding{}
	for _, f := range ofKind(report, infer.KindRecordTypeNeverSeen) {
		byType[f.RecordType] = f
	}
	s.Require().NotContains(byType, "type=user")
	s.Require().Contains(byType, "type=assistant")
	s.Require().Contains(byType, "type=system,subtype=turn_duration")
	row := byType["type=assistant"]
	s.Require().False(row.Drift)
	s.Require().Equal("AssistantRecord", row.Message)
	s.Require().Equal(revisionV1, row.Revision)
	s.Require().Equal(0, row.Count)
	s.Require().Nil(row.First)
	s.Require().Empty(row.AppVersion)
}

func (s *CheckTestSuite) TestInformationalFindingsAloneAreNotDrift() {
	path := s.write("a.jsonl", s.user())

	report := s.run(claude, path)

	s.Require().NotEmpty(ofKind(report, infer.KindRecordTypeNeverSeen))
	s.Require().NotEmpty(ofKind(report, infer.KindFieldNeverSeen))
	s.Require().Empty(driftOf(report))
	s.Require().False(report.Drift())
}

func (s *CheckTestSuite) TestCodexNeverSeenFindingsNameTheirDiscriminators() {
	path := s.write("rollout-a.jsonl", codexMeta(codexVersion))

	report := s.run(codex, path)

	byType := map[string]bool{}
	for _, f := range ofKind(report, infer.KindRecordTypeNeverSeen) {
		byType[f.RecordType] = true
	}
	s.Require().True(byType["type=turn_context"])
	s.Require().True(byType["type=response_item,payload.type=message"])
	s.Require().False(byType["type=session_meta"])
}
