package jsonl_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/suite"

	"github.com/abrosimov/ergaleia/harness"
	"github.com/abrosimov/ergaleia/harness/internal/jsonl"
)

const bigLine = 5 << 20

var errStop = errors.New("stop here")

type JSONLTestSuite struct {
	suite.Suite
	dir string
	h   harness.Harness
}

func TestJSONLTestSuite(t *testing.T) {
	suite.Run(t, new(JSONLTestSuite))
}

func (s *JSONLTestSuite) SetupTest() {
	s.dir = s.T().TempDir()
	s.h = jsonl.New(jsonl.Config{
		Name:        "vendor",
		Description: "log-*.jsonl of a vendor",
		LogFile:     regexp.MustCompile(`^log-.+\.jsonl$`),
		VersionPath: []string{"meta", "version"},
	})
}

func (s *JSONLTestSuite) SetupSubTest() {
	s.SetupTest()
}

func (s *JSONLTestSuite) write(name, content string) string {
	path := filepath.Join(s.dir, name)
	s.Require().NoError(os.WriteFile(path, []byte(content), 0o644))
	return path
}

func (s *JSONLTestSuite) readAll(path string) []harness.Record {
	var records []harness.Record
	err := s.h.ReadLog(s.T().Context(), path, func(r harness.Record) error {
		records = append(records, r)
		return nil
	})
	s.Require().NoError(err)
	return records
}

func (s *JSONLTestSuite) versionsOf(path string) []string {
	versionOf := s.h.Versions(path)
	var versions []string
	for _, record := range s.readAll(path) {
		versions = append(versions, versionOf(record))
	}
	return versions
}

func versioned(version string) string {
	return `{"meta":{"version":"` + version + `"}}`
}

const bare = `{"x":1}`

func (s *JSONLTestSuite) TestTheHarnessReportsItsConfiguration() {
	s.Require().Equal("vendor", s.h.Name())
	s.Require().Equal("log-*.jsonl of a vendor", s.h.Describe())
	s.Require().Equal("meta.version", s.h.VersionKey())
}

func (s *JSONLTestSuite) TestIsLogMatchesTheConfiguredPatternAgainstTheFileName() {
	cases := map[string]bool{
		"log-a.jsonl":        true,
		"log-1-2.jsonl":      true,
		"log-.jsonl":         false,
		"log-a.jsonl.bak":    false,
		"xlog-a.jsonl":       false,
		"log-a.json":         false,
		"other.jsonl":        false,
		"":                   false,
		"dir/log-a.jsonl":    false,
		"log-a.jsonl\nextra": false,
	}
	for name, want := range cases {
		s.Run(name, func() {
			s.Require().Equal(want, s.h.IsLog(name))
		})
	}
}

func (s *JSONLTestSuite) TestReadLogVisitsEachNonBlankLineWithItsLineNumberAndTheLineTrimmed() {
	path := s.write("log-a.jsonl", "{\"a\":1}\n\n  \t\n{\"b\":2}\r\n   {\"c\":3}  \nnot json\n{\"last\":true}")

	records := s.readAll(path)

	type got struct {
		line int
		json string
	}
	var lines []got
	for _, r := range records {
		s.Require().Nil(r.Proto)
		s.Require().NoError(r.Err)
		lines = append(lines, got{r.Line, string(r.JSON)})
	}
	s.Require().Equal([]got{
		{1, `{"a":1}`},
		{4, `{"b":2}`},
		{5, `{"c":3}`},
		{6, `not json`},
		{7, `{"last":true}`},
	}, lines)
}

func (s *JSONLTestSuite) TestReadLogOfAnEmptyOrBlankFileVisitsNothing() {
	for name, content := range map[string]string{"empty": "", "blank lines": "\n\n  \n\t\n"} {
		s.Run(name, func() {
			path := s.write("log-a.jsonl", content)

			s.Require().Empty(s.readAll(path))
		})
	}
}

func (s *JSONLTestSuite) TestReadLogDeliversALineOfSeveralMegabytesWhole() {
	huge := `{"cwd":"` + strings.Repeat("a", bigLine) + `"}`
	path := s.write("log-a.jsonl", huge+"\n"+bare+"\n")

	records := s.readAll(path)

	s.Require().Len(records, 2)
	s.Require().Equal(huge, string(records[0].JSON))
	s.Require().Equal(2, records[1].Line)
}

func (s *JSONLTestSuite) TestReadLogStopsAtTheFirstErrorTheVisitReturnsAndReturnsItUnwrapped() {
	path := s.write("log-a.jsonl", bare+"\n"+bare+"\n"+bare+"\n"+bare+"\n")
	visited := 0

	err := s.h.ReadLog(s.T().Context(), path, func(harness.Record) error {
		visited++
		if visited == 2 {
			return errStop
		}
		return nil
	})

	s.Require().ErrorIs(err, errStop)
	s.Require().Equal(2, visited)
}

func (s *JSONLTestSuite) TestReadLogStopsWithAWrappedCancellationWhenTheContextIsCancelledMidFile() {
	path := s.write("log-a.jsonl", bare+"\n"+bare+"\n"+bare+"\n")
	ctx, cancel := context.WithCancel(s.T().Context())
	var lines []int

	err := s.h.ReadLog(ctx, path, func(r harness.Record) error {
		lines = append(lines, r.Line)
		cancel()
		return nil
	})

	s.Require().ErrorIs(err, context.Canceled)
	s.Require().Equal([]int{1}, lines)
	s.Require().ErrorContains(err, path)
	s.Require().ErrorContains(err, "line 2")
}

