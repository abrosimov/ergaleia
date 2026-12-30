package agy_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"

	// Registers the pure-Go SQLite driver as "sqlite".
	_ "modernc.org/sqlite"

	geminicoder "github.com/abrosimov/ergaleia-proto/ergaleia/third_party/antigravity/v1_6_4/third_party/gemini_coder/proto"
	cortexpb "github.com/abrosimov/ergaleia-proto/ergaleia/third_party/antigravity/v1_6_4/third_party/jetski/cortex_pb"

	"github.com/abrosimov/ergaleia/harness"
	"github.com/abrosimov/ergaleia/harness/agy"
	"github.com/abrosimov/ergaleia/schema/infer"
)

const (
	assumedVersion = "1.6.4"
	revision       = "v1_6_4"
	stepMessage    = "antigravity.v1_6_4.gemini_coder.Step"

	conversationID = "0a1b2c3d-4e5f-6789-abcd-ef0123456789"
	unknownNumber  = protowire.Number(999)

	metadataField                 = protowire.Number(5)
	completedInteractionField     = protowire.Number(147)
	stepGenerationVersionField    = protowire.Number(21)
	nonStandardCreditReasonsField = protowire.Number(18)

	createSteps = `CREATE TABLE steps (
		idx INTEGER PRIMARY KEY,
		step_format INTEGER NOT NULL DEFAULT 0,
		step_payload BLOB,
		step_type INTEGER
	)`
	rowsToCancelWithin = 5
)

var errStop = errors.New("stop here")

type step struct {
	idx     int64
	format  int64
	payload []byte
	null    bool
}

type AgyTestSuite struct {
	suite.Suite
	dir string
}

func TestAgyTestSuite(t *testing.T) {
	suite.Run(t, new(AgyTestSuite))
}

func (s *AgyTestSuite) SetupTest() {
	s.dir = s.T().TempDir()
}

func (s *AgyTestSuite) SetupSubTest() {
	s.dir = s.T().TempDir()
}

func inSequence(payloads ...[]byte) []step {
	steps := make([]step, 0, len(payloads))
	for i, payload := range payloads {
		steps = append(steps, step{idx: int64(i), payload: payload})
	}
	return steps
}

func (s *AgyTestSuite) insert(db *sql.DB, st step) {
	var err error
	if st.null {
		_, err = db.Exec("INSERT INTO steps (idx, step_format, step_payload, step_type) VALUES (?, ?, NULL, 5)", st.idx, st.format)
	} else {
		_, err = db.Exec("INSERT INTO steps (idx, step_format, step_payload, step_type) VALUES (?, ?, ?, 5)", st.idx, st.format, st.payload)
	}
	s.Require().NoError(err)
}

func (s *AgyTestSuite) conversationIn(dir, name string, steps ...step) string {
	path := filepath.Join(dir, name)
	db, err := sql.Open("sqlite", path)
	s.Require().NoError(err)
	db.SetMaxOpenConns(1)
	_, err = db.Exec(createSteps)
	s.Require().NoError(err)
	_, err = db.Exec("BEGIN")
	s.Require().NoError(err)
	for _, st := range steps {
		s.insert(db, st)
	}
	_, err = db.Exec("COMMIT")
	s.Require().NoError(err)
	s.Require().NoError(db.Close())
	return path
}

func (s *AgyTestSuite) conversation(name string, steps ...step) string {
	return s.conversationIn(s.dir, name, steps...)
}

func (s *AgyTestSuite) walConversation(dir string, steps ...step) string {
	path := filepath.Join(dir, conversationID+".db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)")
	s.Require().NoError(err)
	db.SetMaxOpenConns(1)
	s.T().Cleanup(func() { s.Require().NoError(db.Close()) })
	_, err = db.Exec(createSteps)
	s.Require().NoError(err)
	for _, st := range steps {
		s.insert(db, st)
	}
	info, err := os.Stat(path + "-wal")
	s.Require().NoError(err)
	s.Require().Positive(info.Size())
	return path
}

func (s *AgyTestSuite) steps(path string) []harness.Record {
	var records []harness.Record
	err := agy.New().ReadLog(s.T().Context(), path, func(r harness.Record) error {
		records = append(records, r)
		return nil
	})
	s.Require().NoError(err)
	return records
}

func (s *AgyTestSuite) inferred(paths ...string) *infer.Report {
	report, err := infer.Run(s.T().Context(), agy.New(), infer.Options{Paths: paths, AssumeHarnessVersion: assumedVersion})
	s.Require().NoError(err)
	return report
}

func (s *AgyTestSuite) snapshot(dir string) map[string]string {
	entries, err := os.ReadDir(dir)
	s.Require().NoError(err)
	state := map[string]string{}
	for _, entry := range entries {
		info, err := entry.Info()
		s.Require().NoError(err)
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		s.Require().NoError(err)
		sum := sha256.Sum256(data)
		state[entry.Name()] = strconv.FormatInt(info.Size(), 10) + " " + info.ModTime().String() + " " + hex.EncodeToString(sum[:])
	}
	return state
}

func ofKind(report *infer.Report, kind infer.Kind) []infer.Finding {
	var found []infer.Finding
	for _, f := range report.Findings {
		if f.Kind == kind {
			found = append(found, f)
		}
	}
	return found
}

func (s *AgyTestSuite) one(report *infer.Report, kind infer.Kind) infer.Finding {
	found := ofKind(report, kind)
	s.Require().Len(found, 1, "findings of kind %s: %v", kind, found)
	return found[0]
}

func cleanStep() []byte {
	payload, err := proto.Marshal(&geminicoder.Step{Metadata: &cortexpb.CortexStepMetadata{StepGenerationVersion: 3}})
	if err != nil {
		panic(err)
	}
	return payload
}

func unknown(number protowire.Number, wireType protowire.Type) []byte {
	b := protowire.AppendTag(nil, number, wireType)
	switch wireType {
	case protowire.VarintType:
		return protowire.AppendVarint(b, 1)
	case protowire.Fixed32Type:
		return protowire.AppendFixed32(b, 1)
	case protowire.Fixed64Type:
		return protowire.AppendFixed64(b, 1)
	case protowire.BytesType:
		return protowire.AppendBytes(b, []byte("x"))
	case protowire.StartGroupType:
		return protowire.AppendGroup(b, number, protowire.AppendVarint(protowire.AppendTag(nil, 1, protowire.VarintType), 1))
	default:
		panic("unsupported wire type")
	}
}

func withUnknown(payload []byte, extra ...[]byte) []byte {
	out := slices.Clone(payload)
	for _, e := range extra {
		out = append(out, e...)
	}
	return out
}

func withNestedUnknown() []byte {
	metadata, err := proto.Marshal(&cortexpb.CortexStepMetadata{StepGenerationVersion: 3})
	if err != nil {
		panic(err)
	}
	metadata = append(metadata, unknown(unknownNumber, protowire.VarintType)...)
	return protowire.AppendBytes(protowire.AppendTag(nil, metadataField, protowire.BytesType), metadata)
}

