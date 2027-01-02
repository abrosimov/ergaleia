package infer_test

import (
	"testing"

	"github.com/stretchr/testify/suite"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/abrosimov/ergaleia/harness"
	"github.com/abrosimov/ergaleia/schema/infer"
)

const (
	fixturePackage   = "ergaleiatest"
	colourEnum       = fixturePackage + ".Colour"
	swatchMessage    = fixturePackage + ".Swatch"
	frameMessage     = fixturePackage + ".Frame"
	pocketMessage    = fixturePackage + ".Pocket"
	attachmentsField = protowire.Number(155)
	colourField      = protowire.Number(1)
	shadesField      = protowire.Number(2)
	byNameField      = protowire.Number(3)
	pocketsField     = protowire.Number(4)
	notesField       = protowire.Number(5)
	nestedField      = protowire.Number(6)
	innerField       = protowire.Number(7)
	choiceMessage    = protowire.Number(8)
	choiceScalar     = protowire.Number(9)
	declaredColour   = 1
	undeclaredColour = 9
)

func init() {
	registerFixtureTypes()
}

func fixtureField(name string, number int32, label descriptorpb.FieldDescriptorProto_Label,
	kind descriptorpb.FieldDescriptorProto_Type, typeName string,
) *descriptorpb.FieldDescriptorProto {
	described := &descriptorpb.FieldDescriptorProto{
		Name:   proto.String(name),
		Number: proto.Int32(number),
		Label:  label.Enum(),
		Type:   kind.Enum(),
	}
	if typeName != "" {
		described.TypeName = proto.String(typeName)
	}
	return described
}

// No message reachable from an antigravity step has an enum as a map value, so the fixtures hold one in an Any payload.
func registerFixtureTypes() {
	optional, repeated := descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL, descriptorpb.FieldDescriptorProto_LABEL_REPEATED
	enumKind, messageKind := descriptorpb.FieldDescriptorProto_TYPE_ENUM, descriptorpb.FieldDescriptorProto_TYPE_MESSAGE
	stringKind := descriptorpb.FieldDescriptorProto_TYPE_STRING
	colour := "." + colourEnum
	byNameEntry := &descriptorpb.DescriptorProto{
		Name:    proto.String("ByNameEntry"),
		Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)},
		Field: []*descriptorpb.FieldDescriptorProto{
			fixtureField("key", 1, optional, stringKind, ""),
			fixtureField("value", 2, optional, enumKind, colour),
		},
	}
	pocketsEntry := &descriptorpb.DescriptorProto{
		Name:    proto.String("PocketsEntry"),
		Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)},
		Field: []*descriptorpb.FieldDescriptorProto{
			fixtureField("key", 1, optional, stringKind, ""),
			fixtureField("value", 2, optional, messageKind, "."+pocketMessage),
		},
	}
	notesEntry := &descriptorpb.DescriptorProto{
		Name:    proto.String("NotesEntry"),
		Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)},
		Field: []*descriptorpb.FieldDescriptorProto{
			fixtureField("key", 1, optional, stringKind, ""),
			fixtureField("value", 2, optional, messageKind, ".google.protobuf.Any"),
		},
	}
	int32Kind := descriptorpb.FieldDescriptorProto_TYPE_INT32
	choiceMessageField := fixtureField("a", int32(choiceMessage), optional, messageKind, "."+swatchMessage)
	choiceMessageField.OneofIndex = proto.Int32(0)
	choiceScalarField := fixtureField("b", int32(choiceScalar), optional, int32Kind, "")
	choiceScalarField.OneofIndex = proto.Int32(0)
	swatch := &descriptorpb.DescriptorProto{
		Name:      proto.String("Swatch"),
		OneofDecl: []*descriptorpb.OneofDescriptorProto{{Name: proto.String("choice")}},
		Field: []*descriptorpb.FieldDescriptorProto{
			choiceMessageField,
			choiceScalarField,
			fixtureField("colour", int32(colourField), optional, enumKind, colour),
			fixtureField("shades", int32(shadesField), repeated, enumKind, colour),
			fixtureField("by_name", int32(byNameField), repeated, messageKind, "."+swatchMessage+".ByNameEntry"),
			fixtureField("pockets", int32(pocketsField), repeated, messageKind, "."+swatchMessage+".PocketsEntry"),
			fixtureField("notes", int32(notesField), repeated, messageKind, "."+swatchMessage+".NotesEntry"),
			fixtureField("nested", int32(nestedField), repeated, messageKind, "."+swatchMessage),
			fixtureField("inner", int32(innerField), optional, messageKind, "."+swatchMessage),
		},
		NestedType: []*descriptorpb.DescriptorProto{byNameEntry, pocketsEntry, notesEntry},
	}
	pocket := &descriptorpb.DescriptorProto{
		Name:  proto.String("Pocket"),
		Field: []*descriptorpb.FieldDescriptorProto{fixtureField("colour", 1, optional, enumKind, colour)},
	}
	frame := &descriptorpb.DescriptorProto{
		Name:  proto.String("Frame"),
		Field: []*descriptorpb.FieldDescriptorProto{fixtureField("colour", 1, optional, messageKind, ".google.protobuf.Any")},
	}
	file, err := protodesc.NewFile(&descriptorpb.FileDescriptorProto{
		Name:       proto.String("ergaleiatest/swatch.proto"),
		Package:    proto.String(fixturePackage),
		Syntax:     proto.String("proto3"),
		Dependency: []string{"google/protobuf/any.proto"},
		EnumType: []*descriptorpb.EnumDescriptorProto{{
			Name: proto.String("Colour"),
			Value: []*descriptorpb.EnumValueDescriptorProto{
				{Name: proto.String("COLOUR_UNSPECIFIED"), Number: proto.Int32(0)},
				{Name: proto.String("COLOUR_RED"), Number: proto.Int32(declaredColour)},
			},
		}},
		MessageType: []*descriptorpb.DescriptorProto{swatch, frame, pocket},
	}, protoregistry.GlobalFiles)
	if err != nil {
		panic(err)
	}
	if err := protoregistry.GlobalFiles.RegisterFile(file); err != nil {
		panic(err)
	}
	for i := range file.Messages().Len() {
		if err := protoregistry.GlobalTypes.RegisterMessage(dynamicpb.NewMessageType(file.Messages().Get(i))); err != nil {
			panic(err)
		}
	}
}

