package infer_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/suite"
	"google.golang.org/protobuf/encoding/protowire"

	// Registers the Antigravity step message, which a harness of that vendor must link in for infer to find it.
	_ "github.com/abrosimov/ergaleia-proto/ergaleia/third_party/antigravity/v1_6_4/third_party/gemini_coder/proto"

	"github.com/abrosimov/ergaleia/harness"
	"github.com/abrosimov/ergaleia/schema/infer"
)

const (
	assumedKeyPath         = "the assumed harness version"
	reasonNotInCatalogue   = "no catalogue entry for the version"
	reasonNoStepMessage    = "catalogue entry names no step message"
	reasonNoMetadataMsg    = "catalogue entry names no metadata message"
	agyVendor              = "antigravity"
	agyVersion             = "1.6.4"
	agyRevision            = "v1_6_4"
	agyStepMessage         = "antigravity.v1_6_4.gemini_coder.Step"
	spyVersionKey          = "the spy's version key"
	unknownStepFieldNumber = protowire.Number(999)
)

var errReadFailed = errors.New("the log could not be read")

type memoryHarness struct {
	name       string
	isLog      func(fileName string) bool
	records    []harness.Record
	versionKey string
	versionOf  func(harness.Record) string
	readErr    error

	afterRecord func()

	readPaths       []string
	versionsPaths   []string
	versionOfCalls  []int
	versionKeyCalls int
}

func (h *memoryHarness) Name() string { return h.name }

func (h *memoryHarness) Describe() string { return "in-memory records" }

func (h *memoryHarness) IsLog(fileName string) bool {
	if h.isLog == nil {
		return false
	}
	return h.isLog(fileName)
}

func (h *memoryHarness) ReadLog(_ context.Context, path string, visit func(harness.Record) error) error {
	h.readPaths = append(h.readPaths, path)
	if h.readErr != nil {
		return h.readErr
	}
	for _, record := range h.records {
		if err := visit(record); err != nil {
			return err
		}
		if h.afterRecord != nil {
			h.afterRecord()
		}
	}
	return nil
}

func (h *memoryHarness) VersionKey() string {
	h.versionKeyCalls++
	return h.versionKey
}

func (h *memoryHarness) Versions(path string) func(harness.Record) string {
	h.versionsPaths = append(h.versionsPaths, path)
	return func(record harness.Record) string {
		h.versionOfCalls = append(h.versionOfCalls, record.Line)
		if h.versionOf == nil {
			return ""
		}
		return h.versionOf(record)
	}
}

func unknownVarintStep() []byte {
	return protowire.AppendVarint(protowire.AppendTag(nil, unknownStepFieldNumber, protowire.VarintType), 1)
}

func (s *InferTestSuite) agySteps(count int) []harness.Record {
	records := make([]harness.Record, 0, count)
	for line := 1; line <= count; line++ {
		records = append(records, harness.Record{Line: line, Proto: unknownVarintStep()})
	}
	return records
}

func (s *InferTestSuite) spyOnAgy(versionOf func(harness.Record) string) *memoryHarness {
	return &memoryHarness{
		name:       agyVendor,
		records:    s.agySteps(3),
		versionKey: spyVersionKey,
		versionOf:  versionOf,
	}
}

func (s *InferTestSuite) runWith(h harness.Harness, opts infer.Options) *infer.Report {
	report, err := infer.Run(s.T().Context(), h, opts)
	s.Require().NoError(err)
	return report
}

type AssumeVersionTestSuite struct {
	InferTestSuite
}

func TestAssumeVersionTestSuite(t *testing.T) {
	suite.Run(t, new(AssumeVersionTestSuite))
}

func (s *AssumeVersionTestSuite) assuming(vendor, assumed string, paths ...string) *infer.Report {
	return s.runWith(s.harnessFor(vendor), infer.Options{Paths: paths, AssumeHarnessVersion: assumed})
}

func (s *AssumeVersionTestSuite) TestClaudeRecordsResolveAsTheAssumedVersionWhateverTheyCarry() {
	path := s.write("a.jsonl",
		claudeRecord("user", "1.0.0", member("zzz", "1")),
		claudeRecord("user", "abc", member("zzz", "1")),
		claudeRecord("user", "", member("zzz", "1")),
		claudeRecord("user", "2.1.200", member("zzz", "1")),
		claudeRecord("user", claudeVersion, member("zzz", "1")),
	)

	report := s.assuming(claude, "2.1.351", path)

	s.Require().Empty(ofKind(report, infer.KindUnresolvedVersion))
	row := s.newKey(report, "zzz")
	s.Require().Equal("2.1.351", row.AppVersion)
	s.Require().Equal(revisionV1, row.Revision)
	s.Require().Equal(5, row.Count)
}