type anyHolder struct {
	name    string
	prefix  string
	holding func(*anypb.Any) *geminicoder.Step
}

func anyHolders() []anyHolder {
	return []anyHolder{
		{
			name:   "user_input.side_channels",
			prefix: "user_input.side_channels[]",
			holding: func(a *anypb.Any) *geminicoder.Step {
				return &geminicoder.Step{Step: &geminicoder.Step_UserInput{UserInput: &cortexpb.CortexStepUserInput{SideChannels: []*anypb.Any{a}}}}
			},
		},
		{
			name:   "planner_response.passback_context",
			prefix: "planner_response.passback_context[]",
			holding: func(a *anypb.Any) *geminicoder.Step {
				return &geminicoder.Step{Step: &geminicoder.Step_PlannerResponse{PlannerResponse: &cortexpb.CortexStepPlannerResponse{PassbackContext: []*anypb.Any{a}}}}
			},
		},
		{
			name:   "generic.result.payload",
			prefix: "generic.result.payload",
			holding: func(a *anypb.Any) *geminicoder.Step {
				return &geminicoder.Step{Step: &geminicoder.Step_Generic{Generic: &cortexpb.CortexStepGeneric{Result: &cortexpb.GenericStepResult{Payload: a}}}}
			},
		},
		{
			name:   "attachments",
			prefix: "attachments[]",
			holding: func(a *anypb.Any) *geminicoder.Step {
				return &geminicoder.Step{Attachments: []*anypb.Any{a}}
			},
		},
	}
}

func metadataAny(extra ...[]byte) *anypb.Any {
	value, err := proto.Marshal(&cortexpb.CortexStepMetadata{StepGenerationVersion: 3})
	if err != nil {
		panic(err)
	}
	for _, e := range extra {
		value = append(value, e...)
	}
	return &anypb.Any{
		TypeUrl: "type.googleapis.com/" + string((&cortexpb.CortexStepMetadata{}).ProtoReflect().Descriptor().FullName()),
		Value:   value,
	}
}

func marshalStep(st *geminicoder.Step) []byte {
	payload, err := proto.Marshal(st)
	if err != nil {
		panic(err)
	}
	return payload
}

func withUnknownInEachInteraction(count int) []byte {
	var payload []byte
	for range count {
		payload = protowire.AppendBytes(protowire.AppendTag(payload, completedInteractionField, protowire.BytesType),
			unknown(unknownNumber, protowire.VarintType))
	}
	return payload
}

func (s *AgyTestSuite) TestTheHarnessIsAntigravity() {
	h := agy.New()

	s.Require().Equal("antigravity", h.Name())
	s.Require().Equal("<cascade_id>.db conversations of Antigravity (agy); version from agy --version", h.Describe())
}

func (s *AgyTestSuite) TestIsLogAcceptsConversationDatabasesOnly() {
	cases := map[string]bool{
		conversationID + ".db":                                        true,
		"00000000-0000-0000-0000-000000000000.db":                     true,
		"conversation_summaries.db":                                   false,
		"notes.db":                                                    false,
		conversationID + ".db-wal":                                    false,
		conversationID + ".db-shm":                                    false,
		conversationID + ".db.bak":                                    false,
		conversationID + ".sqlite":                                    false,
		conversationID + ".jsonl":                                     false,
		strings.ToUpper(conversationID) + ".db":                       false,
		strings.ReplaceAll(conversationID, "-", "") + ".db":           false,
		"x" + conversationID + ".db":                                  false,
		"0a1b2c3d-4e5f-6789-abcd-ef0123456789":                        false,
		"0a1b2c3d-4e5f-6789-abcd-ef012345678g.db":                     false,
		"0a1b2c3d-4e5f-6789-abcd-ef01234567890.db":                    false,
		"11111111-2222-3333-4444-555555555555.jsonl":                  false,
		"rollout-2026-12-29T10-00-00-abc.jsonl":                       false,
		"":                                                            false,
		"sub/" + conversationID + ".db":                               false,
		conversationID + ".db\n":                                      false,
		strings.Replace(conversationID, "-", "_", 1) + ".db":          false,
		"0a1b2c3d-4e5f-6789-abcd-ef0123456789-extra.db":               false,
		"agent-0a1b2c3d-4e5f-6789-abcd-ef0123456789.db":               false,
		"0A1B2C3D-4E5F-6789-ABCD-EF0123456789.db":                     false,
		strings.Repeat("0", 8) + "-" + strings.Repeat("0", 4) + ".db": false,
	}
	h := agy.New()
	for name, want := range cases {
		s.Run(name, func() {
			s.Require().Equal(want, h.IsLog(name))
		})
	}
}

func (s *AgyTestSuite) TestReadLogVisitsTheStepsInIdxOrderWithLineIdxPlusOne() {
	first, second, third := cleanStep(), withNestedUnknown(), unknown(unknownNumber, protowire.VarintType)
	path := s.conversation(conversationID+".db",
		step{idx: 5, payload: third},
		step{idx: 0, payload: first},
		step{idx: 2, payload: second},
	)

	records := s.steps(path)

	s.Require().Len(records, 3)
	s.Require().Equal([]int{1, 3, 6}, []int{records[0].Line, records[1].Line, records[2].Line})
	s.Require().Equal(first, records[0].Proto)
	s.Require().Equal(second, records[1].Proto)
	s.Require().Equal(third, records[2].Proto)
	for _, r := range records {
		s.Require().Nil(r.JSON)
		s.Require().NoError(r.Err)
	}
}

func (s *AgyTestSuite) TestANullOrZeroLengthPayloadIsAnEmptyNonNilStep() {
	path := s.conversation(conversationID+".db",
		step{idx: 0, null: true},
		step{idx: 1, payload: []byte{}},
	)

	records := s.steps(path)

	s.Require().Len(records, 2)
	for _, r := range records {
		s.Require().NotNil(r.Proto)
		s.Require().Empty(r.Proto)
		s.Require().NoError(r.Err)
	}
}

func (s *AgyTestSuite) TestAStepFormatThatIsNotAStepMessageIsAnErrorRecordWithoutTheBytes() {
	path := s.conversation(conversationID+".db",
		step{idx: 0, format: 1, payload: cleanStep()},
		step{idx: 1, format: -1, null: true},
		step{idx: 2, format: 7, payload: []byte{0xff}},
		step{idx: 3, format: 0, payload: cleanStep()},
	)

	records := s.steps(path)

	s.Require().Len(records, 4)
	s.Require().EqualError(records[0].Err, "step_format 1 is not a step message")
	s.Require().EqualError(records[1].Err, "step_format -1 is not a step message")
	s.Require().EqualError(records[2].Err, "step_format 7 is not a step message")
	for _, r := range records[:3] {
		s.Require().Nil(r.Proto)
		s.Require().Nil(r.JSON)
	}
	s.Require().NoError(records[3].Err)
	s.Require().NotNil(records[3].Proto)
}

