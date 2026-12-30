package infer_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/suite"

	"github.com/abrosimov/ergaleia/schema/infer"
)

var errSink = errors.New("sink failed")

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errSink }

type ReportTestSuite struct {
	InferTestSuite
}

func TestReportTestSuite(t *testing.T) {
	suite.Run(t, new(ReportTestSuite))
}

func (s *ReportTestSuite) mixedReport() *infer.Report {
	a := s.write("a.jsonl",
		"not json",
		claudeRecord("user", claudeVersion, member("fooBar", "1"), member("isMeta", str("yes"))),
		claudeRecord("foo", claudeVersion),
		claudeRecord("user", "2.1.200", member("fooBar", str("s")), member("message", object(member("newThing", "1")))),
		claudeRecord("assistant", "2.1.100"),
	)
	b := s.write("b.jsonl", claudeRecord("user", "", member("zzz", "1")))
	return s.run(claude, a, b)
}

func (s *ReportTestSuite) TestAKeyInTwoFilesAndTwoVersionsGivesOneRowPerVersionWithSummedCounts() {
	a := s.write("a.jsonl",
		claudeRecord("user", claudeVersion, member("zzz", "1")),
		claudeRecord("user", claudeVersion),
		claudeRecord("user", claudeVersion, member("zzz", "1")),
	)
	b := s.write("b.jsonl", claudeRecord("user", claudeVersion, member("zzz", "1")))
	c := s.write("c.jsonl", claudeRecord("user", "2.1.360", member("zzz", "1")))

	report := s.run(claude, a, b, c)

	rows := ofKind(report, infer.KindNewKey)
	s.Require().Len(rows, 2)
	s.Require().Equal(claudeVersion, rows[0].AppVersion)
	s.Require().Equal(3, rows[0].Count)
	s.Require().Equal(&infer.Location{File: a, Line: 1}, rows[0].First)
	s.Require().Equal("2.1.360", rows[1].AppVersion)
	s.Require().Equal(1, rows[1].Count)
	s.Require().Equal(&infer.Location{File: c, Line: 1}, rows[1].First)
}

func (s *ReportTestSuite) TestRowsAreOrderedByNumericVersionNotByText() {
	path := s.write("a.jsonl",
		claudeRecord("user", "2.2.0", member("zzz", "1")),
		claudeRecord("user", "2.1.1000", member("zzz", "1")),
		claudeRecord("user", "2.1.200", member("zzz", "1")),
	)

	report := s.run(claude, path)

	var versions []string
	for _, row := range ofKind(report, infer.KindNewKey) {
		versions = append(versions, row.AppVersion)
	}
	s.Require().Equal([]string{"2.1.200", "2.1.1000", "2.2.0"}, versions)
}

func (s *ReportTestSuite) TestPrereleaseNumbersAreOrderedNumericallyNotByText() {
	path := s.write("rollout-a.jsonl",
		codexMeta("0.154.0-alpha.10"),
		codexMeta("0.154.0-alpha.9"),
		codexMeta("0.154.0-alpha.2"),
	)

	report := s.run(codex, path)

	var versions []string
	for _, row := range ofKind(report, infer.KindUnresolvedVersion) {
		versions = append(versions, row.AppVersion)
	}
	s.Require().Equal([]string{"0.154.0-alpha.2", "0.154.0-alpha.9", "0.154.0-alpha.10"}, versions)
}

