package infer

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
)

// Kind is the kind of a [Finding], as its JSON names it.
type Kind string

const (
	// KindInvalidJSON is a JSON log line that is not JSON, not a JSON object, or nested too deep to read.
	KindInvalidJSON Kind = "invalid_json"
	// KindUndecodable is a record the harness could not hand over, a binary record that does not decode as its
	// step or metadata message, or a google.protobuf.Any payload that does not decode as its registered type.
	KindUndecodable Kind = "undecodable"
	// KindUnresolvedVersion is a record whose version is missing or unparseable, or resolves to no catalogue
	// revision built into the binary; the detail says which.
	KindUnresolvedVersion Kind = "unresolved_version"
	// KindUnknownRecordType is a JSON record that no message of its revision matches by its discriminators.
	KindUnknownRecordType Kind = "unknown_record_type"
	// KindNewKey is a JSON object key that no field of its message has as its JSON name.
	KindNewKey Kind = "new_key"
	// KindUnknownField is a field number of a binary record that its message does not declare, or a
	// google.protobuf.Any whose type URL is not registered in the binary.
	KindUnknownField Kind = "unknown_field"
	// KindUnknownEnumValue is a number in an enum field of a binary record that its enum does not declare, in a
	// singular or repeated field or a map value, at any depth.
	KindUnknownEnumValue Kind = "unknown_enum_value"
	// KindTypeMismatch is a JSON value its field would not decode from as proto-JSON, or a declared field of a
	// binary record encoded with a wire type its type does not accept.
	KindTypeMismatch Kind = "type_mismatch"
	// KindRecordTypeNeverSeen is a record message of a revision that no record read matched.
	KindRecordTypeNeverSeen Kind = "record_type_never_seen"
	// KindFieldNeverSeen is a field of a record message that no record of that type carried.
	KindFieldNeverSeen Kind = "field_never_seen"
)

const (
	emptyCell  = "-"
	tabPadding = 2
)

var kindOrder = []Kind{
	KindInvalidJSON,
	KindUndecodable,
	KindUnresolvedVersion,
	KindUnknownRecordType,
	KindNewKey,
	KindUnknownField,
	KindUnknownEnumValue,
	KindTypeMismatch,
	KindRecordTypeNeverSeen,
	KindFieldNeverSeen,
}

// Drift reports whether a finding of kind k means the logs depart from the schema. Every kind is drift except
// [KindRecordTypeNeverSeen] and [KindFieldNeverSeen], which say only that the logs read leave part of the schema
// unexercised.
func (k Kind) Drift() bool {
	return k != KindFieldNeverSeen && k != KindRecordTypeNeverSeen
}

func compareDriftFirst(a, b Kind) int {
	switch {
	case a.Drift() == b.Drift():
		return 0
	case a.Drift():
		return -1
	default:
		return 1
	}
}

// Location is a record of a log.
type Location struct {
	// File is the log as it was reached: a path of [Options.Paths], or for a log found in a directory of it, the
	// lexically cleaned join of that directory and the log's path below it. After a ".." that follows a symbolic
	// link, File may name another file or none; the log read is the one the search visited.
	File string `json:"file"`
	// Line is the record's position in its log, as [harness.Record.Line] gives it: among the log's metadata
	// records for a metadata record, otherwise among its other records.
	Line int `json:"line"`
	// Metadata says the record is a [harness.MetadataMessage] record.
	Metadata bool `json:"metadata,omitempty"`
}

// String returns "file:line", "file:metadata:line" for a metadata record, or "-" for a nil Location.
func (l *Location) String() string {
	if l == nil {
		return emptyCell
	}
	if l.Metadata {
		return l.File + ":metadata:" + strconv.Itoa(l.Line)
	}
	return l.File + ":" + strconv.Itoa(l.Line)
}

// Finding aggregates the records that share a kind, application version, revision, record type, message, key path
// and detail, and for a record that could not be decoded at all, a file. A field that does not apply to the kind
// is empty.
type Finding struct {
	// Kind says what departs from the schema, or what part of it the logs leave unexercised.
	Kind Kind `json:"kind"`
	// Drift is Kind.Drift().
	Drift bool `json:"drift"`
	// Vendor is the harness's Name.
	Vendor string `json:"vendor"`
	// AppVersion is the application version of the records.
	AppVersion string `json:"app_version,omitempty"`
	// Revision is the catalogue's schema revision for AppVersion.
	Revision string `json:"revision,omitempty"`
	// RecordType names a JSON record type by the values at its discriminator keys, e.g. "type=event_msg".
	RecordType string `json:"record_type,omitempty"`
	// Message is the proto message the key path lies in: its name for a JSON record, its full name for a binary one.
	Message string `json:"message,omitempty"`
	// KeyPath joins the keys or field names from the record to the finding with ".", "[]" marking the elements of
	// a list and "{}" the values of a map; an unknown field ends in its number. For [KindUnresolvedVersion] it
	// names where the version was looked for.
	KeyPath string `json:"key_path,omitempty"`
	// Detail is the reason for a [KindInvalidJSON], [KindUndecodable] or [KindUnresolvedVersion], the declared
	// type for a [KindTypeMismatch], the enum's full name for a [KindUnknownEnumValue], or the type URL of a
	// google.protobuf.Any that is not registered.
	Detail string `json:"detail,omitempty"`
	// Observed lists, sorted as text, what the records held at the key path: JSON types for a JSON record, wire
	// types for a binary one, and the undeclared numbers for a [KindUnknownEnumValue].
	Observed []string `json:"observed,omitempty"`
	// Count is the number of records with the finding; for [KindFieldNeverSeen], the number of records of its type,
	// and 0 for [KindRecordTypeNeverSeen].
	Count int `json:"count"`
	// First is the first record with the finding, and nil for the kinds that are not drift.
	First *Location `json:"first,omitempty"`
}

