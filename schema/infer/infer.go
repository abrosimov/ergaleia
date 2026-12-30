package infer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"

	schemacataloguev1 "github.com/abrosimov/ergaleia-proto/ergaleia/schemacatalogue/v1"

	"github.com/abrosimov/ergaleia/harness"
)

const (
	noRecordType          = "(none)"
	assumedVersionKeyPath = "the assumed harness version"
)

var errNotJSON = errors.New("not valid JSON")

type Options struct {
	Paths []string
	Draft bool
	// AssumeHarnessVersion, when set, is the version of every record, whatever the record or its harness says.
	AssumeHarnessVersion string
}

func Run(ctx context.Context, h harness.Harness, opts Options) (*Report, error) {
	catalogue, err := schemacataloguev1.Load()
	if err != nil {
		return nil, fmt.Errorf("loading the schema catalogue: %w", err)
	}
	res, err := newResolver(catalogue, h.Name())
	if err != nil {
		return nil, err
	}
	files, err := collectFiles(opts.Paths, h.IsLog)
	if err != nil {
		return nil, err
	}
	a := &analysis{
		harness:        h,
		resolver:       res,
		draft:          opts.Draft,
		assumedVersion: opts.AssumeHarnessVersion,
		findings:       newAggregator(),
		revisions:      map[string]*revisionState{},
		steps:          map[string]protoreflect.MessageType{},
	}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("stopped before %s: %w", file, err)
		}
		if err := a.scanFile(ctx, file); err != nil {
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
	harness        harness.Harness
	resolver       *resolver
	draft          bool
	assumedVersion string
	findings       *aggregator
	revisions      map[string]*revisionState
	steps          map[string]protoreflect.MessageType
	records        int
}

func (a *analysis) revisionState(name string) *revisionState {
	if state, ok := a.revisions[name]; ok {
		return state
	}
	var state *revisionState
	if rev, ok := loadRevision(a.harness.Name(), name); ok {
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

func (a *analysis) scanFile(ctx context.Context, path string) error {
	versionOf := a.versions(path)
	return a.harness.ReadLog(ctx, path, func(record harness.Record) error {
		a.analyseRecord(path, versionOf, record)
		return nil
	})
}

func (a *analysis) analyseRecord(path string, versionOf func(harness.Record) string, logged harness.Record) {
	a.records++
	at := &Location{File: path, Line: logged.Line}
	switch {
	case logged.Err != nil:
		a.findings.add(findingKey{kind: KindUndecodable, detail: logged.Err.Error(), file: path}, at, "")
		return
	case logged.Proto != nil:
		a.analyseStep(path, versionOf(logged), logged.Proto, at)
		return
	}
	record, err := parseLine(logged.JSON)
	switch {
	case err != nil:
		a.findings.add(findingKey{kind: KindInvalidJSON, detail: recordError(err).Error(), file: path}, at, "")
		return
	case record.kind != jsonObject:
		a.findings.add(findingKey{kind: KindInvalidJSON, detail: "not a JSON object", file: path}, at, record.kind.String())
		return
	}
	appVersion := versionOf(logged)
	res := a.resolver.resolve(appVersion)
	var state *revisionState
	if res.reason == "" {
		if state = a.revisionState(res.revision); state == nil {
			res.reason = reasonRevisionNotBuilt
		}
	}
	if res.reason != "" {
		a.unresolved(appVersion, res, at)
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

func recordError(err error) error {
	if errors.Is(err, errTooDeep) {
		return errTooDeep
	}
	return errNotJSON
}

func (a *analysis) versions(path string) func(harness.Record) string {
	if a.assumedVersion != "" {
		return func(harness.Record) string { return a.assumedVersion }
	}
	return a.harness.Versions(path)
}

func (a *analysis) versionKey() string {
	if a.assumedVersion != "" {
		return assumedVersionKeyPath
	}
	return a.harness.VersionKey()
}

func (a *analysis) unresolved(appVersion string, res resolution, at *Location) {
	a.findings.add(findingKey{
		kind:       KindUnresolvedVersion,
		appVersion: appVersion,
		revision:   res.revision,
		keyPath:    a.versionKey(),
		detail:     res.reason,
	}, at, "")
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
		Vendor:   a.harness.Name(),
		Files:    files,
		Records:  a.records,
		Findings: a.findings.findingsFor(a.harness.Name()),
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
