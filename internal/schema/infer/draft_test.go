package infer_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/suite"
)

type DraftTestSuite struct {
	InferTestSuite
}

func TestDraftTestSuite(t *testing.T) {
	suite.Run(t, new(DraftTestSuite))
}

func (s *DraftTestSuite) foo(members ...string) string {
	return claudeRecord("foo", claudeVersion, members...)
}

func (s *DraftTestSuite) draftOf(vendor string, lines ...string) (draft, path string) {
	path = s.write("rollout-a.jsonl", lines...)
	return s.runDraft(vendor, path).Draft, path
}

func (s *DraftTestSuite) TestAnUnknownTypeIsDraftedAsAMessageWithItsRecordOptionAndFields() {
	draft, path := s.draftOf(claude,
		s.foo(
			member("name", str("x")),
			member("flag", "true"),
			member("count", "1"),
			member("ratio", "1.5"),
			member("nested", `{"a":1}`),
			member("items", `[{"b":"s"}]`),
			member("tags", `["a","b"]`),
			member("empty", "[]"),
			member("opaque", `{"toolu_01234":1}`),
			member("mixed", "1"),
			member("nul", "null"),
		),
		s.foo(member("mixed", str("s"))),
	)

	s.Require().Equal(fmt.Sprintf(`// ergaleia.third_party.claude.v1: unknown record type type=foo, 2 records, first at %s:1
message FooRecord {
  option (ergaleia.logformat.v1.record) = {
    discriminators: [{key_path: "type", value: "foo"}]
  };

  int64 count = 1 [json_name = "count"];
  google.protobuf.ListValue empty = 2 [json_name = "empty"];
  bool flag = 3 [json_name = "flag"];
  repeated FooRecordItems items = 4 [json_name = "items"];
  google.protobuf.Value mixed = 5 [json_name = "mixed"];
  string name = 6 [json_name = "name"];
  FooRecordNested nested = 7 [json_name = "nested"];
  google.protobuf.Value nul = 8 [json_name = "nul"];
  google.protobuf.Struct opaque = 9 [json_name = "opaque"];
  double ratio = 10 [json_name = "ratio"];
  repeated string tags = 11 [json_name = "tags"];
  string type = 12 [json_name = "type"];
  string version = 13 [json_name = "version"];
}

message FooRecordItems {
  string b = 1 [json_name = "b"];
}

message FooRecordNested {
  int64 a = 1 [json_name = "a"];
}

`, path), draft)
}

func (s *DraftTestSuite) TestFieldTypesAreInferredFromTheValuesSeen() {
	cases := []struct {
		name   string
		values []string
		want   string
	}{
		{name: "a string", values: []string{`"s"`}, want: "string"},
		{name: "a boolean", values: []string{`true`}, want: "bool"},
		{name: "an integer", values: []string{`1`}, want: "int64"},
		{name: "a negative integer", values: []string{`-5`}, want: "int64"},
		{name: "a fraction", values: []string{`1.5`}, want: "double"},
		{name: "an exponent", values: []string{`1e3`}, want: "double"},
		{name: "a trailing zero fraction", values: []string{`1.0`}, want: "double"},
		{name: "integers and fractions", values: []string{`1`, `1.5`}, want: "double"},
		{name: "an integer and a null", values: []string{`1`, `null`}, want: "int64"},
		{name: "only null", values: []string{`null`}, want: "google.protobuf.Value"},
		{name: "a number and a string", values: []string{`1`, `"s"`}, want: "google.protobuf.Value"},
		{name: "a boolean and a string", values: []string{`true`, `"s"`}, want: "google.protobuf.Value"},
		{name: "an object and a string", values: []string{`{"x":1}`, `"s"`}, want: "google.protobuf.Value"},
		{name: "an array and an object", values: []string{`[1]`, `{"x":1}`}, want: "google.protobuf.Value"},
		{name: "an empty array", values: []string{`[]`}, want: "google.protobuf.ListValue"},
		{name: "integers in an array", values: []string{`[1,2]`}, want: "repeated int64"},
		{name: "strings in an array", values: []string{`["a"]`}, want: "repeated string"},
		{name: "fractions across arrays", values: []string{`[1]`, `[2.5]`}, want: "repeated double"},
		{name: "objects in an array", values: []string{`[{"x":1}]`}, want: "repeated FooRecordK"},
		{name: "mixed elements in an array", values: []string{`[1,"a"]`}, want: "google.protobuf.ListValue"},
		{name: "an array of arrays", values: []string{`[[1]]`}, want: "google.protobuf.ListValue"},
		{name: "a null element in an array", values: []string{`[null]`}, want: "google.protobuf.ListValue"},
		{name: "objects and numbers in an array", values: []string{`[{"x":1},1]`}, want: "google.protobuf.ListValue"},
		{name: "an empty object", values: []string{`{}`}, want: "google.protobuf.Struct"},
		{name: "an object", values: []string{`{"x":1}`}, want: "FooRecordK"},
		{name: "a key with a hyphen", values: []string{`{"a-b":1}`}, want: "FooRecordK"},
		{name: "a key with a space", values: []string{`{"a b":1}`}, want: "google.protobuf.Struct"},
		{name: "a key that is an id", values: []string{`{"toolu_01234":1}`}, want: "google.protobuf.Struct"},
		{name: "a key with three digits", values: []string{`{"k123":1}`}, want: "FooRecordK"},
		{name: "a key with four digits", values: []string{`{"k1234":1}`}, want: "google.protobuf.Struct"},
		{name: "a key that starts with a digit", values: []string{`{"1a":1}`}, want: "google.protobuf.Struct"},
		{name: "a name object then an id object", values: []string{`{"a":1}`, `{"toolu_01234":1}`}, want: "google.protobuf.Struct"},
		{name: "an id object then a name object", values: []string{`{"toolu_01234":1}`, `{"a":1}`}, want: "google.protobuf.Struct"},
		{name: "a name object, an id object, then a name object", values: []string{`{"a":1}`, `{"toolu_01234":1}`, `{"b":2}`}, want: "google.protobuf.Struct"},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			lines := make([]string, 0, len(tc.values))
			for _, raw := range tc.values {
				lines = append(lines, s.foo(member("k", raw)))
			}

			draft, _ := s.draftOf(claude, lines...)

			s.Require().Contains(draft, "\n  "+tc.want+` k = 1 [json_name = "k"];`+"\n")
		})
	}
}