func (s *ReportTestSuite) TestPrereleaseIdentifiersAreOrderedAsSemVerSectionElevenSays() {
	cases := []struct {
		name          string
		lower, higher string
	}{
		{name: "a shorter set of identifiers is lower", lower: "alpha", higher: "alpha.1"},
		{name: "a numeric identifier is lower than an alphanumeric one", lower: "1", higher: "alpha"},
		{name: "a numeric identifier is lower than an alphanumeric one after a shared one", lower: "alpha.1", higher: "alpha.beta"},
		{name: "numeric identifiers compare as numbers", lower: "alpha.2", higher: "alpha.10"},
		{name: "numeric identifiers compare as numbers when only the digit count differs", lower: "alpha.9", higher: "alpha.10"},
		{name: "alphanumeric identifiers compare as text", lower: "alpha", higher: "beta"},
		{name: "uppercase sorts before lowercase", lower: "Z", higher: "a"},
		{name: "a longer identifier with the same start is higher", lower: "alpha", higher: "alphabet"},
		{name: "an earlier identifier decides before a later one", lower: "alpha.9.9", higher: "beta.1"},
		{name: "any prerelease is lower than the release", lower: "rc.1", higher: ""},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			versionOf := func(prerelease string) string {
				if prerelease == "" {
					return "0.154.0"
				}
				return "0.154.0-" + prerelease
			}
			want := []string{versionOf(tc.lower), versionOf(tc.higher)}
			for name, lines := range map[string][]string{
				"lower first":  {codexMeta(want[0]), codexMeta(want[1])},
				"higher first": {codexMeta(want[1]), codexMeta(want[0])},
			} {
				s.Run(name, func() {
					path := s.write("rollout-a.jsonl", lines...)

					report := s.run(codex, path)

					var versions []string
					for _, row := range ofKind(report, infer.KindUnresolvedVersion) {
						versions = append(versions, row.AppVersion)
					}
					s.Require().Equal(want, versions)
				})
			}
		})
	}
}

func (s *ReportTestSuite) TestPrereleasesFollowTheSemVerSpecificationExampleChain() {
	chain := []string{
		"0.154.0-alpha", "0.154.0-alpha.1", "0.154.0-alpha.beta", "0.154.0-beta",
		"0.154.0-beta.2", "0.154.0-beta.11", "0.154.0-rc.1", "0.154.0",
	}
	lines := make([]string, 0, len(chain))
	for _, version := range slices.Backward(chain) {
		lines = append(lines, codexMeta(version))
	}
	path := s.write("rollout-a.jsonl", lines...)

	report := s.run(codex, path)

	var versions []string
	for _, row := range ofKind(report, infer.KindUnresolvedVersion) {
		versions = append(versions, row.AppVersion)
	}
	s.Require().Equal(chain, versions)
}

func (s *ReportTestSuite) TestDriftRowsPrecedeInformationalOnes() {
	report := s.mixedReport()

	firstInformational := slices.IndexFunc(report.Findings, func(f infer.Finding) bool { return !f.Drift })
	s.Require().Positive(firstInformational)
	for i, f := range report.Findings {
		s.Require().Equal(i < firstInformational, f.Drift, "row %d is %s", i, f.Kind)
	}
}

func (s *ReportTestSuite) TestEveryKindOfDriftAndNoiseShowsUpInTheMixedReport() {
	report := s.mixedReport()

	for _, kind := range []infer.Kind{
		infer.KindInvalidJSON, infer.KindUnresolvedVersion, infer.KindUnknownRecordType, infer.KindNewKey,
		infer.KindTypeMismatch, infer.KindRecordTypeNeverSeen, infer.KindFieldNeverSeen,
	} {
		s.Require().NotEmpty(ofKind(report, kind), "kind %s", kind)
	}
}

func (s *ReportTestSuite) TestTheReportIsIdenticalAcrossRuns() {
	first := s.mixedReport()
	var want bytes.Buffer
	s.Require().NoError(first.WriteJSON(&want))
	for range 8 {
		var got bytes.Buffer
		s.Require().NoError(s.mixedReport().WriteJSON(&got))

		s.Require().Equal(want.String(), got.String())
	}
}

func (s *ReportTestSuite) TestKindsKnowWhetherTheyAreDrift() {
	drift := []infer.Kind{
		infer.KindInvalidJSON, infer.KindUnresolvedVersion, infer.KindUnknownRecordType, infer.KindNewKey, infer.KindTypeMismatch,
	}
	for _, kind := range drift {
		s.Require().True(kind.Drift(), kind)
	}
	s.Require().False(infer.KindRecordTypeNeverSeen.Drift())
	s.Require().False(infer.KindFieldNeverSeen.Drift())
}