func (s *AssumeVersionTestSuite) TestTheAssumedVersionPicksTheRowEvenWhenTheRecordsCarryAResolvableOne() {
	path := s.write("a.jsonl", claudeRecord("user", claudeVersion, member("zzz", "1")))

	report := s.assuming(claude, "2.1.200", path)

	s.Require().Equal("2.1.200", s.newKey(report, "zzz").AppVersion)
}

func (s *AssumeVersionTestSuite) TestAnAssumedVersionWithoutACatalogueEntryLeavesEveryRecordUnresolved() {
	cases := []struct {
		name    string
		assumed string
		reason  string
	}{
		{name: "below every entry", assumed: "1.0.0", reason: reasonBelowCatalogue},
		{name: "not dotted numbers", assumed: "v2.1.351", reason: reasonUnparseable},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			path := s.write("a.jsonl",
				claudeRecord("user", claudeVersion, member("zzz", "1")),
				claudeRecord("user", claudeVersion, member("zzz", "1")),
				claudeRecord("user", "", member("zzz", "1")),
			)

			report := s.assuming(claude, tc.assumed, path)

			row := s.one(report, infer.KindUnresolvedVersion)
			s.Require().Equal(assumedKeyPath, row.KeyPath)
			s.Require().Equal(tc.reason, row.Detail)
			s.Require().Equal(tc.assumed, row.AppVersion)
			s.Require().Equal(3, row.Count)
			s.Require().Empty(row.Revision)
			s.Require().True(row.Drift)
			s.Require().Empty(ofKind(report, infer.KindNewKey))
		})
	}
}

func (s *AssumeVersionTestSuite) TestWithoutAnAssumptionTheRecordsOwnVersionIsUsedAndNamedAtItsKey() {
	path := s.write("a.jsonl",
		claudeRecord("user", "1.0.0", member("zzz", "1")),
		claudeRecord("user", claudeVersion, member("zzz", "1")),
	)

	report := s.run(claude, path)

	row := s.one(report, infer.KindUnresolvedVersion)
	s.Require().Equal("version", row.KeyPath)
	s.Require().Equal("1.0.0", row.AppVersion)
	s.Require().Equal(claudeVersion, s.newKey(report, "zzz").AppVersion)
}

func (s *AssumeVersionTestSuite) TestAnAssumptionDoesNotHideInvalidLines() {
	path := s.write("a.jsonl", "not json", "[1]", claudeRecord("user", "", member("zzz", "1")))

	report := s.assuming(claude, claudeVersion, path)

	s.Require().Len(ofKind(report, infer.KindInvalidJSON), 2)
	s.Require().Equal(3, s.newKey(report, "zzz").First.Line)
	s.Require().Empty(ofKind(report, infer.KindUnresolvedVersion))
}

func (s *AssumeVersionTestSuite) TestCodexRecordsResolveAsTheAssumedVersionWhateverTheyCarry() {
	path := s.write("rollout-a.jsonl",
		codexMeta("0.100.0", member("zzz", "1")),
		codexMeta("latest", member("zzz", "1")),
		codexMeta(codexVersion, member("zzz", "1")),
	)

	report := s.assuming(codex, "0.200.0", path)

	s.Require().Empty(ofKind(report, infer.KindUnresolvedVersion))
	row := s.newKey(report, "zzz")
	s.Require().Equal("0.200.0", row.AppVersion)
	s.Require().Equal(revisionV1, row.Revision)
	s.Require().Equal(3, row.Count)
}

func (s *AssumeVersionTestSuite) TestACodexRolloutWithoutSessionMetaResolvesUnderAnAssumption() {
	path := s.write("rollout-a.jsonl", codexRecord("turn_context", object(member("turn_id", str("t"))), member("zzz", "1")))

	report := s.assuming(codex, codexVersion, path)

	s.Require().Empty(ofKind(report, infer.KindUnresolvedVersion))
	s.Require().Equal(codexVersion, s.newKey(report, "zzz").AppVersion)
}