func varintField(number protowire.Number, value uint64) []byte {
	return protowire.AppendVarint(protowire.AppendTag(nil, number, protowire.VarintType), value)
}

func bytesField(number protowire.Number, value []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(nil, number, protowire.BytesType), value)
}

func joined(parts ...[]byte) []byte {
	var out []byte
	for _, part := range parts {
		out = append(out, part...)
	}
	return out
}

func typeURL(message string) string {
	return "type.googleapis.com/" + message
}

func anyValue(url string, value []byte) []byte {
	return joined(bytesField(1, []byte(url)), bytesField(2, value))
}

func attachmentStep(url string, value []byte) []byte {
	return bytesField(attachmentsField, anyValue(url, value))
}

func swatchStep(swatch []byte) []byte {
	return attachmentStep(typeURL(swatchMessage), swatch)
}

func packedVarints(numbers ...uint64) []byte {
	var packed []byte
	for _, number := range numbers {
		packed = protowire.AppendVarint(packed, number)
	}
	return packed
}

func byNameEntry(key string, value uint64) []byte {
	return bytesField(byNameField, joined(bytesField(1, []byte(key)), varintField(2, value)))
}

func entryOf(field protowire.Number, parts ...[]byte) []byte {
	return bytesField(field, joined(parts...))
}

func pocketEntry(key string, pocket []byte) []byte {
	return entryOf(pocketsField, bytesField(1, []byte(key)), bytesField(2, pocket))
}

func noteEntry(key string, note []byte) []byte {
	return entryOf(notesField, bytesField(1, []byte(key)), bytesField(2, note))
}

type StepTestSuite struct {
	InferTestSuite
}

func TestStepTestSuite(t *testing.T) {
	suite.Run(t, new(StepTestSuite))
}

func (s *InferTestSuite) runSteps(steps ...[]byte) (*infer.Report, string) {
	records := make([]harness.Record, 0, len(steps))
	for i, payload := range steps {
		records = append(records, harness.Record{Line: i + 1, Proto: payload})
	}
	h := &memoryHarness{name: agyVendor, records: records, versionOf: func(harness.Record) string { return agyVersion }}
	path := s.write("conversation.db", "not read")
	return s.runWith(h, infer.Options{Paths: []string{path}}), path
}

