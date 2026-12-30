package infer

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"google.golang.org/protobuf/reflect/protoreflect"
)

const (
	protoValue     = "google.protobuf.Value"
	protoStruct    = "google.protobuf.Struct"
	protoListValue = "google.protobuf.ListValue"
	// Below the top level, an object with more keys, or with a key that is not a name, is taken for a map and
	// drafted as a Struct; at the top level such keys are skipped.
	maxDraftFields = 256
	// A key with this many digits is taken for an id, such as a tool-use id, not a name.
	idDigits     = 4
	recordOption = "ergaleia.logformat.v1.record"
)

var nameKey *regexp.Regexp

func init() {
	nameKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)
}

func isFieldKey(key string) bool {
	digits := 0
	for _, r := range key {
		if unicode.IsDigit(r) {
			digits++
		}
	}
	return nameKey.MatchString(key) && digits < idDigits
}

type shape struct {
	kinds      uint8
	fractional bool
	open       bool
	fields     map[string]*shape
	elem       *shape
	skipped    map[string]string
}

func kindBit(k jsonKind) uint8 {
	return 1 << k
}

func (s *shape) add(n *node) {
	s.kinds |= kindBit(n.kind)
	switch n.kind {
	case jsonNumber:
		if !isIntegerLiteral(n.text) {
			s.fractional = true
		}
	case jsonObject:
		s.addMembers(n.members)
	case jsonArray:
		if s.elem == nil {
			s.elem = &shape{}
		}
		for _, elem := range n.elems {
			s.elem.add(elem)
		}
	}
}

func (s *shape) addMembers(members []member) {
	if s.open {
		return
	}
	for _, m := range members {
		if reason := s.addMember(m); reason != "" {
			s.open, s.fields = true, nil
			return
		}
	}
}

func (s *shape) addRecord(record *node) {
	s.kinds |= kindBit(record.kind)
	for _, m := range record.members {
		reason := s.addMember(m)
		if reason == "" {
			continue
		}
		if s.skipped == nil {
			s.skipped = map[string]string{}
		}
		s.skipped[m.key] = reason
	}
}

// addMember returns why the key cannot become a field, or "" once its value is added.
func (s *shape) addMember(m member) string {
	field, ok := s.fields[m.key]
	if !ok {
		switch {
		case !isFieldKey(m.key):
			return "is not a field name"
		case len(s.fields) >= maxDraftFields:
			return fmt.Sprintf("is past the limit of %d fields", maxDraftFields)
		}
		if s.fields == nil {
			s.fields = map[string]*shape{}
		}
		field = &shape{}
		s.fields[m.key] = field
	}
	field.add(m.value)
	return ""
}

type protoType struct {
	name     string
	repeated bool
	message  *shape
}

func (s *shape) protoType() protoType {
	switch s.kinds &^ kindBit(jsonNull) {
	case kindBit(jsonBool):
		return protoType{name: "bool"}
	case kindBit(jsonString):
		return protoType{name: "string"}
	case kindBit(jsonNumber):
		if s.fractional {
			return protoType{name: "double"}
		}
		return protoType{name: "int64"}
	case kindBit(jsonObject):
		if s.open || len(s.fields) == 0 {
			return protoType{name: protoStruct}
		}
		return protoType{message: s}
	case kindBit(jsonArray):
		if s.elem == nil || s.elem.kinds == 0 || s.elem.kinds&kindBit(jsonNull) != 0 {
			return protoType{name: protoListValue}
		}
		elem := s.elem.protoType()
		if elem.repeated || elem.name == protoValue {
			return protoType{name: protoListValue}
		}
		elem.repeated = true
		return elem
	default:
		return protoType{name: protoValue}
	}
}

type pendingMessage struct {
	name  string
	shape *shape
}

type drafter struct {
	rev     *revision
	out     *strings.Builder
	used    map[string]bool
	pending []pendingMessage
}

func writeDrafts(out *strings.Builder, state *revisionState) {
	d := &drafter{rev: state.rev, out: out, used: map[string]bool{}}
	for _, recordType := range slices.Sorted(maps.Keys(state.unknown)) {
		d.unknownType(recordType, state.unknown[recordType])
	}
	byMessage := map[protoreflect.MessageDescriptor][]string{}
	for id := range state.newKeys {
		byMessage[id.message] = append(byMessage[id.message], id.key)
	}
	messages := slices.SortedFunc(maps.Keys(byMessage), func(a, b protoreflect.MessageDescriptor) int {
		return strings.Compare(string(a.FullName()), string(b.FullName()))
	})
	for _, desc := range messages {
		keys := byMessage[desc]
		slices.Sort(keys)
		d.newKeys(desc, keys, state.newKeys)
	}
}

