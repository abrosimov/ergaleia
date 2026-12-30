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

type Kind string

const (
	KindInvalidJSON         Kind = "invalid_json"
	KindUndecodable         Kind = "undecodable"
	KindUnresolvedVersion   Kind = "unresolved_version"
	KindUnknownRecordType   Kind = "unknown_record_type"
	KindNewKey              Kind = "new_key"
	KindUnknownField        Kind = "unknown_field"
	KindTypeMismatch        Kind = "type_mismatch"
	KindRecordTypeNeverSeen Kind = "record_type_never_seen"
	KindFieldNeverSeen      Kind = "field_never_seen"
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
	KindTypeMismatch,
	KindRecordTypeNeverSeen,
	KindFieldNeverSeen,
}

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

type Location struct {
	File string `json:"file"`
	Line int    `json:"line"`
}

func (l *Location) String() string {
	if l == nil {
		return emptyCell
	}
	return l.File + ":" + strconv.Itoa(l.Line)
}

type Finding struct {
	Kind       Kind      `json:"kind"`
	Drift      bool      `json:"drift"`
	Vendor     string    `json:"vendor"`
	AppVersion string    `json:"app_version,omitempty"`
	Revision   string    `json:"revision,omitempty"`
	RecordType string    `json:"record_type,omitempty"`
	Message    string    `json:"message,omitempty"`
	KeyPath    string    `json:"key_path,omitempty"`
	Detail     string    `json:"detail,omitempty"`
	Observed   []string  `json:"observed,omitempty"`
	Count      int       `json:"count"`
	First      *Location `json:"first,omitempty"`
}

type Report struct {
	Vendor   string    `json:"vendor"`
	Files    int       `json:"files"`
	Records  int       `json:"records"`
	Findings []Finding `json:"findings"`
	Draft    string    `json:"draft,omitempty"`
}

func (r *Report) Drift() bool {
	return slices.ContainsFunc(r.Findings, func(f Finding) bool { return f.Drift })
}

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