func (s *StepTestSuite) TestAnUndeclaredEnumNumberInAnAnyPayloadIsReportedAtItsFieldThroughTheAny() {
	cases := []struct {
		name     string
		swatch   []byte
		keyPath  string
		observed []string
	}{
		{
			name:     "a singular enum",
			swatch:   varintField(colourField, undeclaredColour),
			keyPath:  "attachments[].colour",
			observed: []string{"9"},
		},
		{
			name:     "a packed repeated enum",
			swatch:   bytesField(shadesField, packedVarints(declaredColour, undeclaredColour)),
			keyPath:  "attachments[].shades[]",
			observed: []string{"9"},
		},
		{
			name:     "an unpacked repeated enum",
			swatch:   joined(varintField(shadesField, declaredColour), varintField(shadesField, undeclaredColour)),
			keyPath:  "attachments[].shades[]",
			observed: []string{"9"},
		},
		{
			name:     "a map value",
			swatch:   byNameEntry("a", undeclaredColour),
			keyPath:  "attachments[].by_name{}",
			observed: []string{"9"},
		},
		{
			name:     "a map value among declared ones",
			swatch:   joined(byNameEntry("a", declaredColour), byNameEntry("b", undeclaredColour), byNameEntry("c", 0)),
			keyPath:  "attachments[].by_name{}",
			observed: []string{"9"},
		},
		{
			name:     "two map values",
			swatch:   joined(byNameEntry("a", undeclaredColour), byNameEntry("b", 10)),
			keyPath:  "attachments[].by_name{}",
			observed: []string{"10", "9"},
		},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			report, path := s.runSteps(swatchStep(tc.swatch))

			s.Require().Len(report.Findings, 1, "findings: %+v", report.Findings)
			row := s.one(report, infer.KindUnknownEnumValue)
			s.Require().Equal(swatchMessage, row.Message)
			s.Require().Equal(tc.keyPath, row.KeyPath)
			s.Require().Equal(colourEnum, row.Detail)
			s.Require().Equal(tc.observed, row.Observed)
			s.Require().Equal(1, row.Count)
			s.Require().True(row.Drift)
			s.Require().Equal(agyVersion, row.AppVersion)
			s.Require().Equal(agyRevision, row.Revision)
			s.Require().Equal(&infer.Location{File: path, Line: 1}, row.First)
		})
	}
}

func (s *StepTestSuite) TestDeclaredEnumNumbersInAnAnyPayloadAreNotDrift() {
	swatch := joined(
		varintField(colourField, declaredColour),
		bytesField(shadesField, packedVarints(0, declaredColour)),
		byNameEntry("a", declaredColour),
		byNameEntry("b", 0),
	)

	report, _ := s.runSteps(swatchStep(swatch))

	s.Require().Equal(1, report.Records)
	s.Require().Empty(report.Findings)
}

func (s *StepTestSuite) TestTheSameMapFieldUndeclaredInTwoStepsCountsBothAndObservesEveryNumber() {
	report, path := s.runSteps(
		swatchStep(byNameEntry("a", declaredColour)),
		swatchStep(byNameEntry("a", undeclaredColour)),
		swatchStep(byNameEntry("a", 10)),
	)

	s.Require().Len(report.Findings, 1, "findings: %+v", report.Findings)
	row := s.one(report, infer.KindUnknownEnumValue)
	s.Require().Equal(2, row.Count)
	s.Require().Equal([]string{"10", "9"}, row.Observed)
	s.Require().Equal(&infer.Location{File: path, Line: 2}, row.First)
}

func (s *StepTestSuite) requireOnlyFinding(report *infer.Report, kind infer.Kind, message, keyPath, detail string,
	observed []string,
) infer.Finding {
	s.Require().Len(report.Findings, 1, "findings: %+v", report.Findings)
	row := s.one(report, kind)
	s.Require().Equal(message, row.Message)
	s.Require().Equal(keyPath, row.KeyPath)
	s.Require().Equal(detail, row.Detail)
	s.Require().Equal(observed, row.Observed)
	s.Require().Equal(1, row.Count)
	s.Require().True(row.Drift)
	return row
}

func (s *StepTestSuite) TestAMapEntryKeyOfTheWrongWireTypeIsATypeMismatchAtTheMap() {
	entry := entryOf(byNameField, varintField(1, 5), varintField(2, declaredColour))

	report, path := s.runSteps(swatchStep(entry))

	row := s.requireOnlyFinding(report, infer.KindTypeMismatch, swatchMessage, "attachments[].by_name{}", "string", []string{"varint"})
	s.Require().Equal(&infer.Location{File: path, Line: 1}, row.First)
}

