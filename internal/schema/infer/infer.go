package infer

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"

	schemacataloguev1 "github.com/abrosimov/ergaleia-proto/ergaleia/schemacatalogue/v1"
)

const noRecordType = "(none)"

type Options struct {
	Vendor string
	Paths  []string
	Draft  bool
}

func Run(ctx context.Context, opts Options) (*Report, error) {
	h, err := harnessFor(opts.Vendor)
	if err != nil {
		return nil, err
	}
	catalogue, err := schemacataloguev1.Load()
	if err != nil {
		return nil, fmt.Errorf("loading the schema catalogue: %w", err)
	}
	res, err := newResolver(catalogue, h.name())
	if err != nil {
		return nil, err
	}
	files, err := collectFiles(opts.Paths, h.isLog)
	if err != nil {
		return nil, err
	}
	a := &analysis{
		harness:   h,
		resolver:  res,
		draft:     opts.Draft,
		findings:  newAggregator(),
		revisions: map[string]*revisionState{},
	}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("stopped before %s: %w", file, err)
		}
		if err := a.scanFile(file); err != nil {
			return nil, err
		}
	}
	return a.report(len(files)), nil
}

type typeStats struct {
	records int
	seen    map[string]bool
}

type unknownType struct {
	discriminators []discriminator
	count          int
	first          *Location
	shape          *shape
}

type newKeyID struct {
	message protoreflect.MessageDescriptor
	key     string
}

type revisionState struct {
	rev     *revision
	types   map[*recordMessage]*typeStats
	unknown map[string]*unknownType
	newKeys map[newKeyID]*shape
}

func (s *revisionState) observeNewKey(desc protoreflect.MessageDescriptor, key string, value *node, draft bool) {
	if !draft {
		return
	}
	id := newKeyID{message: desc, key: key}
	sh, ok := s.newKeys[id]
	if !ok {
		sh = &shape{}
		s.newKeys[id] = sh
	}
	sh.add(value)
}

type analysis struct {
	harness   harness
	resolver  *resolver
	draft     bool
	findings  *aggregator
	revisions map[string]*revisionState
	records   int
}

func (a *analysis) revisionState(name string) *revisionState {
	if state, ok := a.revisions[name]; ok {
		return state
	}
	var state *revisionState
	if rev, ok := loadRevision(a.harness.name(), name); ok {
		state = &revisionState{
			rev:     rev,
			types:   map[*recordMessage]*typeStats{},
			unknown: map[string]*unknownType{},
			newKeys: map[newKeyID]*shape{},
		}
	}
	a.revisions[name] = state
	return state
}

func (a *analysis) scanFile(path string) error {
	versionOf := a.harness.versionsIn(path)
	return a.harness.readLog(path, func(record logRecord) {
		a.analyseRecord(path, versionOf, record)
	})
}

func (a *analysis) analyseRecord(path string, versionOf func(record *node) string, logged logRecord) {
	a.records++
	at := &Location{File: path, Line: logged.line}
	record := logged.value
	switch {
	case logged.err != nil:
		a.findings.add(findingKey{kind: KindInvalidJSON, detail: logged.err.Error(), file: path}, at, "")
		return
	case record.kind != jsonObject:
		a.findings.add(findingKey{kind: KindInvalidJSON, detail: "not a JSON object", file: path}, at, record.kind.String())
		return
	}
	appVersion := versionOf(record)
	res := a.resolver.resolve(appVersion)
	var state *revisionState
	if res.reason == "" {
		if state = a.revisionState(res.revision); state == nil {
			res.reason = reasonRevisionNotBuilt
		}
	}
	if res.reason != "" {
		a.findings.add(findingKey{
			kind:       KindUnresolvedVersion,
			appVersion: appVersion,
			revision:   res.revision,
			keyPath:    a.harness.versionKey(),
			detail:     res.reason,
		}, at, "")
		return
	}
	message := state.rev.match(record)
	if message == nil {
		a.unknownRecord(state, appVersion, record, at)
		return
	}
	stats, ok := state.types[message]
	if !ok {
		stats = &typeStats{seen: map[string]bool{}}
		state.types[message] = stats
	}
	stats.records++
	check := &recordCheck{analysis: a, state: state, stats: stats, appVersion: appVersion, record: message, at: at}
	check.message(message.desc, record, "")
}

func (a *analysis) unknownRecord(state *revisionState, appVersion string, record *node, at *Location) {
	discriminators := state.rev.unknownDiscriminators(record)
	recordType := recordTypeName(discriminators)
	if recordType == "" {
		recordType = noRecordType
	}
	a.findings.add(findingKey{
		kind:       KindUnknownRecordType,
		appVersion: appVersion,
		revision:   state.rev.name,
		recordType: recordType,
	}, at, "")
	unknown, ok := state.unknown[recordType]
	if !ok {
		unknown = &unknownType{discriminators: discriminators, first: at, shape: &shape{}}
		state.unknown[recordType] = unknown
	}
	unknown.count++
	if a.draft {
		unknown.shape.addRecord(record)
	}
}

func (a *analysis) report(files int) *Report {
	for _, name := range a.revisionNames() {
		state := a.revisions[name]
		for _, message := range state.rev.records {
			stats, ok := state.types[message]
			key := findingKey{revision: name, recordType: message.recordType, message: string(message.desc.Name())}
			if !ok {
				key.kind = KindRecordTypeNeverSeen
				a.findings.put(key, 0)
				continue
			}
			key.kind = KindFieldNeverSeen
			for _, path := range unseenFields(message.desc, "", stats.seen, nil) {
				key.keyPath = path
				a.findings.put(key, stats.records)
			}
		}
	}
	report := &Report{
		Vendor:   a.harness.name(),
		Files:    files,
		Records:  a.records,
		Findings: a.findings.findingsFor(a.harness.name()),
	}
	if a.draft {
		var b strings.Builder
		for _, name := range a.revisionNames() {
			writeDrafts(&b, a.revisions[name])
		}
		report.Draft = b.String()
	}
	return report
}

func (a *analysis) revisionNames() []string {
	names := make([]string, 0, len(a.revisions))
	for name, state := range a.revisions {
		if state != nil {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}