// Report is the result of [Run].
type Report struct {
	// Vendor is the harness's Name.
	Vendor string `json:"vendor"`
	// Files is the number of logs read.
	Files int `json:"files"`
	// Records is the number of records read, metadata records included.
	Records int `json:"records"`
	// Findings are sorted with drift first, then by application version, revision, record type and key path.
	Findings []Finding `json:"findings"`
	// Draft is the draft proto [Options.Draft] asks for, empty when there is none.
	Draft string `json:"draft,omitempty"`
}

// Drift reports whether any finding is drift.
func (r *Report) Drift() bool {
	return slices.ContainsFunc(r.Findings, func(f Finding) bool { return f.Drift })
}

// WriteJSON writes the report to w as indented JSON and a newline.
func (r *Report) WriteJSON(w io.Writer) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding the report: %w", err)
	}
	if _, err := w.Write(append(data, '\n')); err != nil {
		return fmt.Errorf("writing the report: %w", err)
	}
	return nil
}

// WriteText writes the report to w for a reader: a summary line, a table of the findings, and the draft.
func (r *Report) WriteText(w io.Writer) error {
	drift := 0
	for _, f := range r.Findings {
		if f.Drift {
			drift++
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %d files, %d records, %d drift findings, %d informational\n",
		r.Vendor, r.Files, r.Records, drift, len(r.Findings)-drift)
	if len(r.Findings) > 0 {
		b.WriteString("\n")
		table := tabwriter.NewWriter(&b, 0, 0, tabPadding, ' ', 0)
		_, _ = io.WriteString(table, "FINDING\tVERSION\tREVISION\tRECORD TYPE\tMESSAGE\tKEY PATH\tDETAIL\tOBSERVED\tCOUNT\tFIRST\n")
		for _, f := range r.Findings {
			_, _ = fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%d\t%s\n",
				strings.ReplaceAll(string(f.Kind), "_", " "),
				cell(f.AppVersion), cell(f.Revision), cell(f.RecordType), cell(f.Message), cell(f.KeyPath),
				cell(f.Detail), cell(strings.Join(f.Observed, "|")), f.Count, f.First)
		}
		_ = table.Flush()
	}
	if r.Draft != "" {
		b.WriteString("\n")
		b.WriteString(r.Draft)
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("writing the report: %w", err)
	}
	return nil
}

func cell(text string) string {
	if text == "" {
		return emptyCell
	}
	return text
}

type findingKey struct {
	kind       Kind
	appVersion string
	revision   string
	recordType string
	message    string
	keyPath    string
	detail     string
	file       string
}

type aggregate struct {
	count    int
	first    *Location
	observed map[string]bool
}

type aggregator struct {
	findings map[findingKey]*aggregate
}

func newAggregator() *aggregator {
	return &aggregator{findings: map[findingKey]*aggregate{}}
}

func (a *aggregator) add(key findingKey, at *Location, observed string) {
	entry, ok := a.findings[key]
	if !ok {
		entry = &aggregate{first: at, observed: map[string]bool{}}
		a.findings[key] = entry
	}
	entry.count++
	if observed != "" {
		entry.observed[observed] = true
	}
}

func (a *aggregator) observe(key findingKey, observed string) {
	if entry, ok := a.findings[key]; ok && observed != "" {
		entry.observed[observed] = true
	}
}

func (a *aggregator) put(key findingKey, count int) {
	a.findings[key] = &aggregate{count: count}
}

func (a *aggregator) findingsFor(vendor string) []Finding {
	findings := make([]Finding, 0, len(a.findings))
	for key, entry := range a.findings {
		observed := make([]string, 0, len(entry.observed))
		for o := range entry.observed {
			observed = append(observed, o)
		}
		slices.Sort(observed)
		findings = append(findings, Finding{
			Kind:       key.kind,
			Drift:      key.kind.Drift(),
			Vendor:     vendor,
			AppVersion: key.appVersion,
			Revision:   key.revision,
			RecordType: key.recordType,
			Message:    key.message,
			KeyPath:    key.keyPath,
			Detail:     key.detail,
			Observed:   observed,
			Count:      entry.count,
			First:      entry.first,
		})
	}
	slices.SortFunc(findings, compareFindings)
	return findings
}

func compareFindings(a, b Finding) int {
	return cmp.Or(
		compareDriftFirst(a.Kind, b.Kind),
		compareVersionText(a.AppVersion, b.AppVersion),
		strings.Compare(a.Revision, b.Revision),
		strings.Compare(a.RecordType, b.RecordType),
		strings.Compare(a.KeyPath, b.KeyPath),
		cmp.Compare(slices.Index(kindOrder, a.Kind), slices.Index(kindOrder, b.Kind)),
		strings.Compare(a.Detail, b.Detail),
		strings.Compare(a.First.String(), b.First.String()),
	)
}