func (s *StepTestSuite) TestAMapEntryValueOfTheWrongWireTypeIsATypeMismatchAtTheMap() {
	entry := entryOf(byNameField, bytesField(1, []byte("a")), bytesField(2, []byte("red")))

	report, _ := s.runSteps(swatchStep(entry))

	s.requireOnlyFinding(report, infer.KindTypeMismatch, swatchMessage, "attachments[].by_name{}", "Colour", []string{"bytes"})
}

func (s *StepTestSuite) TestAMapEntryFieldBesideTheKeyAndValueIsAnUnknownFieldUnderTheMap() {
	entry := entryOf(byNameField, bytesField(1, []byte("a")), varintField(2, declaredColour), varintField(3, 7))

	report, _ := s.runSteps(swatchStep(entry))

	s.requireOnlyFinding(report, infer.KindUnknownField, swatchMessage, "attachments[].by_name{}.3", "", []string{"varint"})
}

func (s *StepTestSuite) TestAMessageValuedMapIsCheckedInsideItsValues() {
	cases := []struct {
		name     string
		swatch   []byte
		kind     infer.Kind
		message  string
		keyPath  string
		detail   string
		observed []string
	}{
		{
			name:     "an undeclared field in one of several values",
			swatch:   joined(pocketEntry("a", varintField(1, declaredColour)), pocketEntry("b", varintField(999, 1))),
			kind:     infer.KindUnknownField,
			message:  pocketMessage,
			keyPath:  "attachments[].pockets{}.999",
			observed: []string{"varint"},
		},
		{
			name:     "an Any value whose payload has an undeclared enum number",
			swatch:   noteEntry("a", anyValue(typeURL(swatchMessage), varintField(colourField, undeclaredColour))),
			kind:     infer.KindUnknownEnumValue,
			message:  swatchMessage,
			keyPath:  "attachments[].notes{}.colour",
			detail:   colourEnum,
			observed: []string{"9"},
		},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			report, _ := s.runSteps(swatchStep(tc.swatch))

			s.requireOnlyFinding(report, tc.kind, tc.message, tc.keyPath, tc.detail, tc.observed)
		})
	}
}

func (s *StepTestSuite) TestAMapBelowOtherMessageFieldsIsCheckedInEveryOccurrence() {
	cases := []struct {
		name     string
		swatch   []byte
		kind     infer.Kind
		keyPath  string
		detail   string
		observed []string
	}{
		{
			name:     "an element of a repeated field before a clean one",
			swatch:   joined(bytesField(nestedField, byNameEntry("a", undeclaredColour)), bytesField(nestedField, byNameEntry("b", declaredColour))),
			kind:     infer.KindUnknownEnumValue,
			keyPath:  "attachments[].nested[].by_name{}",
			detail:   colourEnum,
			observed: []string{"9"},
		},
		{
			name:     "an element of a repeated field after a clean one",
			swatch:   joined(bytesField(nestedField, byNameEntry("a", declaredColour)), bytesField(nestedField, byNameEntry("b", undeclaredColour))),
			kind:     infer.KindUnknownEnumValue,
			keyPath:  "attachments[].nested[].by_name{}",
			detail:   colourEnum,
			observed: []string{"9"},
		},
		{
			name:     "two elements of a repeated field",
			swatch:   joined(bytesField(nestedField, byNameEntry("a", undeclaredColour)), bytesField(nestedField, byNameEntry("b", 10))),
			kind:     infer.KindUnknownEnumValue,
			keyPath:  "attachments[].nested[].by_name{}",
			detail:   colourEnum,
			observed: []string{"10", "9"},
		},
		{
			name:     "two occurrences of a singular field",
			swatch:   joined(bytesField(innerField, byNameEntry("a", undeclaredColour)), bytesField(innerField, byNameEntry("b", 10))),
			kind:     infer.KindUnknownEnumValue,
			keyPath:  "attachments[].inner.by_name{}",
			detail:   colourEnum,
			observed: []string{"10", "9"},
		},
		{
			name:     "a second occurrence of a singular field after a clean one",
			swatch:   joined(bytesField(innerField, byNameEntry("a", declaredColour)), bytesField(innerField, byNameEntry("b", undeclaredColour))),
			kind:     infer.KindUnknownEnumValue,
			keyPath:  "attachments[].inner.by_name{}",
			detail:   colourEnum,
			observed: []string{"9"},
		},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			report, _ := s.runSteps(swatchStep(tc.swatch))

			s.requireOnlyFinding(report, tc.kind, swatchMessage, tc.keyPath, tc.detail, tc.observed)
		})
	}
}

