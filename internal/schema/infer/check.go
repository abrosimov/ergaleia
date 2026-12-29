package infer

import (
	"math"
	"strconv"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
)

const (
	listMarker = "[]"
	mapMarker  = "{}"
)

const (
	valueMessage     protoreflect.FullName = "google.protobuf.Value"
	structMessage    protoreflect.FullName = "google.protobuf.Struct"
	listValueMessage protoreflect.FullName = "google.protobuf.ListValue"
	anyMessage       protoreflect.FullName = "google.protobuf.Any"
	nullValueEnum    protoreflect.FullName = "google.protobuf.NullValue"
)

var (
	stringEncodedMessages = map[protoreflect.FullName]bool{
		"google.protobuf.Timestamp": true,
		"google.protobuf.Duration":  true,
		"google.protobuf.FieldMask": true,
	}
	wrapperMessages = map[protoreflect.FullName]bool{
		"google.protobuf.DoubleValue": true,
		"google.protobuf.FloatValue":  true,
		"google.protobuf.Int64Value":  true,
		"google.protobuf.UInt64Value": true,
		"google.protobuf.Int32Value":  true,
		"google.protobuf.UInt32Value": true,
		"google.protobuf.BoolValue":   true,
		"google.protobuf.StringValue": true,
		"google.protobuf.BytesValue":  true,
	}
)

type recordCheck struct {
	analysis   *analysis
	state      *revisionState
	stats      *typeStats
	appVersion string
	record     *recordMessage
	at         *Location
}

func (c *recordCheck) finding(kind Kind, keyPath, detail string, observed jsonKind) {
	c.analysis.findings.add(findingKey{
		kind:       kind,
		appVersion: c.appVersion,
		revision:   c.state.rev.name,
		recordType: c.record.recordType,
		message:    string(c.record.desc.Name()),
		keyPath:    keyPath,
		detail:     detail,
	}, c.at, observed.String())
}

func (c *recordCheck) message(desc protoreflect.MessageDescriptor, object *node, path string) {
	fields := desc.Fields()
	for _, m := range object.members {
		keyPath := joinPath(path, m.key)
		field := fields.ByJSONName(m.key)
		if field == nil {
			c.finding(KindNewKey, keyPath, "", m.value.kind)
			c.state.observeNewKey(desc, m.key, m.value, c.analysis.draft)
			continue
		}
		c.stats.seen[keyPath] = true
		c.field(field, m.value, keyPath)
	}
}

func (c *recordCheck) field(field protoreflect.FieldDescriptor, value *node, path string) {
	switch {
	case value.kind == jsonNull:
		// protojson reads null as the field's default.
	case field.IsMap():
		if value.kind != jsonObject {
			c.finding(KindTypeMismatch, path, describeField(field), value.kind)
			return
		}
		for _, m := range value.members {
			c.singular(field.MapValue(), m.value, path+mapMarker)
		}
	case field.IsList():
		if value.kind != jsonArray {
			c.finding(KindTypeMismatch, path, describeField(field), value.kind)
			return
		}
		for _, elem := range value.elems {
			c.singular(field, elem, path+listMarker)
		}
	default:
		c.singular(field, value, path)
	}
}

func (c *recordCheck) singular(field protoreflect.FieldDescriptor, value *node, path string) {
	if kind := field.Kind(); kind == protoreflect.MessageKind || kind == protoreflect.GroupKind {
		c.messageValue(field.Message(), value, path)
		return
	}
	if !scalarAccepts(field, value) {
		c.finding(KindTypeMismatch, path, describeKind(field), value.kind)
	}
}

func (c *recordCheck) messageValue(desc protoreflect.MessageDescriptor, value *node, path string) {
	name := desc.FullName()
	var ok bool
	switch {
	case name == valueMessage:
		return
	case value.kind == jsonNull:
	case name == structMessage, name == anyMessage:
		ok = value.kind == jsonObject
	case name == listValueMessage:
		ok = value.kind == jsonArray
	case stringEncodedMessages[name]:
		ok = value.kind == jsonString
	case wrapperMessages[name]:
		c.singular(desc.Fields().ByNumber(1), value, path)
		return
	case value.kind == jsonObject:
		c.message(desc, value, path)
		return
	}
	if !ok {
		c.finding(KindTypeMismatch, path, string(desc.Name()), value.kind)
	}
}