func (s *DraftTestSuite) objectWithKeys(count int) string {
	members := make([]string, 0, count)
	for i := range count {
		members = append(members, member(fmt.Sprintf("f%c%c", 'a'+i/26, 'a'+i%26), "1"))
	}
	return object(members...)
}

func (s *DraftTestSuite) TestAnObjectWithTooManyKeysIsDraftedAsAStruct() {
	const limit = 256
	cases := []struct {
		name string
		keys int
		want string
	}{
		{name: "at the limit", keys: limit, want: "FooRecordK"},
		{name: "one over the limit", keys: limit + 1, want: "google.protobuf.Struct"},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			draft, _ := s.draftOf(claude, s.foo(member("k", s.objectWithKeys(tc.keys))))

			s.Require().Contains(draft, "\n  "+tc.want+` k = 1 [json_name = "k"];`+"\n")
		})
	}
}

func (s *DraftTestSuite) TestObjectsInAnArrayAreMergedIntoOneMessage() {
	draft, _ := s.draftOf(claude,
		s.foo(member("k", `[{"a":1}]`)),
		s.foo(member("k", `[{"b":"s"},{"a":2.5}]`)),
	)

	s.Require().Contains(draft, "\n  repeated FooRecordK k = 1 [json_name = \"k\"];\n")
	s.Require().Contains(draft, "message FooRecordK {\n  double a = 1 [json_name = \"a\"];\n  string b = 2 [json_name = \"b\"];\n}\n")
}

func (s *DraftTestSuite) TestSeveralDiscriminatorsAreListedOnSeparateLines() {
	draft, _ := s.draftOf(claude, claudeRecord("system", claudeVersion, member("subtype", str("new"))))

	s.Require().Contains(draft, `message NewRecord {
  option (ergaleia.logformat.v1.record) = {
    discriminators: [
      {key_path: "type", value: "system"},
      {key_path: "subtype", value: "new"}
    ]
  };
`)
}

func (s *DraftTestSuite) TestMessageNamesAreBuiltFromTheLastDiscriminatorAndAvoidClashes() {
	cases := []struct {
		name  string
		types []string
		want  []string
	}{
		{name: "a hyphenated value", types: []string{"api-new"}, want: []string{"message ApiNewRecord {"}},
		{name: "an underscored value", types: []string{"stop_hook_x"}, want: []string{"message StopHookXRecord {"}},
		{name: "a value starting with a digit", types: []string{"2fa"}, want: []string{"message X2faRecord {"}},
		{name: "a name the revision already has", types: []string{"Assistant"}, want: []string{"message AssistantRecord2 {"}},
		{name: "two values that give the same name", types: []string{"foo", "Foo"}, want: []string{"message FooRecord {", "message FooRecord2 {"}},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			lines := make([]string, 0, len(tc.types))
			for _, recordType := range tc.types {
				lines = append(lines, claudeRecord(recordType, claudeVersion))
			}

			draft, _ := s.draftOf(claude, lines...)

			for _, want := range tc.want {
				s.Require().Contains(draft, "\n"+want+"\n")
			}
		})
	}
}

