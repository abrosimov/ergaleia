package infer

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

func collectFiles(paths []string, isLog func(fileName string) bool) ([]string, error) {
	set := &fileSet{seen: map[string]bool{}}
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("reading the logs: %w", err)
		}
		if !info.IsDir() {
			if err := set.add(path); err != nil {
				return nil, fmt.Errorf("reading the logs: %w", err)
			}
			continue
		}
		if err := set.walk(path, isLog); err != nil {
			return nil, fmt.Errorf("walking the logs: %w", err)
		}
	}
	return set.files, nil
}

type fileSet struct {
	files []string
	seen  map[string]bool
}

func (s *fileSet) add(path string) error {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("resolving %s: %w", path, err)
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return fmt.Errorf("resolving %s: %w", path, err)
	}
	if !s.seen[resolved] {
		s.seen[resolved] = true
		s.files = append(s.files, path)
	}
	return nil
}

// WalkDir does not descend into a root that is a link, so the walk starts at its target and names logs under dir.
func (s *fileSet) walk(dir string, isLog func(fileName string) bool) error {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return fmt.Errorf("resolving %s: %w", dir, err)
	}
	return filepath.WalkDir(root, func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !isLog(entry.Name()) {
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			_, statErr := os.Stat(p)
			switch {
			case errors.Is(statErr, fs.ErrNotExist):
				return nil
			case statErr != nil:
				return statErr
			}
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return fmt.Errorf("naming %s under %s: %w", p, dir, err)
		}
		return s.add(filepath.Join(dir, rel))
	})
}