func scalarAccepts(field protoreflect.FieldDescriptor, value *node) bool {
	if value.kind == jsonNull {
		return field.Kind() == protoreflect.EnumKind && field.Enum().FullName() == nullValueEnum
	}
	switch field.Kind() {
	case protoreflect.BoolKind:
		return value.kind == jsonBool
	case protoreflect.StringKind, protoreflect.BytesKind:
		return value.kind == jsonString
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		return isInteger(value, 32, true)
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return isInteger(value, 64, true)
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		return isInteger(value, 32, false)
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return isInteger(value, 64, false)
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		return isFloat(value)
	case protoreflect.EnumKind:
		return value.kind == jsonString || isInteger(value, 32, true)
	default:
		return false
	}
}

// isInteger accepts what protojson accepts for an integer field: a JSON number or a string holding one, whose value is
// integral and fits the field.
func isInteger(value *node, bits int, signed bool) bool {
	if value.kind != jsonNumber && value.kind != jsonString {
		return false
	}
	text := value.text
	if value.kind == jsonString && strings.TrimSpace(text) != text {
		return false
	}
	if signed {
		if _, err := strconv.ParseInt(text, 10, bits); err == nil {
			return true
		}
	} else if _, err := strconv.ParseUint(text, 10, bits); err == nil {
		return true
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) || f != math.Trunc(f) {
		return false
	}
	limit := math.Ldexp(1, bits)
	if signed {
		return f >= -limit/2 && f < limit/2
	}
	return f >= 0 && f < limit
}

func isFloat(value *node) bool {
	switch value.kind {
	case jsonNumber:
		return true
	case jsonString:
		switch value.text {
		case "NaN", "Infinity", "-Infinity":
			return true
		}
		f, err := strconv.ParseFloat(value.text, 64)
		return err == nil && !math.IsInf(f, 0) && !math.IsNaN(f)
	default:
		return false
	}
}

func describeField(field protoreflect.FieldDescriptor) string {
	switch {
	case field.IsMap():
		return "map<" + describeKind(field.MapKey()) + ", " + describeKind(field.MapValue()) + ">"
	case field.IsList():
		return "repeated " + describeKind(field)
	default:
		return describeKind(field)
	}
}

func describeKind(field protoreflect.FieldDescriptor) string {
	switch field.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return string(field.Message().Name())
	case protoreflect.EnumKind:
		return string(field.Enum().Name())
	default:
		return field.Kind().String()
	}
}

func isOpenMessage(desc protoreflect.MessageDescriptor) bool {
	return desc.FullName().Parent() == "google.protobuf"
}

func joinPath(prefix, key string) string {
	if prefix == "" {
		return key
	}
	return prefix + "." + key
}

// unseenFields lists the fields of desc no record carried, descending only into message fields that were seen.
func unseenFields(desc protoreflect.MessageDescriptor, prefix string, seen map[string]bool, out []string) []string {
	fields := desc.Fields()
	for i := range fields.Len() {
		field := fields.Get(i)
		path := joinPath(prefix, field.JSONName())
		if !seen[path] {
			out = append(out, path)
			continue
		}
		nested, marker := nestedMessage(field)
		if nested != nil {
			out = unseenFields(nested, path+marker, seen, out)
		}
	}
	return out
}

func nestedMessage(field protoreflect.FieldDescriptor) (protoreflect.MessageDescriptor, string) {
	target, marker := field, ""
	switch {
	case field.IsMap():
		target, marker = field.MapValue(), mapMarker
	case field.IsList():
		marker = listMarker
	}
	if target.Message() == nil || isOpenMessage(target.Message()) {
		return nil, ""
	}
	return target.Message(), marker
}
