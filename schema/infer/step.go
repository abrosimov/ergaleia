package infer

import (
	"fmt"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

const (
	anyTypeURLField protoreflect.Name = "type_url"
	anyValueField   protoreflect.Name = "value"
)

func (a *analysis) analyseStep(path, appVersion string, payload []byte, at *Location) {
	res := a.resolver.resolve(appVersion)
	if res.reason == "" && res.stepMessage == "" {
		res.reason = reasonNoStepMessage
	}
	var stepType protoreflect.MessageType
	if res.reason == "" {
		if stepType = a.stepType(res.stepMessage); stepType == nil {
			res.reason = reasonRevisionNotBuilt
		}
	}
	if res.reason != "" {
		a.unresolved(appVersion, res, at)
		return
	}
	step := stepType.New()
	if err := proto.Unmarshal(payload, step.Interface()); err != nil {
		a.findings.add(findingKey{
			kind:       KindUndecodable,
			appVersion: appVersion,
			revision:   res.revision,
			message:    res.stepMessage,
			detail:     err.Error(),
			file:       path,
		}, at, "")
		return
	}
	check := &stepCheck{
		analysis:   a,
		appVersion: appVersion,
		revision:   res.revision,
		typePrefix: revisionTypePrefix(a.harness.Name(), res.revision),
		at:         at,
	}
	check.message(step, "")
}

func (a *analysis) stepType(name string) protoreflect.MessageType {
	if found, ok := a.steps[name]; ok {
		return found
	}
	found, err := protoregistry.GlobalTypes.FindMessageByName(protoreflect.FullName(name))
	if err != nil {
		found = nil
	}
	a.steps[name] = found
	return found
}

type stepCheck struct {
	analysis   *analysis
	appVersion string
	revision   string
	typePrefix string
	at         *Location
	reported   map[findingKey]bool
}

func (c *stepCheck) message(m protoreflect.Message, path string) {
	c.unknownFields(m, path)
	if m.Descriptor().FullName() == anyMessage {
		c.anyPayload(m, path)
		return
	}
	m.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		c.field(field, value, joinPath(path, fieldName(field)))
		return true
	})
}

// Decoding keeps a declared field whose wire type its kind does not accept with the unknown fields.
func (c *stepCheck) unknownFields(m protoreflect.Message, path string) {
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
		if field := desc.Fields().ByNumber(number); field != nil && !acceptsWireType(field, wireType) {
			c.finding(KindTypeMismatch, desc, joinPath(path, fieldName(field)), describeField(field), wireTypeName(wireType))
			continue
		}
		c.finding(KindUnknownField, desc, joinPath(path, strconv.Itoa(int(number))), "", wireTypeName(wireType))
	}
}

func (c *stepCheck) anyPayload(m protoreflect.Message, path string) {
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

func (c *stepCheck) payloadType(typeURL string) (protoreflect.MessageType, error) {
	name := typeURL[strings.LastIndexByte(typeURL, '/')+1:]
	if found, err := protoregistry.GlobalTypes.FindMessageByName(protoreflect.FullName(c.typePrefix + name)); err == nil {
		return found, nil
	}
	return protoregistry.GlobalTypes.FindMessageByURL(typeURL)
}

func (c *stepCheck) field(field protoreflect.FieldDescriptor, value protoreflect.Value, path string) {
	switch {
	case field.IsMap():
		if field.MapValue().Message() == nil {
			return
		}
		value.Map().Range(func(_ protoreflect.MapKey, v protoreflect.Value) bool {
			c.message(v.Message(), path+mapMarker)
			return true
		})
	case field.Message() == nil:
		return
	case field.IsList():
		list := value.List()
		for i := range list.Len() {
			c.message(list.Get(i).Message(), path+listMarker)
		}
	default:
		c.message(value.Message(), path)
	}
}

func (c *stepCheck) finding(kind Kind, desc protoreflect.MessageDescriptor, keyPath, detail, observed string) {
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
