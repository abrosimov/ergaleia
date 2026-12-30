package infer

import (
	"strconv"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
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
	check := &stepCheck{analysis: a, appVersion: appVersion, revision: res.revision, at: at}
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
	at         *Location
	reported   map[findingKey]bool
}

func (c *stepCheck) message(m protoreflect.Message, path string) {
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
		c.unknownField(m.Descriptor(), joinPath(path, strconv.Itoa(int(number))), wireTypeName(wireType))
	}
	m.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		c.field(field, value, joinPath(path, fieldName(field)))
		return true
	})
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

func (c *stepCheck) unknownField(desc protoreflect.MessageDescriptor, keyPath, wireType string) {
	key := findingKey{
		kind:       KindUnknownField,
		appVersion: c.appVersion,
		revision:   c.revision,
		message:    string(desc.FullName()),
		keyPath:    keyPath,
	}
	if c.reported[key] {
		c.analysis.findings.observe(key, wireType)
		return
	}
	if c.reported == nil {
		c.reported = map[findingKey]bool{}
	}
	c.reported[key] = true
	c.analysis.findings.add(key, c.at, wireType)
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
