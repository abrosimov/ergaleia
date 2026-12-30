package infer

import (
	"fmt"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/abrosimov/ergaleia/harness"
)

const (
	anyTypeURLField protoreflect.Name = "type_url"
	anyValueField   protoreflect.Name = "value"
	mapValueNumber  protowire.Number  = 2
)

func (a *analysis) analyseProto(path, appVersion string, logged harness.Record, at *Location) {
	res := a.resolver.resolve(appVersion)
	messageName, noMessage := res.stepMessage, reasonNoStepMessage
	if logged.Message == harness.MetadataMessage {
		messageName, noMessage = res.metadataMessage, reasonNoMetadataMessage
	}
	if res.reason == "" && messageName == "" {
		res.reason = noMessage
	}
	var messageType protoreflect.MessageType
	if res.reason == "" {
		if messageType = a.messageType(messageName); messageType == nil {
			res.reason = reasonRevisionNotBuilt
		}
	}
	if res.reason != "" {
		a.unresolved(appVersion, res, at)
		return
	}
	record := messageType.New()
	if err := proto.Unmarshal(logged.Proto, record.Interface()); err != nil {
		a.findings.add(findingKey{
			kind:       KindUndecodable,
			appVersion: appVersion,
			revision:   res.revision,
			message:    messageName,
			detail:     err.Error(),
			file:       path,
		}, at, "")
		return
	}
	check := &protoCheck{
		analysis:   a,
		appVersion: appVersion,
		revision:   res.revision,
		typePrefix: revisionTypePrefix(a.harness.Name(), res.revision),
		at:         at,
	}
	check.message(record, "")
}

func (a *analysis) messageType(name string) protoreflect.MessageType {
	if found, ok := a.messageTypes[name]; ok {
		return found
	}
	found, err := protoregistry.GlobalTypes.FindMessageByName(protoreflect.FullName(name))
	if err != nil {
		found = nil
	}
	a.messageTypes[name] = found
	return found
}

type protoCheck struct {
	analysis   *analysis
	appVersion string
	revision   string
	typePrefix string
	at         *Location
	reported   map[findingKey]bool
}

func (c *protoCheck) message(m protoreflect.Message, path string) {
	c.unknownFields(m, path)
	desc := m.Descriptor()
	if desc.FullName() == anyMessage {
		c.anyPayload(m, path)
		return
	}
	m.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		c.field(desc, field, value, joinPath(path, fieldName(field)))
		return true
	})
}

// Decoding keeps a declared field whose wire type its kind does not accept with the unknown fields.
func (c *protoCheck) unknownFields(m protoreflect.Message, path string) {
	desc := m.Descriptor()
	for unknown := m.GetUnknown(); len(unknown) > 0; {
		number, wireType, tagSize := protowire.ConsumeTag(unknown)
		if tagSize < 0 {
			return
		}
		valueSize := protowire.ConsumeFieldValue(number, wireType, unknown[tagSize:])
		if valueSize < 0 {
			return
		}
		value := unknown[tagSize : tagSize+valueSize]
		unknown = unknown[tagSize+valueSize:]
		field := desc.Fields().ByNumber(number)
		switch {
		case field == nil:
			c.finding(KindUnknownField, desc, joinPath(path, strconv.Itoa(int(number))), "", wireTypeName(wireType))
		case c.reportedClosedEnum(desc, field, wireType, value, joinPath(path, fieldName(field))):
		case !acceptsWireType(field, wireType):
			c.finding(KindTypeMismatch, desc, joinPath(path, fieldName(field)), describeField(field), wireTypeName(wireType))
		default:
			c.finding(KindUnknownField, desc, joinPath(path, strconv.Itoa(int(number))), "", wireTypeName(wireType))
		}
	}
}

// A decoder with closed enum semantics keeps an undeclared value with the unknown fields under the field's number,
// and for a map the whole entry. Go's decoder treats every enum as open and keeps such a value in its field instead.
func (c *protoCheck) reportedClosedEnum(holder protoreflect.MessageDescriptor, field protoreflect.FieldDescriptor,
	wireType protowire.Type, value []byte, path string,
) bool {
	element, repeated := field, field.IsList()
	switch {
	case field.IsMap():
		element, path = field.MapValue(), path+mapMarker
		if element.Enum() == nil || wireType != protowire.BytesType {
			return false
		}
		entry, n := protowire.ConsumeBytes(value)
		if n < 0 {
			return false
		}
		value, wireType = mapEntryValue(entry)
	case repeated:
		path += listMarker
	}
	if element.Enum() == nil {
		return false
	}
	numbers, ok := enumNumbers(wireType, value, repeated)
	if !ok {
		return false
	}
	for _, number := range numbers {
		c.enumValue(holder, element.Enum(), number, path)
	}
	return true
}

func mapEntryValue(entry []byte) ([]byte, protowire.Type) {
	var value []byte
	var valueType protowire.Type
	for len(entry) > 0 {
		number, wireType, tagSize := protowire.ConsumeTag(entry)
		if tagSize < 0 {
			return nil, 0
		}
		size := protowire.ConsumeFieldValue(number, wireType, entry[tagSize:])
		if size < 0 {
			return nil, 0
		}
		if number == mapValueNumber {
			value, valueType = entry[tagSize:tagSize+size], wireType
		}
		entry = entry[tagSize+size:]
	}
	return value, valueType
}

