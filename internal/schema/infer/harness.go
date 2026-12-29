package infer

import (
	"errors"
	"fmt"
	"maps"
	"slices"
)

type harness interface {
	name() string
	isLog(fileName string) bool
	readLog(path string, visit func(logRecord)) error
	versionKey() string
	versionsIn(path string) func(record *node) string
}

// logRecord holds either a decoded value or the error that says why the record could not be decoded.
type logRecord struct {
	line  int
	value *node
	err   error
}

var harnesses = map[string]harness{}

func register(h harness) {
	if _, ok := harnesses[h.name()]; ok {
		panic(fmt.Sprintf("infer: harness %q registered twice", h.name()))
	}
	harnesses[h.name()] = h
}

var ErrUnknownVendor = errors.New("unknown vendor")

func Vendors() []string {
	return slices.Sorted(maps.Keys(harnesses))
}

func harnessFor(vendor string) (harness, error) {
	h, ok := harnesses[vendor]
	if !ok {
		return nil, fmt.Errorf("%w %q", ErrUnknownVendor, vendor)
	}
	return h, nil
}
