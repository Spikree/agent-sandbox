// Package history saves a project's files before and after each session, so the
// user can take back what happened in it. It never touches the project's own
// .git. Everything here runs outside the lock, on files the agent may have
// prepared: links are saved as links and never followed.
package history

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// Rules say what to save.
type Rules struct {
	Skip    func(path string) bool // full path of a file or folder
	Leave   []string               // folders that are too large to save, relative to the project
	MaxFile int64
}

// Entry is one file, link or folder. Path is relative to the project.
type Entry struct {
	Path string
	Info fs.FileInfo
}

// Scan is what a project holds, without the contents.
type Scan struct {
	Entries []Entry
	Left    map[string]string // what is there but is not saved, and why
}

func Look(work string, r Rules) (Scan, error) {
	s := Scan{Left: map[string]string{}}
	err := filepath.WalkDir(work, func(p string, d fs.DirEntry, err error) error {
		if p == work {
			return err
		}
		rel := p[len(work)+1:]
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				s.Left[rel] = "cannot be read"
			}
			return nil
		}
		if strings.EqualFold(d.Name(), ".git") || r.Skip(p) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() && slices.Contains(r.Leave, rel) {
			s.Left[rel] = "in a very large folder"
			return filepath.SkipDir
		}
		st, err := d.Info()
		if err != nil {
			return nil // gone already
		}
		switch t := st.Mode().Type(); {
		case t == fs.ModeDir, t == fs.ModeSymlink:
		case t != 0:
			return nil // a socket or device
		case st.Size() > r.MaxFile:
			s.Left[rel] = "too big"
			return nil
		case unix.Access(p, unix.R_OK) != nil:
			s.Left[rel] = "cannot be read"
			return nil
		case st.Sys().(*syscall.Stat_t).Flags&unix.SF_DATALESS != 0:
			s.Left[rel] = "only in iCloud"
			return nil
		}
		s.Entries = append(s.Entries, Entry{rel, st})
		return nil
	})
	return s, err
}

// Big finds folders that hold more than limit, as deep down as possible.
func (s Scan) Big(limit int64) []string {
	sizes := map[string]int64{}
	for _, e := range s.Entries {
		if e.Info.Mode().IsRegular() {
			for d := filepath.Dir(e.Path); d != "."; d = filepath.Dir(d) {
				sizes[d] += e.Info.Size()
			}
		}
	}
	for d, n := range sizes {
		if up := filepath.Dir(d); n > limit && up != "." {
			sizes[up] -= n // counted on its own
		}
	}
	var out []string
	for d, n := range sizes {
		if n > limit {
			out = append(out, d)
		}
	}
	slices.Sort(out)
	return out
}

// remove deletes one file, link or empty folder. A folder on the way that has
// become a link means that the item itself is gone.
func remove(root *os.Root, path string) error {
	if ok, err := realParent(root, path); !ok {
		return err
	}
	err := root.Remove(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func realParent(root *os.Root, path string) (bool, error) {
	for i, c := range path {
		if c != '/' {
			continue
		}
		st, err := root.Lstat(path[:i])
		if errors.Is(err, fs.ErrNotExist) || err == nil && !st.IsDir() {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
	return true, nil
}