func (s *AgyTestSuite) TestAConversationWithoutStepsVisitsNothing() {
	path := s.conversation(conversationID + ".db")

	s.Require().Empty(s.steps(path))
}

func (s *AgyTestSuite) TestReadLogStopsAtTheFirstErrorTheVisitReturns() {
	path := s.conversation(conversationID+".db", inSequence(cleanStep(), cleanStep(), cleanStep(), cleanStep())...)
	visited := 0

	err := agy.New().ReadLog(s.T().Context(), path, func(harness.Record) error {
		visited++
		if visited == 2 {
			return errStop
		}
		return nil
	})

	s.Require().ErrorIs(err, errStop)
	s.Require().Equal(2, visited)
}

func (s *AgyTestSuite) TestReadLogStopsWithAWrappedCancellationWhenTheContextIsCancelledMidFile() {
	payloads := make([][]byte, rowsToCancelWithin)
	for i := range payloads {
		payloads[i] = cleanStep()
	}
	path := s.conversation(conversationID+".db", inSequence(payloads...)...)
	ctx, cancel := context.WithCancel(s.T().Context())
	visited := 0

	err := agy.New().ReadLog(ctx, path, func(harness.Record) error {
		visited++
		if visited == 2 {
			cancel()
		}
		return nil
	})

	s.Require().ErrorIs(err, context.Canceled, "visited %d of %d steps after cancelling at the second", visited, rowsToCancelWithin)
	s.Require().ErrorContains(err, path)
	s.Require().Less(visited, rowsToCancelWithin)
}

func (s *AgyTestSuite) TestReadLogWithAContextCancelledBeforeVisitsNothing() {
	path := s.conversation(conversationID+".db", inSequence(cleanStep())...)
	ctx, cancel := context.WithCancel(s.T().Context())
	cancel()
	visited := 0

	err := agy.New().ReadLog(ctx, path, func(harness.Record) error {
		visited++
		return nil
	})

	s.Require().ErrorIs(err, context.Canceled)
	s.Require().Zero(visited)
}

func (s *AgyTestSuite) TestReadLogFailsForAConversationItCannotRead() {
	notDatabase := filepath.Join(s.dir, "garbage.db")
	s.Require().NoError(os.WriteFile(notDatabase, []byte(strings.Repeat("this is not a database ", 100)), 0o644))
	noSteps := filepath.Join(s.dir, "other.db")
	db, err := sql.Open("sqlite", noSteps)
	s.Require().NoError(err)
	_, err = db.Exec("CREATE TABLE other (x INTEGER)")
	s.Require().NoError(err)
	s.Require().NoError(db.Close())
	missing := filepath.Join(s.dir, "missing.db")

	for name, path := range map[string]string{"not a database": notDatabase, "no steps table": noSteps} {
		s.Run(name, func() {
			err := agy.New().ReadLog(s.T().Context(), path, func(harness.Record) error {
				s.Require().Fail("nothing to visit")
				return nil
			})

			s.Require().Error(err)
			s.Require().ErrorContains(err, path)
		})
	}
	err = agy.New().ReadLog(s.T().Context(), missing, func(harness.Record) error { return nil })
	s.Require().ErrorIs(err, fs.ErrNotExist)
}

func (s *AgyTestSuite) TestReadingAConversationLeavesItsDirectoryUntouched() {
	path := s.conversation(conversationID+".db", inSequence(cleanStep(), withNestedUnknown())...)
	before := s.snapshot(s.dir)

	s.Require().Len(s.steps(path), 2)
	s.Require().Len(s.steps(path), 2)

	s.Require().Equal(before, s.snapshot(s.dir))
}

func (s *AgyTestSuite) TestAConversationWithAWriteAheadLogIsReadFromACopyAndLeftUntouched() {
	path := s.walConversation(s.dir, inSequence(cleanStep(), withNestedUnknown())...)
	onlyTheDatabase := filepath.Join(s.T().TempDir(), conversationID+".db")
	data, err := os.ReadFile(path)
	s.Require().NoError(err)
	s.Require().NoError(os.WriteFile(onlyTheDatabase, data, 0o644))
	s.Require().Error(agy.New().ReadLog(s.T().Context(), onlyTheDatabase, func(harness.Record) error { return nil }),
		"the rows must live in the write-ahead log alone for this test to tell the copy from the original")
	before := s.snapshot(s.dir)
	tmp := s.T().TempDir()
	s.T().Setenv("TMPDIR", tmp)
	var copies []string

	var lines []int
	err = agy.New().ReadLog(s.T().Context(), path, func(r harness.Record) error {
		lines = append(lines, r.Line)
		found, globErr := filepath.Glob(filepath.Join(tmp, "ergaleia-agy-*"))
		s.Require().NoError(globErr)
		copies = found
		return nil
	})

	s.Require().NoError(err)
	s.Require().Equal([]int{1, 2}, lines)
	s.Require().Len(copies, 1)
	s.Require().Equal(before, s.snapshot(s.dir))
	left, err := os.ReadDir(tmp)
	s.Require().NoError(err)
	s.Require().Empty(left)
}

func (s *AgyTestSuite) TestAWriteAheadLogBesideTheTargetOfALinkIsFound() {
	target := s.walConversation(s.T().TempDir(), inSequence(cleanStep(), cleanStep(), cleanStep())...)
	link := filepath.Join(s.dir, conversationID+".db")
	s.Require().NoError(os.Symlink(target, link))

	s.Require().Len(s.steps(link), 3)
}

func (s *AgyTestSuite) TestTheCopyOfAConversationWithAWriteAheadLogIsRemovedWhenReadingFails() {
	path := s.walConversation(s.dir, inSequence(cleanStep(), cleanStep())...)
	tmp := s.T().TempDir()
	s.T().Setenv("TMPDIR", tmp)

	err := agy.New().ReadLog(s.T().Context(), path, func(harness.Record) error { return errStop })

	s.Require().ErrorIs(err, errStop)
	left, readErr := os.ReadDir(tmp)
	s.Require().NoError(readErr)
	s.Require().Empty(left)
}

func (s *AgyTestSuite) TestCleanStepsOfTheAssumedVersionReportNoDrift() {
	path := s.conversation(conversationID+".db",
		step{idx: 0, payload: cleanStep()},
		step{idx: 1, null: true},
		step{idx: 4, payload: cleanStep()},
	)

	report := s.inferred(path)

	s.Require().Equal("antigravity", report.Vendor)
	s.Require().Equal(1, report.Files)
	s.Require().Equal(3, report.Records)
	s.Require().Empty(report.Findings)
	s.Require().False(report.Drift())
}