func (s *DraftTestSuite) TestUnknownTypesAreDraftedInTheOrderOfTheirNames() {
	draft, _ := s.draftOf(claude,
		claudeRecord("zeta", claudeVersion),
		claudeRecord("alpha", claudeVersion),
	)

	s.Require().Less(strings.Index(draft, "type=alpha"), strings.Index(draft, "type=zeta"))
}

func (s *DraftTestSuite) TestARecordWithoutATypeIsListedButNotDrafted() {
	draft, path := s.draftOf(claude, object(member("version", str(claudeVersion)), member("x", "1")))

	s.Require().Equal(fmt.Sprintf(`// ergaleia.third_party.claude.v1: unknown record type (none), 1 records, first at %s:1
// not drafted: the records hold no value at any discriminator key path

`, path), draft)
}

func (s *DraftTestSuite) TestAnUnknownTypeWithAKeyThatIsNotAFieldNameStillDraftsItsOtherTopLevelFields() {
	draft, _ := s.draftOf(claude, s.foo(member("name", str("a")), member("@id", str("x"))))

	s.Require().Regexp(`(?m)^  string name = \d+ \[json_name = "name"\];$`, draft)
}

func topLevelKey(i int) string {
	return fmt.Sprintf("f%c%c", 'a'+i/26, 'a'+i%26)
}

func notDraftedLines(draft string) []string {
	var lines []string
	for line := range strings.Lines(draft) {
		if strings.HasPrefix(line, "  // not drafted:") {
			lines = append(lines, strings.TrimSuffix(line, "\n"))
		}
	}
	return lines
}

func (s *DraftTestSuite) TestTopLevelKeysPastTheFieldLimitAreNotedAndNotDrafted() {
	const (
		limit = 256
		fixed = 2
	)
	cases := []struct {
		name  string
		extra int
	}{
		{name: "one under the limit", extra: limit - fixed - 1},
		{name: "exactly at the limit", extra: limit - fixed},
		{name: "one over the limit", extra: limit - fixed + 1},
		{name: "well over the limit", extra: 300},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			keys := make([]string, 0, tc.extra)
			members := make([]string, 0, tc.extra)
			for i := range tc.extra {
				keys = append(keys, topLevelKey(i))
				members = append(members, member(keys[i], "1"))
			}
			dropped := keys[min(limit-fixed, len(keys)):]
			var want []string
			for _, key := range slices.Sorted(slices.Values(dropped)) {
				want = append(want, fmt.Sprintf("  // not drafted: key %q is past the limit of %d fields", key, limit))
			}

			draft, _ := s.draftOf(claude, s.foo(members...))

			s.Require().Equal(want, notDraftedLines(draft))
			s.Require().Len(regexp.MustCompile(`(?m)^  \S+ \S+ = \d+ \[json_name = `).FindAllString(draft, -1), min(tc.extra, limit-fixed)+fixed)
			for _, key := range dropped {
				s.Require().NotContains(draft, fmt.Sprintf("[json_name = %q]", key))
			}
			if len(dropped) == 0 {
				return
			}
			s.Require().Contains(draft, "  };\n\n"+strings.Join(want, "\n")+"\n  int64 faa = 1 [json_name = \"faa\"];\n")
			s.Require().Contains(draft, fmt.Sprintf("  int64 %s = ", keys[limit-fixed-1]))
			s.Require().Contains(draft, "  string version = 256 [json_name = \"version\"];\n")
		})
	}
}

func (s *DraftTestSuite) TestTopLevelKeysThatAreNotFieldNamesAreNotedAndNotDrafted() {
	draft, _ := s.draftOf(claude, s.foo(
		member("name", str("a")),
		member("toolu_01234", "1"),
		member("a b", "1"),
		member("@id", "1"),
		member("1a", "1"),
		member("k1234", "1"),
	))

	s.Require().Contains(draft, "  };\n\n"+strings.Join([]string{
		`  // not drafted: key "1a" is not a field name`,
		`  // not drafted: key "@id" is not a field name`,
		`  // not drafted: key "a b" is not a field name`,
		`  // not drafted: key "k1234" is not a field name`,
		`  // not drafted: key "toolu_01234" is not a field name`,
	}, "\n")+"\n  string name = 1 [json_name = \"name\"];\n")
	s.Require().Len(notDraftedLines(draft), 5)
}