func (s *AssumeVersionTestSuite) TestACodexAssumptionWithoutACatalogueEntryIsNamedAtTheAssumption() {
	path := s.write("rollout-a.jsonl", codexMeta(codexVersion), codexMeta(codexVersion))

	report := s.assuming(codex, "0.154.0-alpha.6.2", path)

	row := s.one(report, infer.KindUnresolvedVersion)
	s.Require().Equal(assumedKeyPath, row.KeyPath)
	s.Require().Equal(reasonBelowCatalogue, row.Detail)
	s.Require().Equal("0.154.0-alpha.6.2", row.AppVersion)
	s.Require().Equal(2, row.Count)
}

func (s *AssumeVersionTestSuite) TestACodexRecordWithoutAssumptionIsNamedAtItsOwnKey() {
	path := s.write("rollout-a.jsonl", codexRecord("turn_context", object(member("turn_id", str("t")))))

	report := s.run(codex, path)

	s.Require().Equal("payload.cli_version", s.one(report, infer.KindUnresolvedVersion).KeyPath)
}

func (s *AssumeVersionTestSuite) TestEveryAntigravityStepResolvesAsTheAssumedVersionWithoutConsultingTheHarnessVersions() {
	spy := s.spyOnAgy(func(harness.Record) string { return "9.9.9" })
	path := s.write("conversation.db", "not read")

	report := s.runWith(spy, infer.Options{Paths: []string{path}, AssumeHarnessVersion: agyVersion})

	s.Require().Empty(ofKind(report, infer.KindUnresolvedVersion))
	row := s.one(report, infer.KindUnknownField)
	s.Require().Equal(agyVersion, row.AppVersion)
	s.Require().Equal(agyRevision, row.Revision)
	s.Require().Equal(agyStepMessage, row.Message)
	s.Require().Equal("999", row.KeyPath)
	s.Require().Equal([]string{"varint"}, row.Observed)
	s.Require().Equal(3, row.Count)
	s.Require().Equal(&infer.Location{File: path, Line: 1}, row.First)
	s.Require().Empty(spy.versionsPaths)
	s.Require().Empty(spy.versionOfCalls)
	s.Require().Zero(spy.versionKeyCalls)
}

func (s *AssumeVersionTestSuite) TestAnAntigravityAssumptionWithoutACatalogueEntryIsUnresolvedAtTheAssumptionNotTheHarnessKey() {
	cases := []struct {
		name    string
		assumed string
		reason  string
	}{
		{name: "a later version", assumed: "1.6.5", reason: reasonNotInCatalogue},
		{name: "an earlier version", assumed: "1.6.3", reason: reasonBelowCatalogue},
		{name: "not dotted numbers", assumed: "latest", reason: reasonUnparseable},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			spy := s.spyOnAgy(func(harness.Record) string { return agyVersion })
			path := s.write("conversation.db", "not read")

			report := s.runWith(spy, infer.Options{Paths: []string{path}, AssumeHarnessVersion: tc.assumed})

			row := s.one(report, infer.KindUnresolvedVersion)
			s.Require().Equal(assumedKeyPath, row.KeyPath)
			s.Require().Equal(tc.reason, row.Detail)
			s.Require().Equal(tc.assumed, row.AppVersion)
			s.Require().Equal(3, row.Count)
			s.Require().Empty(ofKind(report, infer.KindUnknownField))
			s.Require().Zero(spy.versionKeyCalls)
			s.Require().Empty(spy.versionOfCalls)
		})
	}
}

func (s *AssumeVersionTestSuite) TestWithoutAnAssumptionTheHarnessVersionsAreAskedOncePerRecordInOrder() {
	spy := s.spyOnAgy(func(harness.Record) string { return agyVersion })
	path := s.write("conversation.db", "not read")

	report := s.runWith(spy, infer.Options{Paths: []string{path}})

	s.Require().Equal([]string{path}, spy.versionsPaths)
	s.Require().Equal([]int{1, 2, 3}, spy.versionOfCalls)
	s.Require().Zero(spy.versionKeyCalls)
	s.Require().Equal(3, s.one(report, infer.KindUnknownField).Count)
	s.Require().Equal(agyVersion, s.one(report, infer.KindUnknownField).AppVersion)
}