func (d *drafter) unknownType(recordType string, unknown *unknownType) {
	fmt.Fprintf(d.out, "// %s: unknown record type %s, %d records, first at %s\n",
		d.rev.pkg, recordType, unknown.count, unknown.first)
	if len(unknown.discriminators) == 0 {
		d.out.WriteString("// not drafted: the records hold no value at any discriminator key path\n\n")
		return
	}
	last := unknown.discriminators[len(unknown.discriminators)-1]
	name := d.unique(camelCase(last.value) + d.rev.nameSuffix)
	fmt.Fprintf(d.out, "message %s {\n  option (%s) = {\n", name, recordOption)
	if len(unknown.discriminators) == 1 {
		fmt.Fprintf(d.out, "    discriminators: [{key_path: %q, value: %q}]\n", last.keyPath, last.value)
	} else {
		d.out.WriteString("    discriminators: [\n")
		for i, disc := range unknown.discriminators {
			separator := ","
			if i == len(unknown.discriminators)-1 {
				separator = ""
			}
			fmt.Fprintf(d.out, "      {key_path: %q, value: %q}%s\n", disc.keyPath, disc.value, separator)
		}
		d.out.WriteString("    ]\n")
	}
	d.out.WriteString("  };\n\n")
	for _, key := range slices.Sorted(maps.Keys(unknown.shape.skipped)) {
		fmt.Fprintf(d.out, "  // not drafted: key %q %s\n", key, unknown.shape.skipped[key])
	}
	d.fields(name, unknown.shape, nil, 1)
	d.out.WriteString("}\n\n")
	d.flushPending()
}

func (d *drafter) newKeys(desc protoreflect.MessageDescriptor, keys []string, shapes map[newKeyID]*shape) {
	fmt.Fprintf(d.out, "// %s: new keys, fields to append\n", desc.FullName())
	appended := &shape{kinds: kindBit(jsonObject), fields: map[string]*shape{}}
	for _, key := range keys {
		appended.fields[key] = shapes[newKeyID{message: desc, key: key}]
	}
	d.fields(string(desc.Name()), appended, desc, highestFieldNumber(desc)+1)
	d.out.WriteString("\n")
	d.flushPending()
}

func (d *drafter) fields(parent string, s *shape, existing protoreflect.MessageDescriptor, number int) {
	names := map[string]bool{}
	for _, key := range slices.Sorted(maps.Keys(s.fields)) {
		t := s.fields[key].protoType()
		if t.message != nil {
			t.name = d.unique(parent + camelCase(key))
			d.pending = append(d.pending, pendingMessage{name: t.name, shape: t.message})
		}
		label := ""
		if t.repeated {
			label = "repeated "
		}
		fmt.Fprintf(d.out, "  %s%s %s = %d [json_name = %q];\n",
			label, t.name, uniqueFieldName(snakeCase(key), names, existing), number, key)
		number++
	}
}

func (d *drafter) flushPending() {
	for len(d.pending) > 0 {
		next := d.pending[0]
		d.pending = d.pending[1:]
		fmt.Fprintf(d.out, "message %s {\n", next.name)
		d.fields(next.name, next.shape, nil, 1)
		d.out.WriteString("}\n\n")
	}
}

func (d *drafter) unique(name string) string {
	candidate := name
	for n := 2; d.used[candidate] || d.rev.hasMessage(candidate); n++ {
		candidate = name + strconv.Itoa(n)
	}
	d.used[candidate] = true
	return candidate
}

func uniqueFieldName(name string, used map[string]bool, existing protoreflect.MessageDescriptor) string {
	taken := func(n string) bool {
		return used[n] || (existing != nil && existing.Fields().ByName(protoreflect.Name(n)) != nil)
	}
	candidate := name
	for n := 2; taken(candidate); n++ {
		candidate = name + "_" + strconv.Itoa(n)
	}
	used[candidate] = true
	return candidate
}

func highestFieldNumber(desc protoreflect.MessageDescriptor) int {
	highest := 0
	fields := desc.Fields()
	for i := range fields.Len() {
		highest = max(highest, int(fields.Get(i).Number()))
	}
	reserved := desc.ReservedRanges()
	for i := range reserved.Len() {
		highest = max(highest, int(reserved.Get(i)[1])-1)
	}
	return highest
}

func snakeCase(key string) string {
	runes := []rune(key)
	var b strings.Builder
	for i, r := range runes {
		switch {
		case unicode.IsUpper(r):
			lowerBefore := i > 0 && (unicode.IsLower(runes[i-1]) || unicode.IsDigit(runes[i-1]))
			acronymEnd := i > 0 && unicode.IsUpper(runes[i-1]) && i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if lowerBefore || acronymEnd {
				b.WriteRune('_')
			}
			b.WriteRune(unicode.ToLower(r))
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	name := strings.Trim(collapseUnderscores(b.String()), "_")
	if name == "" || unicode.IsDigit([]rune(name)[0]) {
		name = "field_" + name
	}
	return name
}

func collapseUnderscores(s string) string {
	for strings.Contains(s, "__") {
		s = strings.ReplaceAll(s, "__", "_")
	}
	return s
}

func camelCase(value string) string {
	var b strings.Builder
	upperNext := true
	for _, r := range value {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if upperNext {
				r = unicode.ToUpper(r)
			}
			b.WriteRune(r)
			upperNext = false
		default:
			upperNext = true
		}
	}
	name := b.String()
	if name == "" || unicode.IsDigit([]rune(name)[0]) {
		name = "X" + name
	}
	return name
}