func enumNumbers(wireType protowire.Type, value []byte, packable bool) ([]protoreflect.EnumNumber, bool) {
	switch {
	case wireType == protowire.VarintType:
		v, n := protowire.ConsumeVarint(value)
		if n < 0 {
			return nil, false
		}
		return []protoreflect.EnumNumber{protoreflect.EnumNumber(int32(v))}, true
	case wireType == protowire.BytesType && packable:
		packed, n := protowire.ConsumeBytes(value)
		if n < 0 {
			return nil, false
		}
		var numbers []protoreflect.EnumNumber
		for len(packed) > 0 {
			v, size := protowire.ConsumeVarint(packed)
			if size < 0 {
				return nil, false
			}
			numbers = append(numbers, protoreflect.EnumNumber(int32(v)))
			packed = packed[size:]
		}
		return numbers, true
	default:
		return nil, false
	}
}

func (c *protoCheck) anyPayload(m protoreflect.Message, path string) {
	fields := m.Descriptor().Fields()
	typeURL := m.Get(fields.ByName(anyTypeURLField)).String()
	value := m.Get(fields.ByName(anyValueField)).Bytes()
	if typeURL == "" && len(value) == 0 {
		return
	}
	payloadType, err := c.payloadType(typeURL)
	if err != nil {
		c.finding(KindUnknownField, m.Descriptor(), path, fmt.Sprintf("type_url %q is not registered", typeURL), "")
		return
	}
	payload := payloadType.New()
	if err := proto.Unmarshal(value, payload.Interface()); err != nil {
		c.finding(KindUndecodable, payload.Descriptor(), path, err.Error(), "")
		return
	}
	c.message(payload, path)
}

func (c *protoCheck) payloadType(typeURL string) (protoreflect.MessageType, error) {
	name := typeURL[strings.LastIndexByte(typeURL, '/')+1:]
	if found, err := protoregistry.GlobalTypes.FindMessageByName(protoreflect.FullName(c.typePrefix + name)); err == nil {
		return found, nil
	}
	return protoregistry.GlobalTypes.FindMessageByURL(typeURL)
}

func (c *protoCheck) field(holder protoreflect.MessageDescriptor, field protoreflect.FieldDescriptor,
	value protoreflect.Value, path string,
) {
	switch {
	case field.IsMap():
		element := field.MapValue()
		value.Map().Range(func(_ protoreflect.MapKey, v protoreflect.Value) bool {
			c.element(holder, element, v, path+mapMarker)
			return true
		})
	case field.IsList():
		list := value.List()
		for i := range list.Len() {
			c.element(holder, field, list.Get(i), path+listMarker)
		}
	default:
		c.element(holder, field, value, path)
	}
}

func (c *protoCheck) element(holder protoreflect.MessageDescriptor, field protoreflect.FieldDescriptor,
	value protoreflect.Value, path string,
) {
	switch {
	case field.Message() != nil:
		c.message(value.Message(), path)
	case field.Enum() != nil:
		c.enumValue(holder, field.Enum(), value.Enum(), path)
	}
}

func (c *protoCheck) enumValue(holder protoreflect.MessageDescriptor, enum protoreflect.EnumDescriptor,
	number protoreflect.EnumNumber, path string,
) {
	if enum.Values().ByNumber(number) != nil {
		return
	}
	c.finding(KindUnknownEnumValue, holder, path, string(enum.FullName()), strconv.Itoa(int(number)))
}

func (c *protoCheck) finding(kind Kind, desc protoreflect.MessageDescriptor, keyPath, detail, observed string) {
	key := findingKey{
		kind:       kind,
		appVersion: c.appVersion,
		revision:   c.revision,
		message:    string(desc.FullName()),
		keyPath:    keyPath,
		detail:     detail,
	}
	if c.reported[key] {
		c.analysis.findings.observe(key, observed)
		return
	}
	if c.reported == nil {
		c.reported = map[findingKey]bool{}
	}
	c.reported[key] = true
	c.analysis.findings.add(key, c.at, observed)
}

func acceptsWireType(field protoreflect.FieldDescriptor, wireType protowire.Type) bool {
	var want protowire.Type
	switch field.Kind() {
	case protoreflect.BoolKind, protoreflect.EnumKind,
		protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Uint32Kind,
		protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Uint64Kind:
		want = protowire.VarintType
	case protoreflect.Fixed32Kind, protoreflect.Sfixed32Kind, protoreflect.FloatKind:
		want = protowire.Fixed32Type
	case protoreflect.Fixed64Kind, protoreflect.Sfixed64Kind, protoreflect.DoubleKind:
		want = protowire.Fixed64Type
	case protoreflect.GroupKind:
		want = protowire.StartGroupType
	case protoreflect.StringKind, protoreflect.BytesKind, protoreflect.MessageKind:
		want = protowire.BytesType
	default:
		return false
	}
	return wireType == want
}

func fieldName(field protoreflect.FieldDescriptor) string {
	if field.IsExtension() {
		return "[" + string(field.FullName()) + "]"
	}
	return string(field.Name())
}

func wireTypeName(wireType protowire.Type) string {
	switch wireType {
	case protowire.VarintType:
		return "varint"
	case protowire.Fixed32Type:
		return "fixed32"
	case protowire.Fixed64Type:
		return "fixed64"
	case protowire.BytesType:
		return "bytes"
	case protowire.StartGroupType:
		return "group"
	default:
		return "wire type " + strconv.Itoa(int(wireType))
	}
}
