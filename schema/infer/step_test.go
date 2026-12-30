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
	attachmentsField = protowire.Number(155)
	colourField      = protowire.Number(1)
	shadesField      = protowire.Number(2)
	byNameField      = protowire.Number(3)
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
	swatch := &descriptorpb.DescriptorProto{
		Name: proto.String("Swatch"),
		Field: []*descriptorpb.FieldDescriptorProto{
			fixtureField("colour", int32(colourField), optional, enumKind, colour),
			fixtureField("shades", int32(shadesField), repeated, enumKind, colour),
			fixtureField("by_name", int32(byNameField), repeated, messageKind, "."+swatchMessage+".ByNameEntry"),
		},
		NestedType: []*descriptorpb.DescriptorProto{byNameEntry},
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
		MessageType: []*descriptorpb.DescriptorProto{swatch, frame},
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
