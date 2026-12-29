package infer

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"

	schemacataloguev1 "github.com/abrosimov/ergaleia-proto/ergaleia/schemacatalogue/v1"
	_ "github.com/abrosimov/ergaleia-proto/ergaleia/third_party/claude/v1"
	_ "github.com/abrosimov/ergaleia-proto/ergaleia/third_party/codex/v1"
)

const (
	readBufferSize = 1 << 20
	noRecordType   = "(none)"
)

type vendorSpec struct {
	name        string
	versionPath []string
	logFile     *regexp.Regexp
}

var vendors []vendorSpec

func init() {
	vendors = []vendorSpec{
		{
			name:        "claude",
			versionPath: []string{"version"},
			logFile:     regexp.MustCompile(`^([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|agent-.+)\.jsonl$`),
		},
		{
			name:        "codex",
			versionPath: []string{"payload", "cli_version"},
			logFile:     regexp.MustCompile(`^rollout-.+\.jsonl$`),
		},
	}
}

var ErrUnknownVendor = errors.New("unknown vendor")

func Vendors() []string {
	names := make([]string, 0, len(vendors))
	for _, v := range vendors {
		names = append(names, v.name)
	}
	return names
}

type Options struct {
	Vendor string
	Paths  []string
	Draft  bool
}

func Run(ctx context.Context, opts Options) (*Report, error) {
	index := slices.IndexFunc(vendors, func(v vendorSpec) bool { return v.name == opts.Vendor })
	if index < 0 {
		return nil, fmt.Errorf("%w %q", ErrUnknownVendor, opts.Vendor)
	}
	catalogue, err := schemacataloguev1.Load()
	if err != nil {
		return nil, fmt.Errorf("loading the schema catalogue: %w", err)
	}
	res, err := newResolver(catalogue, opts.Vendor)
	if err != nil {
		return nil, err
	}
	files, err := collectFiles(opts.Paths, vendors[index].logFile)
	if err != nil {
		return nil, err
	}
	a := &analysis{
		vendor:    vendors[index],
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

func collectFiles(paths []string, logFile *regexp.Regexp) ([]string, error) {
	set := &fileSet{seen: map[string]bool{}}
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("reading the logs: %w", err)
		}
		if !info.IsDir() {
			if err := set.add(path); err != nil {
				return nil, fmt.Errorf("reading the logs: %w", err)
			}
			continue
		}
		if err := set.walk(path, logFile); err != nil {
			return nil, fmt.Errorf("walking the logs: %w", err)
		}
	}
	return set.files, nil
}

type fileSet struct {
	files []string
	seen  map[string]bool
}

func (s *fileSet) add(path string) error {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("resolving %s: %w", path, err)
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return fmt.Errorf("resolving %s: %w", path, err)
	}
	if !s.seen[resolved] {
		s.seen[resolved] = true
		s.files = append(s.files, path)
	}
	return nil
}

// WalkDir does not descend into a root that is a link, so the walk starts at its target and names logs under dir.
func (s *fileSet) walk(dir string, logFile *regexp.Regexp) error {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return fmt.Errorf("resolving %s: %w", dir, err)
	}
	return filepath.WalkDir(root, func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !logFile.MatchString(entry.Name()) {
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			_, statErr := os.Stat(p)
			switch {
			case errors.Is(statErr, fs.ErrNotExist):
				return nil
			case statErr != nil:
				return statErr
			}
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return fmt.Errorf("naming %s under %s: %w", p, dir, err)
		}
		return s.add(filepath.Join(dir, rel))
	})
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
	vendor    vendorSpec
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
	if rev, ok := loadRevision(a.vendor.name, name); ok {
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

type fileScan struct {
	path        string
	lastVersion string
	looked      bool
}

func (a *analysis) scanFile(path string) error {
	scan := &fileScan{path: path}
	return eachLine(path, func(number int, line []byte) bool {
		a.analyseLine(scan, number, line)
		return true
	})
}

func eachLine(path string, visit func(number int, line []byte) bool) (err error) {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("reading a log: %w", err)
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("closing a log: %w", closeErr))
		}
	}()
	reader := bufio.NewReaderSize(f, readBufferSize)
	for number := 1; ; number++ {
		line, readErr := reader.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 && !visit(number, line) {
			return nil
		}
		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil {
			return fmt.Errorf("reading %s line %d: %w", path, number, readErr)
		}
	}
}

func (a *analysis) analyseLine(scan *fileScan, number int, line []byte) {
	a.records++
	at := &Location{File: scan.path, Line: number}
	record, err := parseLine(line)
	switch {
	case errors.Is(err, errTooDeep):
		a.findings.add(findingKey{kind: KindInvalidJSON, detail: errTooDeep.Error(), file: scan.path}, at, "")
		return
	case err != nil:
		a.findings.add(findingKey{kind: KindInvalidJSON, detail: "not valid JSON", file: scan.path}, at, "")
		return
	case record.kind != jsonObject:
		a.findings.add(findingKey{kind: KindInvalidJSON, detail: "not a JSON object", file: scan.path}, at, record.kind.String())
		return
	}
	appVersion := a.versionOf(scan, record)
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
			keyPath:    strings.Join(a.vendor.versionPath, "."),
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

// versionOf falls back to the file's version for records that carry none: the last one seen, else the file's first.
func (a *analysis) versionOf(scan *fileScan, record *node) string {
	if v, ok := record.stringAt(a.vendor.versionPath); ok && v != "" {
		scan.lastVersion = v
		return v
	}
	if scan.lastVersion == "" && !scan.looked {
		scan.looked = true
		scan.lastVersion = a.firstVersionIn(scan.path)
	}
	return scan.lastVersion
}

func (a *analysis) firstVersionIn(path string) string {
	var found string
	// Read errors are left to the scan that asked, which reads the same file.
	_ = eachLine(path, func(_ int, line []byte) bool {
		if record, err := parseLine(line); err == nil {
			found, _ = record.stringAt(a.vendor.versionPath)
		}
		return found == ""
	})
	return found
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
		Vendor:   a.vendor.name,
		Files:    files,
		Records:  a.records,
		Findings: a.findings.findingsFor(a.vendor.name),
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
