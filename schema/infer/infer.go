// Package infer compares the session logs a harness reads with the vendor schema published in the ergaleia-proto
// schema catalogue, and reports where they depart from it.
//
// Each record is matched to a schema revision through the catalogue entry for its application version, then
// checked against the message of that revision it belongs to: a JSON record by its keys and value types, a binary
// protobuf record, a step or a conversation's metadata, by the fields its encoding carries and the numbers of its
// enum fields, including those inside google.protobuf.Any payloads whose type is registered. The report aggregates
// the findings; [Kind.Drift] says which of them are drift.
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

// ErrVendorNotInCatalogue is wrapped by the error [Run] returns when the schema catalogue has no entry for the
// vendor its harness names.
var ErrVendorNotInCatalogue = errors.New("the schema catalogue has no entry")

// Options selects the logs [Run] reads and what its report holds.
type Options struct {
	// Paths are the logs to read. A path to a file is read as a log whatever its name; a path to a directory is
	// searched at any depth for the files the harness's IsLog accepts. A directory named through a symbolic link
	// is searched at its target. Within a directory, a log that is a symbolic link is read through it, and skipped
	// when its target does not exist. A log found in a directory is read at the path the search visited and named,
	// in the report, by the lexically cleaned join of the directory's path as given and the log's path below it;
	// after a ".." that follows a symbolic link, that name may point at another file or at none. A file reached more
	// than once, by name or through a directory, is read once, under the first name it was reached by. A path that
	// does not exist is an error.
	Paths []string
	// Draft adds to the report draft proto for the unknown record types and new keys of JSON records; binary
	// records add nothing to it.
	Draft bool
	// AssumeHarnessVersion, when set, is the version of every record, whatever the record or its harness says.
	AssumeHarnessVersion string
}

// Run reads the logs opts.Paths names with h and reports where their records depart from the schema.
//
// The vendor h.Name() names must have an entry in the ergaleia-proto schema catalogue, or Run returns an error
// wrapping [ErrVendorNotInCatalogue] before reading any log. The proto messages of that vendor's catalogue
// revisions must be linked into the binary, which h's package does by importing their Go packages; a record
// whose revision is not linked in is reported as a [KindUnresolvedVersion] whose detail says the revision is not
// built into this binary.
//
// A record that does not match the schema is a finding, never an error. Run returns an error, and no report, when
// the catalogue cannot be loaded, a path cannot be read or searched, h.ReadLog fails, or ctx is done while logs
// remain to be read.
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
		messageTypes:   map[string]protoreflect.MessageType{},
	}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("stopped before %s: %w", file.name, err)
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
	messageTypes   map[string]protoreflect.MessageType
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

func (a *analysis) scanFile(ctx context.Context, file logFile) error {
	versionOf := a.versions(file.path)
	return a.harness.ReadLog(ctx, file.path, func(record harness.Record) error {
		a.analyseRecord(file.name, versionOf, record)
		return nil
	})
}

func (a *analysis) analyseRecord(path string, versionOf func(harness.Record) string, logged harness.Record) {
	a.records++
	at := &Location{File: path, Line: logged.Line, Metadata: logged.Message == harness.MetadataMessage}
	switch {
	case logged.Err != nil:
		a.findings.add(findingKey{kind: KindUndecodable, detail: logged.Err.Error(), file: path}, at, "")
		return
	case logged.Proto != nil:
		a.analyseProto(path, versionOf(logged), logged, at)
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
