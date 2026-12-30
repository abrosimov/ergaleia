package infer

import (
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
)

const (
	listMarker = "[]"
	mapMarker  = "{}"
	// The decimal digits of the largest uint64.
	maxIntegerDigits = 20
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
	reported   map[findingKey]bool
}

func (c *recordCheck) finding(kind Kind, keyPath, detail string, observed jsonKind) {
	key := findingKey{
		kind:       kind,
		appVersion: c.appVersion,
		revision:   c.state.rev.name,
		recordType: c.record.recordType,
		message:    string(c.record.desc.Name()),
		keyPath:    keyPath,
		detail:     detail,
	}
	if c.reported[key] {
		c.analysis.findings.observe(key, observed.String())
		return
	}
	if c.reported == nil {
		c.reported = map[findingKey]bool{}
	}
	c.reported[key] = true
	c.analysis.findings.add(key, c.at, observed.String())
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
		// Only a list element or a map value reaches here as null, and protojson refuses it.
		ok = false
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
	case protoreflect.StringKind:
		return value.kind == jsonString
	case protoreflect.BytesKind:
		return isBase64(value)
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		return isInteger(value, 32, true)
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return isInteger(value, 64, true)
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		return isInteger(value, 32, false)
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return isInteger(value, 64, false)
	case protoreflect.FloatKind:
		return isFloat(value, 32)
	case protoreflect.DoubleKind:
		return isFloat(value, 64)
	case protoreflect.EnumKind:
		if value.kind == jsonString {
			return field.Enum().Values().ByName(protoreflect.Name(value.text)) != nil
		}
		return value.kind == jsonNumber && isInteger(value, 32, true)
	default:
		return false
	}
}

func isInteger(value *node, bits int, signed bool) bool {
	literal, ok := numberLiteral(value)
	if !ok {
		return false
	}
	digits, ok := integerDigits(literal)
	if !ok {
		return false
	}
	var err error
	if signed {
		_, err = strconv.ParseInt(digits, 10, bits)
	} else {
		_, err = strconv.ParseUint(digits, 10, bits)
	}
	return err == nil
}

func isFloat(value *node, bits int) bool {
	if value.kind == jsonString {
		switch value.text {
		case "NaN", "Infinity", "-Infinity":
			return true
		}
	}
	literal, ok := numberLiteral(value)
	if !ok {
		return false
	}
	_, err := strconv.ParseFloat(literal, bits)
	return err == nil
}

func isBase64(value *node) bool {
	if value.kind != jsonString {
		return false
	}
	enc := base64.StdEncoding
	if strings.ContainsAny(value.text, "-_") {
		enc = base64.URLEncoding
	}
	if len(value.text)%4 != 0 {
		enc = enc.WithPadding(base64.NoPadding)
	}
	_, err := enc.DecodeString(value.text)
	return err == nil
}

// numberLiteral returns a JSON number, or a string that holds exactly one JSON number literal, as protojson reads both.
func numberLiteral(value *node) (string, bool) {
	switch value.kind {
	case jsonNumber:
		return value.text, true
	case jsonString:
		s := value.text
		isNumber := s != "" && (s[0] == '-' || '0' <= s[0] && s[0] <= '9') && strings.TrimSpace(s) == s && json.Valid([]byte(s))
		return s, isNumber
	default:
		return "", false
	}
}

// integerDigits rewrites a JSON number literal as plain decimal digits by protojson's rules, which also refuse a
// literal that would need more than maxIntegerDigits digits or an exponent beyond int32.
func integerDigits(literal string) (string, bool) {
	unsigned, negative := strings.CutPrefix(literal, "-")
	var exponentText string
	if i := strings.IndexAny(unsigned, "eE"); i >= 0 {
		unsigned, exponentText = unsigned[:i], unsigned[i+1:]
	}
	whole, fraction, _ := strings.Cut(unsigned, ".")
	whole = strings.TrimPrefix(whole, "0")
	fraction = strings.TrimRight(fraction, "0")
	if whole == "" && fraction == "" {
		return "0", true
	}
	exponent := 0
	if exponentText != "" {
		e, err := strconv.ParseInt(exponentText, 10, 32)
		if err != nil {
			return "", false
		}
		exponent = int(e)
	}
	var digits string
	if exponent >= 0 {
		if len(fraction) > exponent || len(whole)+exponent > maxIntegerDigits {
			return "", false
		}
		digits = whole + fraction + strings.Repeat("0", exponent-len(fraction))
	} else {
		point := len(whole) + exponent
		if fraction != "" || point < 0 || strings.Trim(whole[point:], "0") != "" {
			return "", false
		}
		digits = whole[:point]
	}
	if negative {
		return "-" + digits, true
	}
	return digits, true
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