func (s *DraftTestSuite) TestAKeyThatIsNotAFieldNameIsNotedAsSuchEvenOnceTheLimitIsReached() {
	const limit = 256
	members := make([]string, 0, limit)
	for i := range limit - 2 {
		members = append(members, member(topLevelKey(i), "1"))
	}
	members = append(members, member("@id", "1"), member(topLevelKey(limit), "1"))

	draft, _ := s.draftOf(claude, s.foo(members...))

	s.Require().Equal([]string{
		`  // not drafted: key "@id" is not a field name`,
		fmt.Sprintf(`  // not drafted: key %q is past the limit of 256 fields`, topLevelKey(limit)),
	}, notDraftedLines(draft))
}

func (s *DraftTestSuite) TestNewKeysAreDraftedAsFieldsNumberedAfterTheHighestOne() {
	draft, _ := s.draftOf(claude, claudeRecord("user", claudeVersion,
		member("foo-bar", "1"),
		member("fooBar", str("s")),
		member("sourceToolUseId", str("x")),
		member("HTTPServer", "true"),
		member("9lives", "1.5"),
		member("fooSourceToolUseID", "null"),
		member("message", object(member("role", str("user")), member("content", str("c")), member("newThing", str("v")))),
	))

	s.Require().Equal(`// ergaleia.third_party.claude.v1.UserMessage: new keys, fields to append
  string new_thing = 3 [json_name = "newThing"];

// ergaleia.third_party.claude.v1.UserRecord: new keys, fields to append
  double field_9lives = 81 [json_name = "9lives"];
  bool http_server = 82 [json_name = "HTTPServer"];
  int64 foo_bar = 83 [json_name = "foo-bar"];
  string foo_bar_2 = 84 [json_name = "fooBar"];
  google.protobuf.Value foo_source_tool_use_id = 85 [json_name = "fooSourceToolUseID"];
  string source_tool_use_id_2 = 86 [json_name = "sourceToolUseId"];

`, draft)
}

func (s *DraftTestSuite) TestNewKeysAreDraftedUnderSnakeCaseFieldNames() {
	cases := map[string]string{
		"snake_case": "snake_case",
		"CamelCase":  "camel_case",
		"camelCase":  "camel_case",
		"ID":         "id",
		"userID":     "user_id",
		"a1B":        "a1_b",
		"a__b":       "a_b",
		"a-.b":       "a_b",
		"-lead-":     "lead",
		"9":          "field_9",
		"HTTPServer": "http_server",
	}
	for key, want := range cases {
		s.Run(key, func() {
			draft, _ := s.draftOf(claude, claudeRecord("user", claudeVersion, member(key, "1")))

			s.Require().Contains(draft, fmt.Sprintf("\n  int64 %s = 81 [json_name = %q];\n", want, key))
		})
	}
}

func (s *DraftTestSuite) TestANewKeyHoldingAnObjectIsDraftedWithItsNestedMessages() {
	draft, _ := s.draftOf(claude, claudeRecord("user", claudeVersion, member("extra", `{"x":1,"y":[{"z":"s"}]}`)))

	s.Require().Equal(`// ergaleia.third_party.claude.v1.UserRecord: new keys, fields to append
  UserRecordExtra extra = 81 [json_name = "extra"];

message UserRecordExtra {
  int64 x = 1 [json_name = "x"];
  repeated UserRecordExtraY y = 2 [json_name = "y"];
}

message UserRecordExtraY {
  string z = 1 [json_name = "z"];
}

`, draft)
}

func (s *DraftTestSuite) TestANewKeySeenWithDifferentTypesIsDraftedAsAValue() {
	draft, _ := s.draftOf(claude,
		claudeRecord("user", claudeVersion, member("extra", "1")),
		claudeRecord("user", claudeVersion, member("extra", str("s"))),
	)

	s.Require().Contains(draft, "  google.protobuf.Value extra = 81 [json_name = \"extra\"];\n")
}

