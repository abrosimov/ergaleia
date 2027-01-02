// Package agy reads the conversations of Antigravity (agy): SQLite databases named <cascade_id>.db whose steps
// table holds each step as a binary protobuf message, and whose trajectory_metadata_blob table holds the
// conversation's metadata as another.
package agy

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	// Registers the step messages of the Antigravity revisions in the schema catalogue.
	_ "github.com/abrosimov/ergaleia-proto/ergaleia/third_party/antigravity/v1_6_4/third_party/gemini_coder/proto"
	// Registers the pure-Go SQLite driver as "sqlite".
	_ "modernc.org/sqlite"

	"github.com/abrosimov/ergaleia/harness"
)

const (
	vendor             = "antigravity"
	executable         = "agy"
	stepsQuery         = "SELECT idx, step_format, step_payload FROM steps ORDER BY idx"
	metadataTableQuery = "SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'trajectory_metadata_blob'"
	metadataQuery      = "SELECT data FROM trajectory_metadata_blob ORDER BY id"
	// The step_format of a step_payload that is a whole step message.
	stepMessageFormat = 0
	walSuffix         = "-wal"
	versionTimeout    = 5 * time.Second
	versionWaitDelay  = time.Second
)

var (
	conversationFile *regexp.Regexp
	dottedVersion    *regexp.Regexp
)