func (s *AgyTestSuite) TestAnUnknownFieldAtTheTopLevelIsCountedOncePerStepWithEveryWireTypeSeen() {
	path := s.conversation(conversationID+".db",
		step{idx: 0, payload: cleanStep()},
		step{idx: 1, payload: withUnknown(cleanStep(), unknown(unknownNumber, protowire.VarintType))},
		step{idx: 2, payload: withUnknown(cleanStep(),
			unknown(unknownNumber, protowire.VarintType),
			unknown(unknownNumber, protowire.VarintType),
			unknown(unknownNumber, protowire.Fixed32Type))},
	)

	report := s.inferred(path)

	row := s.one(report, infer.KindUnknownField)
	s.Require().Equal(stepMessage, row.Message)
	s.Require().Equal("999", row.KeyPath)
	s.Require().Equal([]string{"fixed32", "varint"}, row.Observed)
	s.Require().Equal(2, row.Count)
	s.Require().Equal(assumedVersion, row.AppVersion)
	s.Require().Equal(revision, row.Revision)
	s.Require().True(row.Drift)
	s.Require().Equal(&infer.Location{File: path, Line: 2}, row.First)
	s.Require().Equal(3, report.Records)
	s.Require().True(report.Drift())
}

func (s *AgyTestSuite) TestAnUnknownFieldInANestedMessageIsNamedByItsPathAndMessage() {
	path := s.conversation(conversationID+".db",
		step{idx: 0, payload: withNestedUnknown()},
		step{idx: 1, payload: withNestedUnknown()},
	)
	metadata := (&cortexpb.CortexStepMetadata{}).ProtoReflect().Descriptor().FullName()

	report := s.inferred(path)

	row := s.one(report, infer.KindUnknownField)
	s.Require().Equal(string(metadata), row.Message)
	s.Require().Equal("metadata.999", row.KeyPath)
	s.Require().Equal([]string{"varint"}, row.Observed)
	s.Require().Equal(2, row.Count)
	s.Require().Equal(&infer.Location{File: path, Line: 1}, row.First)
}

func (s *AgyTestSuite) TestTheSameUnknownNumberAtTwoLevelsGivesTwoRows() {
	payload := withUnknown(withNestedUnknown(), unknown(unknownNumber, protowire.VarintType))
	path := s.conversation(conversationID+".db", inSequence(payload)...)

	report := s.inferred(path)

	metadata := (&cortexpb.CortexStepMetadata{}).ProtoReflect().Descriptor().FullName()

	rows := ofKind(report, infer.KindUnknownField)
	s.Require().Len(rows, 2)
	byPath := map[string]infer.Finding{rows[0].KeyPath: rows[0], rows[1].KeyPath: rows[1]}
	s.Require().Equal(stepMessage, byPath["999"].Message)
	s.Require().Equal(string(metadata), byPath["metadata.999"].Message)
	s.Require().Equal(1, byPath["999"].Count)
	s.Require().Equal(1, byPath["metadata.999"].Count)
}

func (s *AgyTestSuite) TestAnUnknownFieldInEachElementOfARepeatedMessageIsCountedOncePerStep() {
	path := s.conversation(conversationID+".db",
		step{idx: 0, payload: withUnknownInEachInteraction(3)},
		step{idx: 1, payload: withUnknownInEachInteraction(1)},
	)
	interaction := (&cortexpb.CompletedInteraction{}).ProtoReflect().Descriptor().FullName()

	report := s.inferred(path)

	row := s.one(report, infer.KindUnknownField)
	s.Require().Equal("completed_interactions[].999", row.KeyPath)
	s.Require().Equal(string(interaction), row.Message)
	s.Require().Equal(2, row.Count)
}

func (s *AgyTestSuite) TestAnUnknownFieldInsideAnAnyIsFoundThroughItsRegisteredType() {
	metadata := (&cortexpb.CortexStepMetadata{}).ProtoReflect().Descriptor().FullName()
	for _, holder := range anyHolders() {
		s.Run(holder.name, func() {
			path := s.conversation(conversationID+".db", inSequence(marshalStep(holder.holding(metadataAny(unknown(unknownNumber, protowire.VarintType)))))...)

			report := s.inferred(path)

			row := s.one(report, infer.KindUnknownField)
			s.Require().Equal(string(metadata), row.Message)
			s.Require().True(strings.HasPrefix(row.KeyPath, holder.prefix), "key path %q does not name the way through %q", row.KeyPath, holder.prefix)
			s.Require().True(strings.HasSuffix(row.KeyPath, ".999"), "key path %q does not end at the unknown field", row.KeyPath)
			s.Require().Equal([]string{"varint"}, row.Observed)
			s.Require().Equal(1, row.Count)
			s.Require().Equal(&infer.Location{File: path, Line: 1}, row.First)
			s.Require().True(report.Drift())
		})
	}
}

func (s *AgyTestSuite) TestAnAnyWhoseRegisteredPayloadIsCleanReportsNoDrift() {
	for _, holder := range anyHolders() {
		s.Run(holder.name, func() {
			path := s.conversation(conversationID+".db", inSequence(marshalStep(holder.holding(metadataAny())))...)

			report := s.inferred(path)

			s.Require().Equal(1, report.Records)
			s.Require().Empty(report.Findings)
		})
	}
}

func (s *AgyTestSuite) TestADeclaredMessageFieldArrivingAsAVarintIsNamedByItsDeclaredFieldNotItsNumber() {
	payload := protowire.AppendVarint(protowire.AppendTag(nil, metadataField, protowire.VarintType), 1)
	path := s.conversation(conversationID+".db", inSequence(payload)...)
	declared := (&cortexpb.CortexStepMetadata{}).ProtoReflect().Descriptor().Name()

	report := s.inferred(path)

	drift := 0
	for _, f := range report.Findings {
		if f.Drift {
			drift++
		}
	}
	s.Require().Equal(1, drift, "findings: %v", report.Findings)
	row := report.Findings[0]
	s.Require().Equal("metadata", row.KeyPath, "finding: %+v", row)
	s.Require().Equal(stepMessage, row.Message)
	s.Require().Equal(&infer.Location{File: path, Line: 1}, row.First)
	described := strings.Join(append([]string{row.Detail}, row.Observed...), " ")
	s.Require().Contains(described, string(declared), "the declared type is not named: %+v", row)
	s.Require().Contains(described, "varint", "the observed wire type is not named: %+v", row)
}

func (s *AgyTestSuite) TestEachWireTypeOfAnUnknownFieldIsNamed() {
	cases := map[string]protowire.Type{
		"varint":  protowire.VarintType,
		"fixed32": protowire.Fixed32Type,
		"fixed64": protowire.Fixed64Type,
		"bytes":   protowire.BytesType,
		"group":   protowire.StartGroupType,
	}
	for name, wireType := range cases {
		s.Run(name, func() {
			path := s.conversation(conversationID+".db", inSequence(withUnknown(cleanStep(), unknown(unknownNumber, wireType)))...)

			report := s.inferred(path)

			row := s.one(report, infer.KindUnknownField)
			s.Require().Equal([]string{name}, row.Observed)
			s.Require().Equal("999", row.KeyPath)
		})
	}
}