func (s *AssumeVersionTestSuite) TestWithoutAnAssumptionAnUnresolvedStepIsNamedAtTheHarnessVersionKey() {
	spy := s.spyOnAgy(func(harness.Record) string { return "" })
	path := s.write("conversation.db", "not read")

	report := s.runWith(spy, infer.Options{Paths: []string{path}})

	row := s.one(report, infer.KindUnresolvedVersion)
	s.Require().Equal(spyVersionKey, row.KeyPath)
	s.Require().Equal(reasonNoVersion, row.Detail)
	s.Require().Empty(row.AppVersion)
	s.Require().Equal(3, row.Count)
	s.Require().Positive(spy.versionKeyCalls)
}

func (s *AssumeVersionTestSuite) TestAHarnessReadErrorOnARecordIsUndecodableWhateverIsAssumed() {
	for _, assumed := range []string{"", agyVersion} {
		s.Run("assuming "+assumed, func() {
			spy := &memoryHarness{
				name:    agyVendor,
				records: []harness.Record{{Line: 7, Err: errors.New("step_format 3 is not a step message")}},
			}
			path := s.write("conversation.db", "not read")

			report := s.runWith(spy, infer.Options{Paths: []string{path}, AssumeHarnessVersion: assumed})

			row := s.one(report, infer.KindUndecodable)
			s.Require().Equal("step_format 3 is not a step message", row.Detail)
			s.Require().Equal(&infer.Location{File: path, Line: 7}, row.First)
			s.Require().Empty(row.AppVersion)
			s.Require().Empty(row.Revision)
			s.Require().True(row.Drift)
			s.Require().Empty(ofKind(report, infer.KindUnresolvedVersion))
		})
	}
}

type CallerDefinedHarnessTestSuite struct {
	InferTestSuite
}

func TestCallerDefinedHarnessTestSuite(t *testing.T) {
	suite.Run(t, new(CallerDefinedHarnessTestSuite))
}

func (s *CallerDefinedHarnessTestSuite) mine() *memoryHarness {
	return &memoryHarness{
		name:       claude,
		isLog:      func(fileName string) bool { return strings.HasSuffix(fileName, ".mylog") },
		records:    []harness.Record{{Line: 1, JSON: []byte(claudeRecord("user", "", member("fooBar", "1")))}},
		versionKey: "my.version",
		versionOf:  func(harness.Record) string { return claudeVersion },
	}
}

func (s *CallerDefinedHarnessTestSuite) TestAHarnessThatIsNotRegisteredAnywhereReadsTheLogsItClaims() {
	mine := s.mine()
	s.write("logs/a.mylog", "ignored")
	s.write("logs/sub/c.mylog", "ignored")
	s.write("logs/b.jsonl", "ignored")
	s.write("logs/c.txt", "ignored")
	dir := filepath.Join(s.dir, "logs")
	physical, err := filepath.EvalSymlinks(dir)
	s.Require().NoError(err)

	report := s.runWith(mine, infer.Options{Paths: []string{dir}})

	s.Require().Equal([]string{filepath.Join(physical, "a.mylog"), filepath.Join(physical, "sub", "c.mylog")}, mine.readPaths)
	s.Require().Equal(claude, report.Vendor)
	s.Require().Equal(2, report.Files)
	s.Require().Equal(2, report.Records)
	row := s.newKey(report, "fooBar")
	s.Require().Equal(2, row.Count)
	s.Require().Equal(claudeVersion, row.AppVersion)
	s.Require().Equal(revisionV1, row.Revision)
	s.Require().Equal("UserRecord", row.Message)
}

func (s *CallerDefinedHarnessTestSuite) TestAFileNamedOnTheCommandLineIsReadWhateverTheHarnessThinksOfItsName() {
	mine := s.mine()
	path := s.write("whatever.txt", "ignored")

	report := s.runWith(mine, infer.Options{Paths: []string{path}})

	s.Require().Equal([]string{path}, mine.readPaths)
	s.Require().Equal([]string{path}, mine.versionsPaths)
	s.Require().Equal(1, report.Files)
}

func (s *CallerDefinedHarnessTestSuite) TestTheHarnessVersionKeyNamesWhereAMissingVersionWasLookedFor() {
	mine := s.mine()
	mine.versionOf = func(harness.Record) string { return "" }
	path := s.write("a.mylog", "ignored")

	report := s.runWith(mine, infer.Options{Paths: []string{path}})

	row := s.one(report, infer.KindUnresolvedVersion)
	s.Require().Equal("my.version", row.KeyPath)
	s.Require().Equal(reasonNoVersion, row.Detail)
}