func init() {
	conversationFile = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\.db$`)
	dottedVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
}

type conversations struct {
	once   sync.Once
	found  string
	source string
}

// New returns the harness for Antigravity conversations, which record no version: every record takes the version
// that agy --version prints, run once with the agy found on PATH. That is the installed agy's version, not
// necessarily that of the agy that wrote an older conversation; with infer.Options.AssumeHarnessVersion set, agy
// is not run. It opens the conversations read-only; a conversation with a write-ahead log is read from a copy in a
// temporary directory, which is removed afterwards.
//
// A conversation that agy writes while it is read may read inconsistently or fail: a database without a
// write-ahead log is opened as immutable, without locks, and a database with one is copied with its log, not
// atomically.
func New() harness.Harness {
	return &conversations{}
}

func (c *conversations) Name() string {
	return vendor
}

func (c *conversations) Describe() string {
	return "<cascade_id>.db conversations of Antigravity (agy); version from agy --version"
}

func (c *conversations) IsLog(fileName string) bool {
	return conversationFile.MatchString(fileName)
}

func (c *conversations) VersionKey() string {
	c.resolve()
	return c.source
}

func (c *conversations) Versions(string) func(harness.Record) string {
	return func(harness.Record) string {
		c.resolve()
		return c.found
	}
}

func (c *conversations) resolve() {
	c.once.Do(func() {
		c.found, c.source = installedVersion()
	})
}

// The Harness interface gives Versions and VersionKey no context, so the run is bounded by its own timeout.
func installedVersion() (version, source string) {
	path, err := exec.LookPath(executable)
	if errors.Is(err, exec.ErrNotFound) {
		return "", "agy executable (not found on PATH)"
	}
	if err != nil {
		return "", fmt.Sprintf("agy executable (%v)", err)
	}
	source = "agy --version (" + path + ")"
	ctx, cancel := context.WithTimeout(context.Background(), versionTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		killErr := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(killErr, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return killErr
	}
	// A descendant that left the process group would still hold the output open past the timeout.
	cmd.WaitDelay = versionWaitDelay
	out, err := cmd.Output()
	switch {
	case err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "", fmt.Sprintf("%s failed: no answer within %s", source, versionTimeout)
	case err != nil:
		return "", fmt.Sprintf("%s failed: %v", source, err)
	}
	printed := strings.TrimSpace(string(out))
	if !dottedVersion.MatchString(printed) {
		return "", source + " printed no version"
	}
	return printed, source
}

// ReadLog visits the steps in idx order, then the rows of the trajectory_metadata_blob table in id order as
// metadata records. A conversation without that table has no metadata records.
func (c *conversations) ReadLog(ctx context.Context, path string, visit func(harness.Record) error) (err error) {
	db, closeDB, err := open(path)
	if err != nil {
		return fmt.Errorf("opening the conversation %s: %w", path, err)
	}
	defer func() {
		if closeErr := closeDB(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("closing the conversation %s: %w", path, closeErr))
		}
	}()
	if err := readSteps(ctx, db, path, visit); err != nil {
		return err
	}
	return readMetadata(ctx, db, path, visit)
}

func readSteps(ctx context.Context, db *sql.DB, path string, visit func(harness.Record) error) (err error) {
	rows, err := db.QueryContext(ctx, stepsQuery)
	if err != nil {
		return fmt.Errorf("reading the steps of %s: %w", path, err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("closing the steps of %s: %w", path, closeErr))
		}
	}()
	for rows.Next() {
		var idx, format int64
		var payload []byte
		if err := rows.Scan(&idx, &format, &payload); err != nil {
			return fmt.Errorf("reading a step of %s: %w", path, err)
		}
		record := harness.Record{Line: int(idx) + 1}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("stopped reading %s at line %d: %w", path, record.Line, ctxErr)
		}
		switch {
		case format != stepMessageFormat:
			record.Err = fmt.Errorf("step_format %d is not a step message", format)
		case payload == nil:
			record.Proto = []byte{}
		default:
			record.Proto = payload
		}
		if err := visit(record); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("reading the steps of %s: %w", path, err)
	}
	return nil
}

func readMetadata(ctx context.Context, db *sql.DB, path string, visit func(harness.Record) error) (err error) {
	var tables int
	if err := db.QueryRowContext(ctx, metadataTableQuery).Scan(&tables); err != nil {
		return fmt.Errorf("looking for the metadata of %s: %w", path, err)
	}
	if tables == 0 {
		return nil
	}
	rows, err := db.QueryContext(ctx, metadataQuery)
	if err != nil {
		return fmt.Errorf("reading the metadata of %s: %w", path, err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("closing the metadata of %s: %w", path, closeErr))
		}
	}()
	for line := 1; rows.Next(); line++ {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return fmt.Errorf("reading a metadata record of %s: %w", path, err)
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("stopped reading %s at metadata record %d: %w", path, line, ctxErr)
		}
		if data == nil {
			data = []byte{}
		}
		if err := visit(harness.Record{Line: line, Proto: data, Message: harness.MetadataMessage}); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("reading the metadata of %s: %w", path, err)
	}
	return nil
}

// Applying a write-ahead log needs write access, so a conversation with one is read from a copy. The log lies beside
// the database agy wrote, not beside a link to it.
func open(link string) (*sql.DB, func() error, error) {
	path, err := filepath.EvalSymlinks(link)
	if err != nil {
		return nil, nil, fmt.Errorf("resolving %s: %w", link, err)
	}
	_, err = os.Stat(path + walSuffix)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		db, err := openURI(path, "mode=ro&immutable=1")
		if err != nil {
			return nil, nil, err
		}
		return db, db.Close, nil
	case err != nil:
		return nil, nil, fmt.Errorf("looking for the write-ahead log: %w", err)
	}
	dir, err := os.MkdirTemp("", "ergaleia-agy-")
	if err != nil {
		return nil, nil, fmt.Errorf("making a directory for the copy: %w", err)
	}
	removeDir := func() error {
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("removing the copy: %w", err)
		}
		return nil
	}
	copied := filepath.Join(dir, filepath.Base(path))
	if err := copyFile(path, copied); err != nil {
		return nil, nil, errors.Join(err, removeDir())
	}
	if err := copyFile(path+walSuffix, copied+walSuffix); err != nil {
		return nil, nil, errors.Join(err, removeDir())
	}
	db, err := openURI(copied, "")
	if err != nil {
		return nil, nil, errors.Join(err, removeDir())
	}
	return db, func() error { return errors.Join(db.Close(), removeDir()) }, nil
}

func openURI(path, query string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolving %s: %w", path, err)
	}
	uri := url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: query}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", path, err)
	}
	return db, nil
}

func copyFile(from, to string) (err error) {
	src, err := os.Open(from)
	if err != nil {
		return fmt.Errorf("copying %s: %w", from, err)
	}
	defer func() {
		if closeErr := src.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("closing %s: %w", from, closeErr))
		}
	}()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("copying %s: %w", from, err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		return errors.Join(fmt.Errorf("copying %s: %w", from, err), dst.Close())
	}
	if err := dst.Close(); err != nil {
		return fmt.Errorf("copying %s: %w", from, err)
	}
	return nil
}
