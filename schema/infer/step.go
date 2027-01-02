package infer

import (
	"bytes"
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
	check.message(record, logged.Proto, "")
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

func (c *protoCheck) message(m protoreflect.Message, raw []byte, path string) {
	c.unknownFields(m, path)
	desc := m.Descriptor()
	if desc.FullName() == anyMessage {
		c.anyPayload(m, path)
		return
	}
	encoded := messageEncodings(desc, raw)
	m.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		c.field(desc, field, value, encoded[field.Number()], joinPath(path, fieldName(field)))
		return true
	})
}

// messageEncodings gives, by field number, the encoding of each occurrence of a declared or extension field that
// decodes as a message: one per element of a list, and the occurrences of a singular field, which decoding merges.
// An occurrence of a oneof member discards those collected for its other members, as decoding resets the oneof.
func messageEncodings(desc protoreflect.MessageDescriptor, raw []byte) map[protowire.Number][][]byte {
	var encoded map[protowire.Number][][]byte
	for len(raw) > 0 {
		number, wireType, tagSize := protowire.ConsumeTag(raw)
		if tagSize < 0 {
			return encoded
		}
		valueSize := protowire.ConsumeFieldValue(number, wireType, raw[tagSize:])
		if valueSize < 0 {
			return encoded
		}
		value := raw[tagSize : tagSize+valueSize]
		raw = raw[tagSize+valueSize:]
		field := fieldOrExtension(desc, number)
		if field == nil || !acceptsWireType(field, wireType) {
			continue
		}
		if oneof := field.ContainingOneof(); oneof != nil {
			for i := range oneof.Fields().Len() {
				if member := oneof.Fields().Get(i); member.Number() != number {
					delete(encoded, member.Number())
				}
			}
		}
		if field.Message() == nil {
			continue
		}
		var payload []byte
		var n int
		switch wireType {
		case protowire.BytesType:
			payload, n = protowire.ConsumeBytes(value)
		case protowire.StartGroupType:
			payload, n = protowire.ConsumeGroup(number, value)
		default:
			continue
		}
		if n < 0 {
			return encoded
		}
		if encoded == nil {
			encoded = map[protowire.Number][][]byte{}
		}
		encoded[number] = append(encoded[number], payload)
	}
	return encoded
}

func fieldOrExtension(desc protoreflect.MessageDescriptor, number protowire.Number) protoreflect.FieldDescriptor {
	if field := desc.Fields().ByNumber(number); field != nil {
		return field
	}
	extension, err := protoregistry.GlobalTypes.FindExtensionByNumber(desc.FullName(), number)
	if err != nil {
		return nil
	}
	return extension.TypeDescriptor()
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
		unknown = unknown[tagSize+valueSize:]
		field := desc.Fields().ByNumber(number)
		switch {
		case field == nil:
			c.finding(KindUnknownField, desc, joinPath(path, strconv.Itoa(int(number))), "", wireTypeName(wireType))
		case !acceptsWireType(field, wireType):
			c.finding(KindTypeMismatch, desc, joinPath(path, fieldName(field)), describeField(field), wireTypeName(wireType))
		default:
			c.finding(KindUnknownField, desc, joinPath(path, strconv.Itoa(int(number))), "", wireTypeName(wireType))
		}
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
	c.message(payload, value, path)
}

func (c *protoCheck) payloadType(typeURL string) (protoreflect.MessageType, error) {
	name := typeURL[strings.LastIndexByte(typeURL, '/')+1:]
	if found, err := protoregistry.GlobalTypes.FindMessageByName(protoreflect.FullName(c.typePrefix + name)); err == nil {
		return found, nil
	}
	return protoregistry.GlobalTypes.FindMessageByURL(typeURL)
}

func (c *protoCheck) field(holder protoreflect.MessageDescriptor, field protoreflect.FieldDescriptor,
	value protoreflect.Value, encoded [][]byte, path string,
) {
	switch {
	case field.IsMap():
		for _, entry := range encoded {
			c.mapEntry(holder, field, value.Map(), entry, path+mapMarker)
		}
	case field.IsList():
		list := value.List()
		for i := range list.Len() {
			var raw []byte
			if i < len(encoded) {
				raw = encoded[i]
			}
			c.element(holder, field, list.Get(i), raw, path+listMarker)
		}
	default:
		c.element(holder, field, value, bytes.Join(encoded, nil), path)
	}
}

func (c *protoCheck) element(holder protoreflect.MessageDescriptor, field protoreflect.FieldDescriptor,
	value protoreflect.Value, raw []byte, path string,
) {
	switch {
	case field.Message() != nil:
		c.message(value.Message(), raw, path)
	case field.Enum() != nil:
		c.enumValue(holder, field.Enum(), value.Enum(), path)
	}
}

// Go's map decoder skips an entry's key or value of a wire type its field does not accept, and any other field of
// the entry, without keeping them with the unknown fields, so each entry is checked as it is encoded.
func (c *protoCheck) mapEntry(holder protoreflect.MessageDescriptor, field protoreflect.FieldDescriptor,
	entries protoreflect.Map, entry []byte, path string,
) {
	declared := field.Message().Fields()
	for len(entry) > 0 {
		number, wireType, tagSize := protowire.ConsumeTag(entry)
		if tagSize < 0 {
			return
		}
		valueSize := protowire.ConsumeFieldValue(number, wireType, entry[tagSize:])
		if valueSize < 0 {
			return
		}
		value := entry[tagSize : tagSize+valueSize]
		entry = entry[tagSize+valueSize:]
		entryField := declared.ByNumber(number)
		switch {
		case entryField == nil:
			c.finding(KindUnknownField, holder, joinPath(path, strconv.Itoa(int(number))), "", wireTypeName(wireType))
		case !acceptsWireType(entryField, wireType):
			c.finding(KindTypeMismatch, holder, path, describeField(entryField), wireTypeName(wireType))
		case entryField.Number() == field.MapValue().Number():
			c.mapValue(holder, entryField, entries, value, path)
		}
	}
}

func (c *protoCheck) mapValue(holder protoreflect.MessageDescriptor, field protoreflect.FieldDescriptor,
	entries protoreflect.Map, value []byte, path string,
) {
	switch {
	case field.Message() != nil:
		raw, n := protowire.ConsumeBytes(value)
		if n < 0 {
			return
		}
		decoded := entries.NewValue().Message()
		_ = proto.Unmarshal(raw, decoded.Interface()) // the outer decode has already accepted these bytes
		c.message(decoded, raw, path)
	case field.Enum() != nil:
		number, n := protowire.ConsumeVarint(value)
		if n < 0 {
			return
		}
		c.enumValue(holder, field.Enum(), protoreflect.EnumNumber(int32(number)), path)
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