func (s *AgyTestSuite) TestAGarbagePayloadIsUndecodableAtItsLine() {
	path := s.conversation(conversationID+".db",
		step{idx: 0, payload: cleanStep()},
		step{idx: 1, payload: []byte{0xff, 0xff, 0xff}},
		step{idx: 2, payload: []byte{0xff, 0xff, 0xff}},
	)

	report := s.inferred(path)

	row := s.one(report, infer.KindUndecodable)
	s.Require().NotEmpty(row.Detail)
	s.Require().Equal(stepMessage, row.Message)
	s.Require().Equal(assumedVersion, row.AppVersion)
	s.Require().Equal(revision, row.Revision)
	s.Require().Equal(2, row.Count)
	s.Require().Equal(&infer.Location{File: path, Line: 2}, row.First)
	s.Require().True(row.Drift)
	s.Require().Empty(ofKind(report, infer.KindUnknownField))
}

func (s *AgyTestSuite) TestAStepFormatThatIsNotAStepMessageIsUndecodableWithoutAMessage() {
	path := s.conversation(conversationID+".db",
		step{idx: 0, payload: cleanStep()},
		step{idx: 3, format: 7, payload: cleanStep()},
	)

	report := s.inferred(path)

	row := s.one(report, infer.KindUndecodable)
	s.Require().Equal("step_format 7 is not a step message", row.Detail)
	s.Require().Equal(&infer.Location{File: path, Line: 4}, row.First)
	s.Require().Empty(row.Message)
	s.Require().Equal(1, row.Count)
	s.Require().Equal(2, report.Records)
}

func (s *AgyTestSuite) TestADirectoryWalkReadsTheConversationDatabasesOnly() {
	garbage := []byte(strings.Repeat("this is not a database ", 100))
	s.conversation(conversationID+".db", inSequence(cleanStep())...)
	nested := s.conversationIn(s.T().TempDir(), "11111111-2222-3333-4444-555555555555.db", inSequence(cleanStep(), cleanStep())...)
	s.Require().NoError(os.MkdirAll(filepath.Join(s.dir, "sub"), 0o755))
	s.Require().NoError(os.Rename(nested, filepath.Join(s.dir, "sub", filepath.Base(nested))))
	linked := s.conversationIn(s.T().TempDir(), "elsewhere.db", inSequence(cleanStep(), cleanStep(), cleanStep())...)
	s.Require().NoError(os.Symlink(linked, filepath.Join(s.dir, "22222222-3333-4444-5555-666666666666.db")))
	s.Require().NoError(os.Symlink(filepath.Join(s.dir, "nowhere.db"), filepath.Join(s.dir, "33333333-4444-5555-6666-777777777777.db")))
	for _, name := range []string{
		"conversation_summaries.db",
		"notes.db",
		"ABCDEF01-2345-6789-ABCD-EF0123456789.db",
		conversationID + ".db.bak",
		conversationID + ".db-shm",
	} {
		s.Require().NoError(os.WriteFile(filepath.Join(s.dir, name), garbage, 0o644))
	}

	report := s.inferred(s.dir)

	s.Require().Equal(3, report.Files)
	s.Require().Equal(6, report.Records)
	s.Require().Empty(report.Findings)
}

func (s *AgyTestSuite) TestAnExplicitFileIsReadWhateverItIsNamed() {
	path := s.conversation("conversation_summaries.db", inSequence(cleanStep())...)

	report := s.inferred(path)

	s.Require().Equal(1, report.Files)
	s.Require().Equal(1, report.Records)
}

func (s *AgyTestSuite) TestAConversationTwiceNamedIsReadOnce() {
	path := s.conversation(conversationID+".db", inSequence(cleanStep(), cleanStep())...)

	report := s.inferred(path, s.dir, path)

	s.Require().Equal(1, report.Files)
	s.Require().Equal(2, report.Records)
}

func (s *AgyTestSuite) TestWithoutAgyOnThePathEveryStepIsUnresolvedAtTheNotFoundKey() {
	empty := s.T().TempDir()
	notExecutable := s.T().TempDir()
	s.Require().NoError(os.WriteFile(filepath.Join(notExecutable, "agy"), []byte("x"), 0o644))
	asDirectory := s.T().TempDir()
	s.Require().NoError(os.Mkdir(filepath.Join(asDirectory, "agy"), 0o755))
	path := s.conversation(conversationID+".db", inSequence(cleanStep(), cleanStep(), withNestedUnknown())...)

	for name, pathDir := range map[string]string{"an empty PATH directory": empty, "a file that is not executable": notExecutable, "a directory named agy": asDirectory} {
		s.Run(name, func() {
			s.T().Setenv("PATH", pathDir)
			h := agy.New()

			report, err := infer.Run(s.T().Context(), h, infer.Options{Paths: []string{path}})

			s.Require().NoError(err)
			s.Require().Equal("agy executable (not found on PATH)", h.VersionKey())
			s.Require().Empty(h.Versions(path)(harness.Record{Line: 1, Proto: cleanStep()}))
			row := s.one(report, infer.KindUnresolvedVersion)
			s.Require().Equal("agy executable (not found on PATH)", row.KeyPath)
			s.Require().Equal("no version in the record or its file", row.Detail)
			s.Require().Empty(row.AppVersion)
			s.Require().Equal(3, row.Count)
			s.Require().True(row.Drift)
			s.Require().Empty(ofKind(report, infer.KindUnknownField))
		})
	}
}

func (s *AgyTestSuite) TestAnAgyFoundOnlyRelativeToTheWorkingDirectoryIsNeverRun() {
	marker := filepath.Join(s.T().TempDir(), "agy-ran")
	workDir := s.T().TempDir()
	script := "#!/bin/sh\necho ran > " + shellQuote(marker) + "\necho " + assumedVersion + "\n"
	s.Require().NoError(os.WriteFile(filepath.Join(workDir, "agy"), []byte(script), 0o755))
	s.T().Chdir(workDir)
	s.T().Setenv("PATH", ".")
	path := s.conversation(conversationID+".db", inSequence(cleanStep(), cleanStep())...)
	h := agy.New()
	want := `agy executable (exec: "agy": cannot run executable found relative to current directory)`

	report, err := infer.Run(s.T().Context(), h, infer.Options{Paths: []string{path}})

	s.Require().NoError(err)
	s.Require().Equal(want, h.VersionKey())
	s.Require().Empty(h.Versions(path)(harness.Record{Line: 1, Proto: cleanStep()}))
	row := s.one(report, infer.KindUnresolvedVersion)
	s.Require().Equal(want, row.KeyPath)
	s.Require().Equal(2, row.Count)
	s.Require().NoFileExists(marker)
}

