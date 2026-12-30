package jsonl

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/abrosimov/ergaleia/harness"
)

const readBufferSize = 1 << 20

type Config struct {
	Name        string
	Description string
	LogFile     *regexp.Regexp
	VersionPath []string
}

type logs struct {
	config Config
}

func New(config Config) harness.Harness {
	return logs{config: config}
}

func (h logs) Name() string {
	return h.config.Name
}

func (h logs) Describe() string {
	return h.config.Description
}

func (h logs) IsLog(fileName string) bool {
	return h.config.LogFile.MatchString(fileName)
}

func (h logs) VersionKey() string {
	return strings.Join(h.config.VersionPath, ".")
}

func (h logs) ReadLog(ctx context.Context, path string, visit func(harness.Record) error) error {
	var visitErr error
	err := eachLine(path, func(number int, line []byte) bool {
		if ctxErr := ctx.Err(); ctxErr != nil {
			visitErr = fmt.Errorf("stopped reading %s at line %d: %w", path, number, ctxErr)
			return false
		}
		visitErr = visit(harness.Record{Line: number, JSON: bytes.TrimSpace(line)})
		return visitErr == nil
	})
	if visitErr != nil {
		return visitErr
	}
	return err
}

// Versions falls back to the file's version for records that carry none: the last one seen, else the file's first.
func (h logs) Versions(path string) func(harness.Record) string {
	var last string
	looked := false
	return func(record harness.Record) string {
		if v, ok := stringAt(record.JSON, h.config.VersionPath); ok && v != "" {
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

func (h logs) firstVersionIn(path string) string {
	var found string
	// Read errors are left to the scan that asked, which reads the same file.
	_ = eachLine(path, func(_ int, line []byte) bool {
		found, _ = stringAt(line, h.config.VersionPath)
		return found == ""
	})
	return found
}

// stringAt takes the first member of each object on the path, and finds nothing in a line that is not valid JSON.
func stringAt(data []byte, path []string) (string, bool) {
	if !json.Valid(data) {
		return "", false
	}
	for _, key := range path {
		value, ok := firstMember(data, key)
		if !ok {
			return "", false
		}
		data = value
	}
	if len(data) == 0 || data[0] != '"' {
		return "", false
	}
	var text string
	if err := json.Unmarshal(data, &text); err != nil {
		return "", false
	}
	return text, true
}

func firstMember(object []byte, key string) (json.RawMessage, bool) {
	dec := json.NewDecoder(bytes.NewReader(object))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, false
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, false
		}
		name, ok := tok.(string)
		if !ok {
			return nil, false
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, false
		}
		if name == key {
			return value, true
		}
	}
	return nil, false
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
