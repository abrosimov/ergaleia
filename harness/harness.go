// Package harness defines how a session log of an agent harness is read: which files are its logs, the records
// they hold and the application version of each record.
package harness

import (
	"context"
	"encoding/json"
)

// Record is one record of a session log. A harness sets exactly one of JSON, Proto and Err.
type Record struct {
	// Line is the 1-based position of the record in its log.
	Line int
	// JSON is a record of a JSON log, as written.
	JSON json.RawMessage
	// Proto is a binary protobuf record, read as the step message of the catalogue revision its version
	// resolves to. An empty payload is an empty, non-nil slice.
	Proto []byte
	// Err says why the record could not be handed over as JSON or Proto.
	Err error
}

// Harness reads the session logs of one vendor.
type Harness interface {
	// Name is the vendor as the schema catalogue names it.
	Name() string
	// Describe names the log files the harness reads, for usage text.
	Describe() string
	// IsLog reports whether a file of this name, met while searching a directory, is one of the vendor's logs.
	IsLog(fileName string) bool
	// ReadLog visits the records of the log at path in order, and stops at the first error visit returns.
	ReadLog(ctx context.Context, path string, visit func(Record) error) error
	// VersionKey names where the application version of a record is read from.
	VersionKey() string
	// Versions returns the function that gives the application version of each record of the log at path,
	// called with the records in the order ReadLog visits them; an empty version is one not found.
	Versions(path string) func(Record) string
}