func (s *JSONLTestSuite) TestReadLogWithAContextCancelledBeforeVisitsNothing() {
	path := s.write("log-a.jsonl", bare+"\n")
	ctx, cancel := context.WithCancel(s.T().Context())
	cancel()
	visited := 0

	err := s.h.ReadLog(ctx, path, func(harness.Record) error {
		visited++
		return nil
	})

	s.Require().ErrorIs(err, context.Canceled)
	s.Require().Zero(visited)
}

func (s *JSONLTestSuite) TestReadLogFailsForAPathThatCannotBeRead() {
	err := s.h.ReadLog(s.T().Context(), filepath.Join(s.dir, "missing.jsonl"), func(harness.Record) error {
		s.Require().Fail("nothing to visit")
		return nil
	})

	s.Require().ErrorIs(err, fs.ErrNotExist)
	s.Require().Error(s.h.ReadLog(s.T().Context(), s.dir, func(harness.Record) error { return nil }))
}

func (s *JSONLTestSuite) TestVersionsReadTheConfiguredPathAndFallBackWithinTheFile() {
	cases := []struct {
		name  string
		lines []string
		want  []string
	}{
		{name: "each record carries its own", lines: []string{versioned("1.0.0"), versioned("2.0.0")}, want: []string{"1.0.0", "2.0.0"}},
		{name: "a record without one takes the last seen before it", lines: []string{versioned("1.0.0"), versioned("2.0.0"), bare}, want: []string{"1.0.0", "2.0.0", "2.0.0"}},
		{name: "a record before any takes the first in the file", lines: []string{bare, versioned("2.0.0"), versioned("3.0.0")}, want: []string{"2.0.0", "2.0.0", "3.0.0"}},
		{name: "no version anywhere", lines: []string{bare, bare}, want: []string{"", ""}},
		{name: "the first is found past invalid, blank and non-object lines", lines: []string{"not json", "", "[1]", bare, versioned("2.0.0")}, want: []string{"2.0.0", "2.0.0", "2.0.0", "2.0.0"}},
		{name: "an empty version is none", lines: []string{versioned("1.0.0"), `{"meta":{"version":""}}`}, want: []string{"1.0.0", "1.0.0"}},
		{name: "a version that is not a string is none", lines: []string{`{"meta":{"version":2}}`, `{"meta":{"version":null}}`, `{"meta":{"version":["1"]}}`}, want: []string{"", "", ""}},
		{name: "a version at the wrong depth is none", lines: []string{`{"version":"1.0.0"}`, `{"meta":"1.0.0"}`, `{"meta":["1.0.0"]}`}, want: []string{"", "", ""}},
		{name: "the first member of an object with a repeated key is read", lines: []string{`{"meta":{"version":2,"version":"1.0.0"}}`}, want: []string{""}},
		{name: "an invalid line takes the version of the file", lines: []string{versioned("1.0.0"), "not json"}, want: []string{"1.0.0", "1.0.0"}},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			path := s.write("log-a.jsonl", strings.Join(tc.lines, "\n")+"\n")

			s.Require().Equal(tc.want, s.versionsOf(path))
		})
	}
}

func (s *JSONLTestSuite) TestVersionsOfOneFileNeverLeakIntoAnother() {
	versionedPath := s.write("log-a.jsonl", versioned("1.0.0")+"\n")
	barePath := s.write("log-b.jsonl", bare+"\n")
	fromVersioned := s.h.Versions(versionedPath)
	fromBare := s.h.Versions(barePath)
	versionedRecord := s.readAll(versionedPath)[0]
	bareRecord := s.readAll(barePath)[0]

	s.Require().Equal("1.0.0", fromVersioned(versionedRecord))
	s.Require().Empty(fromBare(bareRecord))
	s.Require().Equal("1.0.0", fromVersioned(bareRecord))
}

func (s *JSONLTestSuite) TestVersionsOfAFileThatCannotBeReadAreEmpty() {
	versionOf := s.h.Versions(filepath.Join(s.dir, "missing.jsonl"))

	s.Require().Empty(versionOf(harness.Record{Line: 1, JSON: []byte(bare)}))
	s.Require().Equal("1.0.0", versionOf(harness.Record{Line: 2, JSON: []byte(versioned("1.0.0"))}))
}

func (s *JSONLTestSuite) TestAVersionFreeLineOfSeveralMegabytesStillFindsTheFilesVersion() {
	huge := `{"cwd":"` + strings.Repeat("a", bigLine) + `"}`
	path := s.write("log-a.jsonl", huge+"\n"+versioned("2.0.0")+"\n")

	s.Require().Equal([]string{"2.0.0", "2.0.0"}, s.versionsOf(path))
}

func (s *JSONLTestSuite) TestAVersionFreeLineNestedBeyondTheJSONLimitDoesNotHideTheFilesVersion() {
	deep := strings.Repeat(`{"a":`, 20_000) + "1" + strings.Repeat("}", 20_000)
	path := s.write("log-a.jsonl", deep+"\n"+bare+"\n"+versioned("2.0.0")+"\n")

	s.Require().Equal([]string{"2.0.0", "2.0.0", "2.0.0"}, s.versionsOf(path))
}