func (s *ReportTestSuite) TestAnUndeclaredEnumNumberIsDrift() {
	s.Require().Equal(infer.Kind("unknown_enum_value"), infer.KindUnknownEnumValue)
	s.Require().True(infer.Kind("unknown_enum_value").Drift())
	report, _ := s.runSteps(swatchStep(varintField(colourField, undeclaredColour)))
	var out bytes.Buffer

	s.Require().NoError(report.WriteText(&out))

	s.Require().True(s.one(report, infer.KindUnknownEnumValue).Drift)
	s.Require().True(report.Drift())
	s.Require().Contains(out.String(), "unknown enum value")
}

func (s *ReportTestSuite) TestAnUndeclaredEnumNumberSortsAfterAnUnknownFieldAndBeforeATypeMismatchWhateverTheOrderOfTheRecords() {
	steps := [][]byte{
		attachmentStep(typeURL(frameMessage), bytesField(1, anyValue(typeURL("no.such.Message"), []byte{1, 2, 3}))),
		swatchStep(varintField(colourField, undeclaredColour)),
		swatchStep(bytesField(colourField, []byte("x"))),
	}
	want := []infer.Kind{infer.KindUnknownField, infer.KindUnknownEnumValue, infer.KindTypeMismatch}
	for _, order := range [][]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
		s.Run(fmt.Sprint(order), func() {
			ordered := make([][]byte, 0, len(order))
			for _, i := range order {
				ordered = append(ordered, steps[i])
			}

			report, _ := s.runSteps(ordered...)

			kinds := make([]infer.Kind, 0, len(report.Findings))
			for _, row := range report.Findings {
				kinds = append(kinds, row.Kind)
				s.Require().Equal("attachments[].colour", row.KeyPath, "row: %+v", row)
				s.Require().Equal(agyVersion, row.AppVersion)
				s.Require().Equal(agyRevision, row.Revision)
				s.Require().Empty(row.RecordType)
			}
			s.Require().Equal(want, kinds)
		})
	}
}

func (s *ReportTestSuite) TestAReportHasDriftOnlyWhenARowIsDrift() {
	s.Require().False((&infer.Report{}).Drift())
	s.Require().False((&infer.Report{Findings: []infer.Finding{{Kind: infer.KindFieldNeverSeen}}}).Drift())
	s.Require().True((&infer.Report{Findings: []infer.Finding{
		{Kind: infer.KindFieldNeverSeen},
		{Kind: infer.KindNewKey, Drift: true},
	}}).Drift())
}

func (s *ReportTestSuite) TestJSONRoundTripsAndCarriesTheDocumentedKeys() {
	report := s.mixedReport()
	var out bytes.Buffer

	s.Require().NoError(report.WriteJSON(&out))

	s.Require().True(strings.HasSuffix(out.String(), "\n"))
	var decoded infer.Report
	s.Require().NoError(json.Unmarshal(out.Bytes(), &decoded))
	again, err := json.Marshal(decoded)
	s.Require().NoError(err)
	original, err := json.Marshal(report)
	s.Require().NoError(err)
	s.Require().JSONEq(string(original), string(again))
	var generic struct {
		Vendor   string `json:"vendor"`
		Files    int    `json:"files"`
		Records  int    `json:"records"`
		Findings []map[string]json.RawMessage
		Draft    *string `json:"draft"`
	}
	s.Require().NoError(json.Unmarshal(out.Bytes(), &generic))
	s.Require().Equal("claude", generic.Vendor)
	s.Require().Equal(2, generic.Files)
	s.Require().Equal(6, generic.Records)
	s.Require().Nil(generic.Draft)
	for _, row := range generic.Findings {
		s.Require().Contains(row, "kind")
		s.Require().Contains(row, "drift")
		s.Require().Contains(row, "count")
	}
}

