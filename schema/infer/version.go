package infer

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	schemacataloguev1 "github.com/abrosimov/ergaleia-proto/ergaleia/schemacatalogue/v1"
)

type version struct {
	core       []uint64
	prerelease string
}

func parseVersion(text string) (version, bool) {
	text, _, _ = strings.Cut(text, "+")
	core, prerelease, _ := strings.Cut(text, "-")
	parts := strings.Split(core, ".")
	v := version{core: make([]uint64, 0, len(parts)), prerelease: prerelease}
	for _, part := range parts {
		n, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return version{}, false
		}
		v.core = append(v.core, n)
	}
	return v, true
}

func (v version) compare(other version) int {
	for i := range max(len(v.core), len(other.core)) {
		if c := cmp.Compare(partAt(v.core, i), partAt(other.core, i)); c != 0 {
			return c
		}
	}
	switch {
	case v.prerelease == other.prerelease:
		return 0
	case v.prerelease == "":
		return 1
	case other.prerelease == "":
		return -1
	default:
		return comparePrerelease(v.prerelease, other.prerelease)
	}
}

// comparePrerelease orders prerelease identifiers as SemVer 2.0.0 section 11 does.
func comparePrerelease(a, b string) int {
	idsA, idsB := strings.Split(a, "."), strings.Split(b, ".")
	for i := range min(len(idsA), len(idsB)) {
		if c := compareIdentifier(idsA[i], idsB[i]); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(idsA), len(idsB))
}

func compareIdentifier(a, b string) int {
	numericA, numericB := isNumericIdentifier(a), isNumericIdentifier(b)
	switch {
	case numericA && numericB:
		a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
		if c := cmp.Compare(len(a), len(b)); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	case numericA:
		return -1
	case numericB:
		return 1
	default:
		return strings.Compare(a, b)
	}
}

func isNumericIdentifier(id string) bool {
	return id != "" && strings.Trim(id, "0123456789") == ""
}

func partAt(parts []uint64, i int) uint64 {
	if i < len(parts) {
		return parts[i]
	}
	return 0
}

func compareVersionText(a, b string) int {
	va, okA := parseVersion(a)
	vb, okB := parseVersion(b)
	switch {
	case okA && okB:
		return va.compare(vb)
	case okA != okB:
		if okA {
			return 1
		}
		return -1
	default:
		return strings.Compare(a, b)
	}
}

const (
	reasonNoVersion         = "no version in the record or its file"
	reasonUnparseable       = "version is not dotted numbers"
	reasonBelowCatalogue    = "version below every catalogue entry"
	reasonNotInCatalogue    = "no catalogue entry for the version"
	reasonRevisionNotBuilt  = "catalogue revision not built into this binary"
	reasonNoStepMessage     = "catalogue entry names no step message"
	reasonNoMetadataMessage = "catalogue entry names no metadata message"
)

type catalogueEntry struct {
	version         version
	revision        string
	stepMessage     string
	metadataMessage string
	laterVersions   bool
}

type resolution struct {
	revision        string
	stepMessage     string
	metadataMessage string
	reason          string
}

type resolver struct {
	entries []catalogueEntry
	cache   map[string]resolution
}

func newResolver(catalogue *schemacataloguev1.Catalogue, vendor string) (*resolver, error) {
	r := &resolver{cache: map[string]resolution{}}
	for _, entry := range catalogue.GetEntries() {
		if entry.GetVendor() != vendor {
			continue
		}
		v, ok := parseVersion(entry.GetAppVersion())
		if !ok {
			return nil, fmt.Errorf("catalogue entry %s %q: version is not dotted numbers", vendor, entry.GetAppVersion())
		}
		r.entries = append(r.entries, catalogueEntry{
			version:         v,
			revision:        entry.GetSchemaRevision(),
			stepMessage:     entry.GetStepMessage(),
			metadataMessage: entry.GetMetadataMessage(),
			laterVersions:   entry.GetLaterVersions(),
		})
	}
	if len(r.entries) == 0 {
		return nil, fmt.Errorf("%w for vendor %s", ErrVendorNotInCatalogue, vendor)
	}
	slices.SortFunc(r.entries, func(a, b catalogueEntry) int { return a.version.compare(b.version) })
	return r, nil
}

func (r *resolver) resolve(appVersion string) resolution {
	if cached, ok := r.cache[appVersion]; ok {
		return cached
	}
	res := r.lookup(appVersion)
	r.cache[appVersion] = res
	return res
}

func (r *resolver) lookup(appVersion string) resolution {
	if appVersion == "" {
		return resolution{reason: reasonNoVersion}
	}
	v, ok := parseVersion(appVersion)
	if !ok {
		return resolution{reason: reasonUnparseable}
	}
	var best *catalogueEntry
	for i := range r.entries {
		if r.entries[i].version.compare(v) <= 0 {
			best = &r.entries[i]
		}
	}
	switch {
	case best == nil:
		return resolution{reason: reasonBelowCatalogue}
	case best.laterVersions || best.version.compare(v) == 0:
		return resolution{revision: best.revision, stepMessage: best.stepMessage, metadataMessage: best.metadataMessage}
	default:
		return resolution{reason: reasonNotInCatalogue}
	}
}
