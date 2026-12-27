package agent

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The lock refuses to write git settings and other protected files in the
// project, but it judges a move by the new name only. A folder prepared
// elsewhere can be moved in with such files inside. To notice that, contain
// lists them before and after a session and compares. Dates are not enough: a
// move leaves the dates of everything in the folder as they were, and the
// folder may have been prepared in an earlier session.

// Snapshot is what was in a project at one moment.
type Snapshot struct {
	Complete bool // false if the project is too large to look at everything
	taken    time.Time
	repos    map[string]fs.FileInfo // folders that git takes for a repository
	files    map[string]fs.FileInfo // files matching a protected pattern
	closed   map[string]bool        // folders that could not be read
}

// Look takes a snapshot, for at most limit.
func Look(workdir string, protected func(string) bool, limit time.Duration) Snapshot {
	s := Snapshot{Complete: true, taken: time.Now(), repos: map[string]fs.FileInfo{}, files: map[string]fs.FileInfo{}, closed: map[string]bool{}}
	filepath.WalkDir(workdir, func(p string, d os.DirEntry, err error) error {
		if time.Since(s.taken) > limit {
			s.Complete = false
			return filepath.SkipAll
		}
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				s.closed[p] = true
			}
			return nil
		}
		if repo, mark := repository(workdir, p, d); repo != "" {
			if st, err := os.Lstat(mark); err == nil {
				s.repos[repo] = st
			}
		}
		if !d.IsDir() && protected(p) {
			if st, err := d.Info(); err == nil {
				s.files[p] = st
			}
		}
		return nil
	})
	return s
}

// repository tells whether p makes a folder a git repository, and which one.
// mark is the item to recognise that repository by later.
func repository(workdir, p string, d os.DirEntry) (repo, mark string) {
	dir := filepath.Dir(p)
	switch {
	case strings.EqualFold(d.Name(), ".git"): // a folder, or a file or link naming one
		return dir, p
	case strings.EqualFold(d.Name(), "HEAD"): // a repository without a .git folder
		if strings.Contains(strings.ToLower(strings.TrimPrefix(p, workdir)), "/.git/") {
			return "", ""
		}
		for _, n := range []string{"objects", "refs"} {
			if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
				return "", ""
			}
		}
		return dir, dir
	case d.Type()&fs.ModeSymlink != 0: // a link to a repository elsewhere
		if _, err := os.Lstat(filepath.Join(p, ".git")); err == nil {
			return p, p
		}
	}
	return "", ""
}

// Since lists what is in s and was not in before: new repositories, protected
// files that appeared or changed, and folders that can no longer be read.
func (s Snapshot) Since(before Snapshot) (repos, files, closed []string) {
	for _, p := range slices.Sorted(maps.Keys(s.repos)) {
		// Using a repository changes its dates, so only its identity counts.
		if old, ok := before.repos[p]; ok && !os.SameFile(old, s.repos[p]) || !ok && before.Complete {
			repos = append(repos, p)
		}
	}
	for _, p := range slices.Sorted(maps.Keys(s.files)) {
		st, inRepo := s.files[p], func(r string) bool { return strings.HasPrefix(p, r+"/") }
		if slices.ContainsFunc(repos, inRepo) {
			continue // the repository is listed already
		}
		old, ok := before.files[p]
		if ok && (!os.SameFile(old, st) || !ctime(old).Equal(ctime(st))) || !ok && (before.Complete || ctime(st).After(before.taken)) {
			files = append(files, p)
		}
	}
	for _, p := range slices.Sorted(maps.Keys(s.closed)) {
		if !before.closed[p] {
			closed = append(closed, p)
		}
	}
	return repos, files, closed
}

// Instructions tells whether path is a file that agents take orders from. A
// change there also counts for an agent that is started without contain.
func Instructions(path string) bool {
	n := filepath.Base(path)
	return (strings.EqualFold(n, "CLAUDE.md") || strings.EqualFold(n, "AGENTS.md")) && !strings.Contains(path, "/node_modules/")
}