func (s *AgyTestSuite) TestAnAssumedVersionRunsNoAgy() {
	marker := filepath.Join(s.T().TempDir(), "agy-ran")
	s.fakeAgy("echo ran > " + shellQuote(marker) + "\necho " + assumedVersion)
	path := s.conversation(conversationID+".db", inSequence(cleanStep(), withNestedUnknown())...)

	s.Run("a version in the catalogue", func() {
		report := s.inferred(path)

		s.Require().Equal(2, report.Records)
		s.Require().Equal("metadata.999", s.one(report, infer.KindUnknownField).KeyPath)
		s.Require().NoFileExists(marker)
	})
	s.Run("a version the catalogue lacks, reported at the assumption", func() {
		report, err := infer.Run(s.T().Context(), agy.New(), infer.Options{Paths: []string{path}, AssumeHarnessVersion: "0.0.1"})

		s.Require().NoError(err)
		row := s.one(report, infer.KindUnresolvedVersion)
		s.Require().Equal("the assumed harness version", row.KeyPath)
		s.Require().Equal(2, row.Count)
		s.Require().NoFileExists(marker)
	})
	s.Run("no agy on the path", func() {
		s.T().Setenv("PATH", s.T().TempDir())

		report := s.inferred(path)

		s.Require().Equal("metadata.999", s.one(report, infer.KindUnknownField).KeyPath)
		s.Require().Empty(ofKind(report, infer.KindUnresolvedVersion))
	})
}

func (s *AgyTestSuite) TestTheVersionAgyPrintsIsTheVersionOfEveryRecordAndNamesItsPath() {
	cases := map[string]string{
		"a bare version":                 "echo 1.6.4",
		"a version with spaces and tabs": `printf '  \t1.6.4 \t\n'`,
		"a version among blank lines":    `printf '\n\n1.6.4\n\n'`,
	}
	for name, body := range cases {
		s.Run(name, func() {
			executable := s.fakeAgy(body)
			path := s.conversation(conversationID+".db", inSequence(cleanStep(), cleanStep(), withNestedUnknown())...)
			h := agy.New()

			report, err := infer.Run(s.T().Context(), h, infer.Options{Paths: []string{path}})

			s.Require().NoError(err)
			s.Require().Equal("agy --version ("+executable+")", h.VersionKey())
			s.Require().Equal(assumedVersion, h.Versions(path)(harness.Record{Line: 1, Proto: cleanStep()}))
			s.Require().Empty(ofKind(report, infer.KindUnresolvedVersion))
			row := s.one(report, infer.KindUnknownField)
			s.Require().Equal(assumedVersion, row.AppVersion)
			s.Require().Equal(revision, row.Revision)
			s.Require().Equal("metadata.999", row.KeyPath)
		})
	}
}

func (s *AgyTestSuite) TestAVersionAgyDoesNotPrintAsADottedTripleLeavesEveryRecordUnresolved() {
	cases := map[string]string{
		"a name before the version":    "echo agy 1.6.4",
		"two numbers":                  "echo 1.6",
		"a v prefix":                   "echo v1.6.4",
		"four numbers":                 "echo 1.6.4.1",
		"nothing":                      "exit 0",
		"blank lines":                  `printf '\n \n'`,
		"two versions":                 "echo 1.6.4\necho 1.6.5",
		"the version on stderr only":   "echo 1.6.4 >&2",
		"text after the version":       "echo 1.6.4 extra",
		"a version in the second line": "echo banner\necho 1.6.4",
	}
	for name, body := range cases {
		s.Run(name, func() {
			executable := s.fakeAgy(body)
			path := s.conversation(conversationID+".db", inSequence(cleanStep(), cleanStep(), withNestedUnknown())...)
			h := agy.New()
			want := "agy --version (" + executable + ") printed no version"

			report, err := infer.Run(s.T().Context(), h, infer.Options{Paths: []string{path}})

			s.Require().NoError(err)
			s.Require().Equal(want, h.VersionKey())
			s.Require().Empty(h.Versions(path)(harness.Record{Line: 1, Proto: cleanStep()}))
			row := s.one(report, infer.KindUnresolvedVersion)
			s.Require().Equal(want, row.KeyPath)
			s.Require().Equal("no version in the record or its file", row.Detail)
			s.Require().Equal(3, row.Count)
			s.Require().True(row.Drift)
			s.Require().Empty(ofKind(report, infer.KindUnknownField))
		})
	}
}

func (s *AgyTestSuite) TestAnAgyThatExitsNonZeroLeavesEveryRecordUnresolvedAtTheExitStatus() {
	cases := map[string]string{
		"without output":                   "exit 3",
		"with a version printed before it": "echo 1.6.4\nexit 3",
	}
	for name, body := range cases {
		s.Run(name, func() {
			executable := s.fakeAgy(body)
			path := s.conversation(conversationID+".db", inSequence(cleanStep(), cleanStep())...)
			h := agy.New()
			want := "agy --version (" + executable + ") failed: exit status 3"

			report, err := infer.Run(s.T().Context(), h, infer.Options{Paths: []string{path}})

			s.Require().NoError(err)
			s.Require().Equal(want, h.VersionKey())
			s.Require().Empty(h.Versions(path)(harness.Record{Line: 1, Proto: cleanStep()}))
			row := s.one(report, infer.KindUnresolvedVersion)
			s.Require().Equal(want, row.KeyPath)
			s.Require().Equal(2, row.Count)
		})
	}
}

func (s *AgyTestSuite) TestAnAgyThatIsNotRunnableLeavesEveryRecordUnresolvedAtTheStartFailure() {
	dir := s.T().TempDir()
	executable := filepath.Join(dir, "agy")
	s.Require().NoError(os.WriteFile(executable, []byte("#!/no/such/interpreter\n"), 0o755))
	s.T().Setenv("PATH", dir)
	h := agy.New()

	key := h.VersionKey()

	s.Require().True(strings.HasPrefix(key, "agy --version ("+executable+") failed: "), "key %q", key)
	s.Require().Empty(h.Versions("x")(harness.Record{Line: 1, Proto: cleanStep()}))
}

func (s *AgyTestSuite) TestAnAgyThatDoesNotAnswerIsGivenUpOnWithinTheTimeout() {
	pidFile := filepath.Join(s.T().TempDir(), "sleeper.pid")
	executable := s.fakeAgy("/bin/sleep 30 &\necho $! > " + shellQuote(pidFile) + "\nwait")
	path := s.conversation(conversationID+".db", inSequence(cleanStep(), cleanStep())...)
	h := agy.New()
	started := time.Now()

	report, err := infer.Run(s.T().Context(), h, infer.Options{Paths: []string{path}})

	elapsed := time.Since(started)
	s.Require().NoError(err)
	want := "agy --version (" + executable + ") failed: no answer within 5s"
	s.Require().Equal(want, h.VersionKey())
	s.Require().GreaterOrEqual(elapsed, 5*time.Second)
	s.Require().Less(elapsed, 10*time.Second)
	row := s.one(report, infer.KindUnresolvedVersion)
	s.Require().Equal(want, row.KeyPath)
	s.Require().Equal(2, row.Count)
}

