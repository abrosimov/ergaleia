// Package harness defines how a session log of an agent harness is read: which files are its logs, the records
// they hold and the application version of each record. Packages harness/claude, harness/codex and harness/agy
// build one [Harness] each; code outside this module may build its own and pass it to schema/infer.Run.
package harness

import (
	"context"
	"encoding/json"
)

// CatalogueMessage names the message of a schema catalogue entry that a binary protobuf record is read as.
type CatalogueMessage int

const (
	// StepMessage is the entry's step message, one step of a conversation.
	StepMessage CatalogueMessage = iota
	// MetadataMessage is the entry's metadata message, the metadata of a whole conversation.
	MetadataMessage
)

// Record is one record of a session log. A harness sets exactly one of JSON, Proto and Err.
type Record struct {
	// Line is the 1-based position of the record in its log. Metadata records are numbered apart from the steps:
	// Line is then the record's position among the log's metadata records.
	Line int
	// JSON is a record of a JSON log, as written.
	JSON json.RawMessage
	// Proto is a binary protobuf record, read as the catalogue message that Message names, of the revision its
	// version resolves to. An empty payload is an empty, non-nil slice.
	Proto []byte
	// Message names the catalogue message a Proto record is, or an Err record would have been; the zero value is
	// StepMessage. A JSON record leaves it zero.
	Message CatalogueMessage
	// Err says why the record could not be handed over as JSON or Proto.
	Err error
}

// Harness reads the session logs of one vendor.
//
// The vendor Name returns must have an entry in the ergaleia-proto schema catalogue, and the package that builds
// the Harness must link in, by a blank import, the catalogue's Go message packages for that vendor's revisions.
// Without them every record is reported as a version whose catalogue revision is not built into the binary.
type Harness interface {
	// Name is the vendor as the schema catalogue names it.
	Name() string
	// Describe names the log files the harness reads and where it finds their application version, for usage text.
	Describe() string
	// IsLog reports whether a file of this name, met while searching a directory, is one of the vendor's logs.
	IsLog(fileName string) bool
	// ReadLog visits the records of the log at path in order. It stops at the first error visit returns and
	// returns it, and stops with an error wrapping ctx's error once ctx is done. The path is where the search found
	// the log, which may differ from the name the report gives it.
	ReadLog(ctx context.Context, path string, visit func(Record) error) error
	// VersionKey names where the application version of a record is read from, for findings of a version not
	// found. It may do the work of finding the version, so it is not for usage text.
	VersionKey() string
	// Versions returns the function that gives the application version of each record of the log at path,
	// called with the records in the order ReadLog visits them; an empty version is one not found. The path is where
	// the search found the log, which may differ from the name the report gives it.
	Versions(path string) func(Record) string
}