func (s *StepTestSuite) TestTheSameMapKeyWithTwoUndeclaredValuesInOneStepObservesBoth() {
	report, _ := s.runSteps(swatchStep(joined(byNameEntry("a", undeclaredColour), byNameEntry("a", 10))))

	s.requireOnlyFinding(report, infer.KindUnknownEnumValue, swatchMessage, "attachments[].by_name{}", colourEnum, []string{"10", "9"})
}

func (s *StepTestSuite) TestCleanMessageValuedMapEntriesAreNotDrift() {
	swatch := joined(
		pocketEntry("a", varintField(1, declaredColour)),
		pocketEntry("b", nil),
		entryOf(pocketsField, bytesField(1, []byte("c"))),
		noteEntry("d", anyValue(typeURL(swatchMessage), varintField(colourField, declaredColour))),
		noteEntry("e", nil),
	)

	report, _ := s.runSteps(swatchStep(swatch))

	s.Require().Equal(1, report.Records)
	s.Require().Empty(report.Findings)
}

func (s *StepTestSuite) TestAOneofMemberReplacedByAnotherMemberIsNotCheckedInItsDiscardedOccurrence() {
	swatch := joined(
		bytesField(choiceMessage, byNameEntry("x", undeclaredColour)),
		varintField(choiceScalar, 1),
		bytesField(choiceMessage, byNameEntry("y", declaredColour)),
	)

	report, _ := s.runSteps(swatchStep(swatch))

	s.Require().Equal(1, report.Records)
	s.Require().Empty(report.Findings)
}

func (s *StepTestSuite) TestARepeatedElementBelowAReplacedOneofMemberIsCheckedInTheOccurrenceThatDecodingKept() {
	swatch := joined(
		bytesField(choiceMessage, bytesField(nestedField, byNameEntry("x", declaredColour))),
		varintField(choiceScalar, 1),
		bytesField(choiceMessage, bytesField(nestedField, byNameEntry("y", undeclaredColour))),
	)

	report, _ := s.runSteps(swatchStep(swatch))

	s.requireOnlyFinding(report, infer.KindUnknownEnumValue, swatchMessage, "attachments[].a.nested[].by_name{}", colourEnum, []string{"9"})
}

func (s *StepTestSuite) TestARepeatedElementOfTheWrongWireTypeBetweenTwoElementsKeepsTheElementsChecked() {
	swatch := joined(
		bytesField(nestedField, byNameEntry("a", declaredColour)),
		varintField(nestedField, 5),
		bytesField(nestedField, byNameEntry("b", undeclaredColour)),
	)

	report, _ := s.runSteps(swatchStep(swatch))

	s.Require().Len(report.Findings, 2, "findings: %+v", report.Findings)
	mismatch := s.one(report, infer.KindTypeMismatch)
	s.Require().Equal(swatchMessage, mismatch.Message)
	s.Require().Equal("attachments[].nested", mismatch.KeyPath)
	s.Require().Equal("repeated Swatch", mismatch.Detail)
	s.Require().Equal([]string{"varint"}, mismatch.Observed)
	enum := s.one(report, infer.KindUnknownEnumValue)
	s.Require().Equal(swatchMessage, enum.Message)
	s.Require().Equal("attachments[].nested[].by_name{}", enum.KeyPath)
	s.Require().Equal(colourEnum, enum.Detail)
	s.Require().Equal([]string{"9"}, enum.Observed)
}

func (s *StepTestSuite) TestAMapFieldWrittenAsAVarintIsATypeMismatchAtTheFieldAndNotWalkedAsAnEntry() {
	report, _ := s.runSteps(swatchStep(varintField(byNameField, undeclaredColour)))

	s.requireOnlyFinding(report, infer.KindTypeMismatch, swatchMessage, "attachments[].by_name", "map<string, Colour>", []string{"varint"})
}

func (s *StepTestSuite) TestAMessageValuedMapValueThatDoesNotDecodeMakesTheEnclosingPayloadUndecodable() {
	truncated := protowire.AppendTag(nil, colourField, protowire.VarintType)

	report, path := s.runSteps(swatchStep(pocketEntry("a", truncated)))

	s.Require().Len(report.Findings, 1, "findings: %+v", report.Findings)
	row := s.one(report, infer.KindUndecodable)
	type where struct{ Message, KeyPath string }
	s.Require().Equal(where{swatchMessage, "attachments[]"}, where{row.Message, row.KeyPath})
	s.Require().NotEmpty(row.Detail)
	s.Require().Equal(&infer.Location{File: path, Line: 1}, row.First)
}
