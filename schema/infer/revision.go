package infer

import (
	"cmp"
	"slices"
	"strings"
	"unicode"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	logformatv1 "github.com/abrosimov/ergaleia-proto/ergaleia/logformat/v1"
)

const vendorPackagePrefix = "ergaleia.third_party."

// A binary vendor's catalogue registers its messages under "<vendor>.<revision>." in front of the name the vendor's own
// binary writes in a type_url.
func revisionTypePrefix(vendor, revision string) string {
	return vendor + "." + revision + "."
}

type discriminator struct {
	keyPath string
	keys    []string
	value   string
}

type recordMessage struct {
	desc           protoreflect.MessageDescriptor
	discriminators []discriminator
	recordType     string
}

type revision struct {
	name     string
	pkg      protoreflect.FullName
	records  []*recordMessage
	keyPaths []string
	// nameSuffix is the trailing word every record message name shares; drafts reuse it.
	nameSuffix string
}

func loadRevision(vendor, name string) (*revision, bool) {
	rev := &revision{name: name, pkg: protoreflect.FullName(vendorPackagePrefix + vendor + "." + name)}
	protoregistry.GlobalFiles.RangeFilesByPackage(rev.pkg, func(file protoreflect.FileDescriptor) bool {
		rev.collect(file.Messages())
		return true
	})
	if len(rev.records) == 0 {
		return nil, false
	}
	rev.keyPaths = rankKeyPaths(rev.records)
	for _, record := range rev.records {
		slices.SortFunc(record.discriminators, func(a, b discriminator) int {
			return cmp.Compare(slices.Index(rev.keyPaths, a.keyPath), slices.Index(rev.keyPaths, b.keyPath))
		})
		record.recordType = recordTypeName(record.discriminators)
	}
	rev.nameSuffix = commonNameSuffix(rev.records)
	return rev, true
}

func (r *revision) collect(messages protoreflect.MessageDescriptors) {
	for i := range messages.Len() {
		desc := messages.Get(i)
		selector, ok := proto.GetExtension(desc.Options(), logformatv1.E_Record).(*logformatv1.RecordSelector)
		if ok && len(selector.GetDiscriminators()) > 0 {
			record := &recordMessage{desc: desc}
			for _, d := range selector.GetDiscriminators() {
				record.discriminators = append(record.discriminators, discriminator{
					keyPath: d.GetKeyPath(),
					keys:    strings.Split(d.GetKeyPath(), "."),
					value:   d.GetValue(),
				})
			}
			r.records = append(r.records, record)
		}
		r.collect(desc.Messages())
	}
}

// rankKeyPaths orders the key paths by how many record messages use them, so a type key comes before the subtype keys under it.
func rankKeyPaths(records []*recordMessage) []string {
	uses := map[string]int{}
	for _, record := range records {
		for _, d := range record.discriminators {
			uses[d.keyPath]++
		}
	}
	paths := make([]string, 0, len(uses))
	for path := range uses {
		paths = append(paths, path)
	}
	slices.SortFunc(paths, func(a, b string) int {
		return cmp.Or(cmp.Compare(uses[b], uses[a]), strings.Compare(a, b))
	})
	return paths
}

func recordTypeName(discriminators []discriminator) string {
	parts := make([]string, 0, len(discriminators))
	for _, d := range discriminators {
		parts = append(parts, d.keyPath+"="+d.value)
	}
	return strings.Join(parts, ",")
}

func commonNameSuffix(records []*recordMessage) string {
	suffix := lastWord(string(records[0].desc.Name()))
	for _, record := range records[1:] {
		if lastWord(string(record.desc.Name())) != suffix {
			return ""
		}
	}
	return suffix
}

func lastWord(name string) string {
	runes := []rune(name)
	for i := len(runes) - 1; i > 0; i-- {
		if unicode.IsUpper(runes[i]) {
			return string(runes[i:])
		}
	}
	return name
}

func (r *revision) match(record *node) *recordMessage {
	var best *recordMessage
	for _, candidate := range r.records {
		if matches(record, candidate.discriminators) && (best == nil || len(candidate.discriminators) > len(best.discriminators)) {
			best = candidate
		}
	}
	return best
}

func matches(record *node, discriminators []discriminator) bool {
	for _, d := range discriminators {
		value, ok := record.stringAt(d.keys)
		if !ok || value != d.value {
			return false
		}
	}
	return true
}

// unknownDiscriminators names a record no message matches by the values at the key paths that select among the messages
// agreeing with the values already taken, so a new top-level type is not split by the subtypes of other types. It stops
// at the first such key path without a value, so a record without a type is not named after its subtype.
func (r *revision) unknownDiscriminators(record *node) []discriminator {
	var taken []discriminator
	for _, keyPath := range r.keyPaths {
		if !r.selectsAmong(taken, keyPath) {
			continue
		}
		keys := strings.Split(keyPath, ".")
		value, ok := record.stringAt(keys)
		if !ok {
			break
		}
		taken = append(taken, discriminator{keyPath: keyPath, keys: keys, value: value})
	}
	return taken
}

func (r *revision) selectsAmong(taken []discriminator, keyPath string) bool {
	for _, record := range r.records {
		if discriminatorAt(record.discriminators, keyPath) == nil {
			continue
		}
		consistent := true
		for _, t := range taken {
			if d := discriminatorAt(record.discriminators, t.keyPath); d != nil && d.value != t.value {
				consistent = false
				break
			}
		}
		if consistent {
			return true
		}
	}
	return false
}

func discriminatorAt(discriminators []discriminator, keyPath string) *discriminator {
	for i := range discriminators {
		if discriminators[i].keyPath == keyPath {
			return &discriminators[i]
		}
	}
	return nil
}

func (r *revision) hasMessage(name string) bool {
	_, err := protoregistry.GlobalFiles.FindDescriptorByName(r.pkg.Append(protoreflect.Name(name)))
	return err == nil
}