func (s *CallerDefinedHarnessTestSuite) TestAHarnessWhoseVendorIsNotInTheCatalogueFailsBeforeReadingAnything() {
	mine := s.mine()
	mine.name = "nosuchvendor"
	path := s.write("a.mylog", "ignored")

	report, err := infer.Run(s.T().Context(), mine, infer.Options{Paths: []string{path}})

	s.Require().ErrorIs(err, infer.ErrVendorNotInCatalogue)
	s.Require().ErrorContains(err, "nosuchvendor")
	s.Require().Nil(report)
	s.Require().Empty(mine.readPaths)
}

func (s *CallerDefinedHarnessTestSuite) TestAReadErrorOfTheHarnessAbortsTheRunWithoutAReport() {
	mine := s.mine()
	mine.readErr = errReadFailed
	path := s.write("a.mylog", "ignored")

	report, err := infer.Run(s.T().Context(), mine, infer.Options{Paths: []string{path}})

	s.Require().ErrorIs(err, errReadFailed)
	s.Require().Nil(report)
}

func (s *CallerDefinedHarnessTestSuite) TestACancellationDuringOneFileStopsBeforeTheNextWithoutAReport() {
	mine := s.mine()
	ctx, cancel := context.WithCancel(s.T().Context())
	mine.afterRecord = cancel
	first := s.write("a.mylog", "ignored")
	second := s.write("b.mylog", "ignored")

	report, err := infer.Run(ctx, mine, infer.Options{Paths: []string{first, second}})

	s.Require().ErrorIs(err, context.Canceled)
	s.Require().ErrorContains(err, second)
	s.Require().Nil(report)
	s.Require().Equal([]string{first}, mine.readPaths)
}

func (s *CallerDefinedHarnessTestSuite) TestAProtobufRecordOfAVendorWhoseCatalogueEntryNamesNoStepMessageIsUnresolved() {
	mine := s.mine()
	mine.records = []harness.Record{{Line: 1, Proto: []byte{}}}
	path := s.write("a.mylog", "ignored")

	report := s.runWith(mine, infer.Options{Paths: []string{path}})

	row := s.one(report, infer.KindUnresolvedVersion)
	s.Require().Equal(reasonNoStepMessage, row.Detail)
	s.Require().Equal(claudeVersion, row.AppVersion)
	s.Require().Equal("my.version", row.KeyPath)
}

func (s *CallerDefinedHarnessTestSuite) TestAMetadataRecordOfAVendorWhoseCatalogueEntryNamesNoMetadataMessageIsUnresolvedApartFromItsSteps() {
	mine := s.mine()
	mine.records = []harness.Record{
		{Line: 1, Proto: []byte{}},
		{Line: 1, Proto: []byte{}, Message: harness.MetadataMessage},
		{Line: 2, Proto: []byte{}, Message: harness.MetadataMessage},
	}
	path := s.write("a.mylog", "ignored")

	report := s.runWith(mine, infer.Options{Paths: []string{path}})

	rows := ofKind(report, infer.KindUnresolvedVersion)
	s.Require().Len(rows, 2, "findings: %+v", report.Findings)
	byDetail := map[string]infer.Finding{rows[0].Detail: rows[0], rows[1].Detail: rows[1]}
	s.Require().Len(byDetail, 2)
	step, metadata := byDetail[reasonNoStepMessage], byDetail[reasonNoMetadataMsg]
	s.Require().Equal(1, step.Count)
	s.Require().Equal(&infer.Location{File: path, Line: 1}, step.First)
	s.Require().Equal(2, metadata.Count)
	s.Require().Equal(&infer.Location{File: path, Line: 1, Metadata: true}, metadata.First)
	for _, row := range rows {
		s.Require().Equal("my.version", row.KeyPath)
		s.Require().Equal(claudeVersion, row.AppVersion)
		s.Require().True(row.Drift)
	}
	s.Require().Equal(3, report.Records)
}

func (s *CallerDefinedHarnessTestSuite) TestAnEmptyProtobufStepIsAStepWithoutFindings() {
	mine := s.mine()
	mine.name = agyVendor
	mine.versionOf = func(harness.Record) string { return agyVersion }
	mine.records = []harness.Record{{Line: 1, Proto: []byte{}}, {Line: 2, Proto: []byte{}}}
	path := s.write("a.mylog", "ignored")

	report := s.runWith(mine, infer.Options{Paths: []string{path}})

	s.Require().Equal(2, report.Records)
	s.Require().Empty(report.Findings)
	s.Require().False(report.Drift())
}