func (s *DraftTestSuite) TestNewKeysOfNestedCodexMessagesAreNumberedWithinTheirOwnMessage() {
	draft, _ := s.draftOf(codex, codexMeta(codexVersion,
		member("topExtra", "1"),
	), codexRecord("session_meta", object(member("cli_version", str(codexVersion)), member("extra", "true"))))

	s.Require().Contains(draft, "// ergaleia.third_party.codex.v1.SessionMeta: new keys, fields to append\n  bool extra = 25 [json_name = \"extra\"];\n")
	s.Require().Contains(draft, "// ergaleia.third_party.codex.v1.SessionMetaLine: new keys, fields to append\n  int64 top_extra = 5 [json_name = \"topExtra\"];\n")
}

func (s *DraftTestSuite) TestACodexUnknownTypeIsDraftedWithItsPayloadAsANestedMessage() {
	draft, path := s.draftOf(codex,
		codexMeta(codexVersion),
		codexRecord("newtop", object(member("type", str("x")), member("detail", "1")), member("ordinal", "3")),
	)

	s.Require().Equal(fmt.Sprintf(`// ergaleia.third_party.codex.v1: unknown record type type=newtop, 1 records, first at %s:2
message NewtopLine {
  option (ergaleia.logformat.v1.record) = {
    discriminators: [{key_path: "type", value: "newtop"}]
  };

  int64 ordinal = 1 [json_name = "ordinal"];
  NewtopLinePayload payload = 2 [json_name = "payload"];
  string timestamp = 3 [json_name = "timestamp"];
  string type = 4 [json_name = "type"];
}

message NewtopLinePayload {
  int64 detail = 1 [json_name = "detail"];
  string type = 2 [json_name = "type"];
}

`, path), draft)
}

func (s *DraftTestSuite) TestACodexPayloadTypeIsADiscriminatorOfItsOwn() {
	draft, _ := s.draftOf(codex,
		codexMeta(codexVersion),
		codexRecord("response_item", object(member("type", str("bar")))),
	)

	s.Require().Contains(draft, `message BarLine {
  option (ergaleia.logformat.v1.record) = {
    discriminators: [
      {key_path: "type", value: "response_item"},
      {key_path: "payload.type", value: "bar"}
    ]
  };
`)
}

func (s *DraftTestSuite) TestWithoutTheDraftOptionNothingIsDrafted() {
	path := s.write("a.jsonl",
		s.foo(member("a", "1")),
		claudeRecord("user", claudeVersion, member("extra", "1")),
	)
	report := s.run(claude, path)
	var text, data bytes.Buffer

	s.Require().NoError(report.WriteText(&text))
	s.Require().NoError(report.WriteJSON(&data))

	s.Require().Empty(report.Draft)
	s.Require().NotContains(text.String(), "option (ergaleia.logformat.v1.record)")
	s.Require().NotContains(text.String(), "json_name")
	var keys map[string]json.RawMessage
	s.Require().NoError(json.Unmarshal(data.Bytes(), &keys))
	s.Require().NotContains(keys, "draft")
}

func (s *DraftTestSuite) TestTheDraftFollowsTheTableInTextAndIsAKeyInJSON() {
	path := s.write("a.jsonl", s.foo(member("a", "1")))
	report := s.runDraft(claude, path)
	var text, data bytes.Buffer

	s.Require().NoError(report.WriteText(&text))
	s.Require().NoError(report.WriteJSON(&data))

	s.Require().NotEmpty(report.Draft)
	s.Require().True(strings.HasSuffix(text.String(), "\n"+report.Draft))
	s.Require().Less(strings.Index(text.String(), "unknown record type"), strings.Index(text.String(), "message FooRecord"))
	var decoded struct {
		Draft string `json:"draft"`
	}
	s.Require().NoError(json.Unmarshal(data.Bytes(), &decoded))
	s.Require().Equal(report.Draft, decoded.Draft)
}

func (s *DraftTestSuite) TestAConformingLogHasNothingToDraft() {
	path := s.write("a.jsonl", claudeRecord("user", claudeVersion))
	var data bytes.Buffer

	report := s.runDraft(claude, path)
	s.Require().NoError(report.WriteJSON(&data))

	s.Require().Empty(report.Draft)
	s.Require().NotContains(data.String(), `"draft"`)
}

func (s *DraftTestSuite) TestAskingForADraftDoesNotChangeTheFindings() {
	path := s.write("a.jsonl",
		s.foo(member("a", "1")),
		claudeRecord("user", claudeVersion, member("extra", "1"), member("isMeta", str("x"))),
	)

	plain := s.run(claude, path)
	drafted := s.runDraft(claude, path)

	s.Require().Equal(plain.Findings, drafted.Findings)
	s.Require().Equal(plain.Records, drafted.Records)
	s.Require().Equal(plain.Files, drafted.Files)
}