func (s *ReportTestSuite) TestJSONOfAReportWithoutFindingsHasAnEmptyArray() {
	path := s.writeRaw("a.jsonl", "")
	var out bytes.Buffer

	s.Require().NoError(s.run(claude, path).WriteJSON(&out))

	s.Require().Contains(out.String(), `"findings": []`)
	s.Require().NotContains(out.String(), "null")
	s.Require().NotContains(out.String(), `"draft"`)
}

func (s *ReportTestSuite) TestJSONLeavesOutTheLocationOfARowThatHasNone() {
	path := s.write("a.jsonl", claudeRecord("user", claudeVersion))
	var out bytes.Buffer

	s.Require().NoError(s.run(claude, path).WriteJSON(&out))

	var decoded struct {
		Findings []struct {
			Kind  string          `json:"kind"`
			First json.RawMessage `json:"first"`
		}
	}
	s.Require().NoError(json.Unmarshal(out.Bytes(), &decoded))
	s.Require().NotEmpty(decoded.Findings)
	for _, f := range decoded.Findings {
		s.Require().Equal(strings.HasSuffix(f.Kind, "never_seen"), f.First == nil, f.Kind)
	}
}

func (s *ReportTestSuite) TestTextOfAReportWithoutFindingsIsTheHeaderAlone() {
	path := s.writeRaw("a.jsonl", "")
	var out bytes.Buffer

	s.Require().NoError(s.run(claude, path).WriteText(&out))

	s.Require().Equal("claude: 1 files, 0 records, 0 drift findings, 0 informational\n", out.String())
}

func (s *ReportTestSuite) TestTextHasAHeaderAndATableRowPerFinding() {
	path := s.write("a.jsonl", claudeRecord("user", claudeVersion, member("fooBar", "1")))
	report := s.run(claude, path)
	var out bytes.Buffer

	s.Require().NoError(report.WriteText(&out))

	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	informational := len(report.Findings) - 1
	s.Require().Equal("claude: 1 files, 1 records, 1 drift findings, "+strconv.Itoa(informational)+" informational", lines[0])
	s.Require().Empty(lines[1])
	s.Require().Equal([]string{"FINDING", "VERSION", "REVISION", "RECORD", "TYPE", "MESSAGE", "KEY", "PATH", "DETAIL", "OBSERVED", "COUNT", "FIRST"},
		strings.Fields(lines[2]))
	s.Require().Len(lines, 3+len(report.Findings))
	fields := strings.Fields(lines[3])
	s.Require().Equal([]string{"new", "key", claudeVersion, revisionV1, "type=user", "UserRecord", "fooBar", "-", "number", "1", path + ":1"}, fields)
}

func (s *ReportTestSuite) TestTextShowsADashForACellWithNothingInIt() {
	path := s.write("a.jsonl", claudeRecord("user", claudeVersion))
	report := s.run(claude, path)
	var out bytes.Buffer

	s.Require().NoError(report.WriteText(&out))

	var row string
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(line, "record type never seen") {
			row = line
			break
		}
	}
	s.Require().NotEmpty(row)
	fields := strings.Fields(row)
	s.Require().Equal([]string{"0", "-"}, fields[len(fields)-2:])
}

func (s *ReportTestSuite) TestTextJoinsSeveralObservedTypesWithABar() {
	path := s.write("a.jsonl",
		claudeRecord("user", claudeVersion, member("fooBar", "1")),
		claudeRecord("user", claudeVersion, member("fooBar", str("s"))),
	)
	var out bytes.Buffer

	s.Require().NoError(s.run(claude, path).WriteText(&out))

	s.Require().Contains(out.String(), "number|string")
}

func (s *ReportTestSuite) TestWritingTheReportFailsWhenTheWriterFails() {
	path := s.write("a.jsonl", claudeRecord("user", claudeVersion))
	report := s.run(claude, path)

	s.Require().ErrorIs(report.WriteText(failingWriter{}), errSink)
	s.Require().ErrorIs(report.WriteJSON(failingWriter{}), errSink)
}
