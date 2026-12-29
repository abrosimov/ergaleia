package infer

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

const readBufferSize = 1 << 20

var errNotJSON = errors.New("not valid JSON")

type jsonlHarness struct {
	vendor      string
	logFile     *regexp.Regexp
	versionPath []string
}

func (h jsonlHarness) name() string {
	return h.vendor
}

func (h jsonlHarness) isLog(fileName string) bool {
	return h.logFile.MatchString(fileName)
}

func (h jsonlHarness) versionKey() string {
	return strings.Join(h.versionPath, ".")
}

func (h jsonlHarness) readLog(path string, visit func(logRecord)) error {
	return eachLine(path, func(number int, line []byte) bool {
		value, err := parseLine(line)
		visit(logRecord{line: number, value: value, err: recordError(err)})
		return true
	})
}

func recordError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errTooDeep):
		return errTooDeep
	default:
		return errNotJSON
	}
}

// versionsIn falls back to the file's version for records that carry none: the last one seen, else the file's first.
func (h jsonlHarness) versionsIn(path string) func(record *node) string {
	var last string
	looked := false
	return func(record *node) string {
		if v, ok := record.stringAt(h.versionPath); ok && v != "" {
			last = v
			return v
		}
		if last == "" && !looked {
			looked = true
			last = h.firstVersionIn(path)
		}
		return last
	}
}

func (h jsonlHarness) firstVersionIn(path string) string {
	var found string
	// Read errors are left to the scan that asked, which reads the same file.
	_ = eachLine(path, func(_ int, line []byte) bool {
		if record, err := parseLine(line); err == nil {
			found, _ = record.stringAt(h.versionPath)
		}
		return found == ""
	})
	return found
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