func (s *AgyTestSuite) TestAnAgyThatDoesNotAnswerLeavesNoProcessOfItsGroupBehind() {
	pidFile := filepath.Join(s.T().TempDir(), "child.pid")
	executable := s.fakeAgy("/bin/sleep 30 &\necho $! > " + shellQuote(pidFile) + "\nwait")
	h := agy.New()

	key := h.VersionKey()

	s.Require().Equal("agy --version ("+executable+") failed: no answer within 5s", key)
	data, err := os.ReadFile(pidFile)
	s.Require().NoError(err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	s.Require().NoError(err)
	s.Require().Positive(pid)
	s.Require().Eventually(func() bool {
		return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
	}, 3*time.Second, 50*time.Millisecond, "the background child %d of the timed-out agy is still alive", pid)
}

func (s *AgyTestSuite) TestAgyIsRunOnceForEveryRecordFileAndVersionKeyOfAHarness() {
	cases := map[string]string{
		"an agy that prints its version": "echo 1.6.4",
		"an agy that fails":              "exit 3",
		"an agy that prints no version":  "echo none",
	}
	for name, body := range cases {
		s.Run(name, func() {
			counter := filepath.Join(s.T().TempDir(), "runs")
			s.fakeAgy("echo run >> " + shellQuote(counter) + "\n" + body)
			s.conversation("0a1b2c3d-4e5f-6789-abcd-ef0123456781.db", inSequence(cleanStep(), cleanStep(), cleanStep())...)
			s.conversation("0a1b2c3d-4e5f-6789-abcd-ef0123456782.db", inSequence(cleanStep(), withNestedUnknown())...)
			s.conversation("0a1b2c3d-4e5f-6789-abcd-ef0123456783.db", inSequence(cleanStep())...)
			h := agy.New()

			_, err := infer.Run(s.T().Context(), h, infer.Options{Paths: []string{s.dir}})
			first := h.VersionKey()
			versions := h.Versions(s.dir)
			for range 3 {
				versions(harness.Record{Line: 1, Proto: cleanStep()})
			}
			var wg sync.WaitGroup
			for range 8 {
				wg.Go(func() {
					h.VersionKey()
					h.Versions(s.dir)(harness.Record{Line: 1, Proto: cleanStep()})
				})
			}
			wg.Wait()

			s.Require().NoError(err)
			s.Require().Equal(first, h.VersionKey())
			s.Require().Equal(1, s.linesIn(counter), "runs of agy by one harness")
			agy.New().VersionKey()
			s.Require().Equal(2, s.linesIn(counter), "a new harness runs agy again")
		})
	}
}

func (s *AgyTestSuite) TestAgyIsNotRunBeforeAVersionIsAskedFor() {
	marker := filepath.Join(s.T().TempDir(), "agy-ran")
	s.fakeAgy("echo ran > " + shellQuote(marker) + "\necho " + assumedVersion)

	h := agy.New()
	_ = h.Name()
	_ = h.Describe()
	_ = h.IsLog(conversationID + ".db")
	_ = h.Versions(s.dir)

	s.Require().NoFileExists(marker)
}

func (s *AgyTestSuite) TestAgyIsRunWithNoStandardInput() {
	reader, writer, err := os.Pipe()
	s.Require().NoError(err)
	original := os.Stdin
	os.Stdin = reader
	s.T().Cleanup(func() {
		os.Stdin = original
		s.Require().NoError(reader.Close())
		s.Require().NoError(writer.Close())
	})
	executable := s.fakeAgy("while read line; do :; done\necho " + assumedVersion)
	h := agy.New()
	started := time.Now()

	key := h.VersionKey()

	s.Require().Equal("agy --version ("+executable+")", key)
	s.Require().Equal(assumedVersion, h.Versions(s.dir)(harness.Record{Line: 1, Proto: cleanStep()}))
	s.Require().Less(time.Since(started), 3*time.Second)
}

func (s *AgyTestSuite) TestAnUnregisteredAnyTypeIsAnUnknownFieldAtItsHolderNamingTheTypeURL() {
	const typeURL = "type.googleapis.com/no.such.Message"
	for _, holder := range anyHolders() {
		s.Run(holder.name, func() {
			path := s.conversation(conversationID+".db", inSequence(marshalStep(holder.holding(&anypb.Any{TypeUrl: typeURL, Value: []byte{1, 2, 3}})))...)

			report := s.inferred(path)

			s.Require().Len(report.Findings, 1, "findings: %+v", report.Findings)
			row := s.one(report, infer.KindUnknownField)
			s.Require().Equal(holder.prefix, row.KeyPath)
			s.Require().Equal("google.protobuf.Any", row.Message)
			s.Require().Equal(`type_url "`+typeURL+`" is not registered`, row.Detail)
			s.Require().True(row.Drift)
			s.Require().Equal(1, row.Count)
			s.Require().Equal(assumedVersion, row.AppVersion)
			s.Require().Equal(&infer.Location{File: path, Line: 1}, row.First)
		})
	}
}

func (s *AgyTestSuite) TestAnAnyTypeURLIsResolvedUnderTheRevisionPrefixThenAsIs() {
	const vendorName = "exa.cortex_pb.CortexStepMetadata"
	registered := string((&cortexpb.CortexStepMetadata{}).ProtoReflect().Descriptor().FullName())
	s.Require().Equal("antigravity.v1_6_4."+vendorName, registered)
	resolved := map[string]string{
		"the vendor name without the revision prefix": "type.googleapis.com/" + vendorName,
		"the name already under the revision prefix":  "type.googleapis.com/" + registered,
		"a bare name without a host":                  vendorName,
	}
	for _, holder := range anyHolders() {
		for name, typeURL := range resolved {
			s.Run(holder.name+": "+name, func() {
				payload := metadataAny(unknown(unknownNumber, protowire.VarintType))
				payload.TypeUrl = typeURL
				path := s.conversation(conversationID+".db", inSequence(marshalStep(holder.holding(payload)))...)

				report := s.inferred(path)

				s.Require().Len(report.Findings, 1, "findings: %+v", report.Findings)
				row := s.one(report, infer.KindUnknownField)
				s.Require().Equal(holder.prefix+".999", row.KeyPath)
				s.Require().Equal(registered, row.Message)
				s.Require().Empty(row.Detail)
				s.Require().Equal([]string{"varint"}, row.Observed)
				s.Require().Equal(1, row.Count)
				s.Require().True(row.Drift)
			})
		}
	}
}

func (s *AgyTestSuite) TestAnAnyTypeNameRegisteredNowhereIsNotRegisteredWhetherOrNotItLooksLikeAVendorName() {
	urls := map[string]string{
		"a vendor-looking name that does not exist": "type.googleapis.com/exa.cortex_pb.NoSuchMessage",
		"a name outside every package":              "type.googleapis.com/NoSuchMessage",
	}
	for name, typeURL := range urls {
		s.Run(name, func() {
			holder := anyHolders()[0]
			path := s.conversation(conversationID+".db", inSequence(marshalStep(holder.holding(&anypb.Any{TypeUrl: typeURL, Value: []byte{1, 2, 3}})))...)

			report := s.inferred(path)

			s.Require().Len(report.Findings, 1, "findings: %+v", report.Findings)
			row := s.one(report, infer.KindUnknownField)
			s.Require().Equal(holder.prefix, row.KeyPath)
			s.Require().Equal("google.protobuf.Any", row.Message)
			s.Require().Equal(`type_url "`+typeURL+`" is not registered`, row.Detail)
		})
	}
}

func (s *AgyTestSuite) TestAnAnyWhoseRegisteredTypeCannotDecodeItsValueIsUndecodableAtItsHolderNamingThePayloadType() {
	metadata := (&cortexpb.CortexStepMetadata{}).ProtoReflect().Descriptor().FullName()
	for _, holder := range anyHolders() {
		s.Run(holder.name, func() {
			garbage := &anypb.Any{TypeUrl: metadataURL(), Value: []byte{0xff, 0xff, 0xff}}
			path := s.conversation(conversationID+".db", inSequence(marshalStep(holder.holding(garbage)), marshalStep(holder.holding(garbage)))...)

			report := s.inferred(path)

			s.Require().Len(report.Findings, 1, "findings: %+v", report.Findings)
			row := s.one(report, infer.KindUndecodable)
			s.Require().Equal(holder.prefix, row.KeyPath)
			s.Require().Equal(string(metadata), row.Message)
			s.Require().NotEmpty(row.Detail)
			s.Require().Equal(2, row.Count)
			s.Require().True(row.Drift)
			s.Require().Equal(&infer.Location{File: path, Line: 1}, row.First)
		})
	}
}

func (s *AgyTestSuite) TestAnEmptyAnyHasNoFindings() {
	for _, holder := range anyHolders() {
		s.Run(holder.name, func() {
			path := s.conversation(conversationID+".db", inSequence(marshalStep(holder.holding(&anypb.Any{})))...)

			report := s.inferred(path)

			s.Require().Equal(1, report.Records)
			s.Require().Empty(report.Findings)
		})
	}
}

func (s *AgyTestSuite) TestAWireTypeMismatchInsideAnAnyContinuesTheKeyPathThroughTheAny() {
	metadata := (&cortexpb.CortexStepMetadata{}).ProtoReflect().Descriptor().FullName()
	for _, holder := range anyHolders() {
		s.Run(holder.name, func() {
			mismatched := &anypb.Any{TypeUrl: metadataURL(), Value: mismatchedGenerationVersion(protowire.BytesType)}
			path := s.conversation(conversationID+".db", inSequence(marshalStep(holder.holding(mismatched)))...)

			report := s.inferred(path)

			s.Require().Len(report.Findings, 1, "findings: %+v", report.Findings)
			row := s.one(report, infer.KindTypeMismatch)
			s.Require().Equal(holder.prefix+".step_generation_version", row.KeyPath)
			s.Require().Equal(string(metadata), row.Message)
			s.Require().Equal("uint32", row.Detail)
			s.Require().Equal([]string{"bytes"}, row.Observed)
			s.Require().True(row.Drift)
		})
	}
}

func (s *AgyTestSuite) TestANestedScalarEncodedWithAnotherWireTypeIsATypeMismatchNamedByItsFieldNotItsNumber() {
	metadata := (&cortexpb.CortexStepMetadata{}).ProtoReflect().Descriptor().FullName()
	path := s.conversation(conversationID+".db", inSequence(stepWithMetadata(mismatchedGenerationVersion(protowire.BytesType)))...)

	report := s.inferred(path)

	s.Require().Len(report.Findings, 1, "findings: %+v", report.Findings)
	row := s.one(report, infer.KindTypeMismatch)
	s.Require().Equal("metadata.step_generation_version", row.KeyPath)
	s.Require().Equal(string(metadata), row.Message)
	s.Require().Equal("uint32", row.Detail)
	s.Require().Equal([]string{"bytes"}, row.Observed)
	s.Require().Equal(1, row.Count)
	s.Require().True(row.Drift)
	s.Require().Equal(assumedVersion, row.AppVersion)
	s.Require().Equal(revision, row.Revision)
	s.Require().Equal(&infer.Location{File: path, Line: 1}, row.First)
	s.Require().Empty(ofKind(report, infer.KindUnknownField))
}

func (s *AgyTestSuite) TestDecoderRegressionAValidPackedRepeatedScalarFieldIsNotATypeMismatch() {
	reasons := protowire.AppendVarint(protowire.AppendVarint(nil, 1), 2)
	packed := protowire.AppendBytes(protowire.AppendTag(nil, nonStandardCreditReasonsField, protowire.BytesType), reasons)
	path := s.conversation(conversationID+".db", inSequence(stepWithMetadata(packed))...)

	report := s.inferred(path)

	s.Require().Equal(1, report.Records)
	s.Require().Empty(report.Findings)
}

func (s *AgyTestSuite) TestTheSameMismatchTwiceInOneStepCountsOnceAndEveryWireTypeSeenIsObserved() {
	twice := withUnknown(mismatchedGenerationVersion(protowire.BytesType), mismatchedGenerationVersion(protowire.BytesType))
	path := s.conversation(conversationID+".db",
		step{idx: 0, payload: stepWithMetadata(twice)},
		step{idx: 1, payload: stepWithMetadata(mismatchedGenerationVersion(protowire.Fixed32Type))},
		step{idx: 2, payload: cleanStep()},
	)

	report := s.inferred(path)

	s.Require().Len(report.Findings, 1, "findings: %+v", report.Findings)
	row := s.one(report, infer.KindTypeMismatch)
	s.Require().Equal(2, row.Count)
	s.Require().Equal([]string{"bytes", "fixed32"}, row.Observed)
	s.Require().Equal(&infer.Location{File: path, Line: 1}, row.First)
}

func (s *AgyTestSuite) fakeAgy(body string) string {
	dir := s.T().TempDir()
	executable := filepath.Join(dir, "agy")
	script := "#!/bin/sh\n[ \"$#\" = 1 ] && [ \"$1\" = \"--version\" ] || exit 9\n" + body + "\n"
	s.Require().NoError(os.WriteFile(executable, []byte(script), 0o755))
	s.Require().NoError(os.Chmod(executable, 0o755))
	s.T().Setenv("PATH", dir)
	return executable
}

func (s *AgyTestSuite) linesIn(path string) int {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0
	}
	s.Require().NoError(err)
	return len(strings.Fields(string(data)))
}

func shellQuote(path string) string {
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}

func metadataURL() string {
	return "type.googleapis.com/" + string((&cortexpb.CortexStepMetadata{}).ProtoReflect().Descriptor().FullName())
}

func mismatchedGenerationVersion(wireType protowire.Type) []byte {
	return unknown(stepGenerationVersionField, wireType)
}

func stepWithMetadata(metadata []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(nil, metadataField, protowire.BytesType), metadata)
}
