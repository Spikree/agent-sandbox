package lock

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
)

// A file can have several names (hard links), and the rules go by name. The
// agent cannot add a name to a protected or hidden file, but it may have done so
// before the file was protected.

// Names are other names of files that a rule covers.
type Names struct {
	Protected, Hidden []string
	Lost              []string // covered files with a name that may be in a folder contain cannot open
}

// OtherNames looks for them wherever the agent can write. Elsewhere it cannot
// use them.
func (s Spec) OtherNames() (Names, error) {
	var out Names
	protect, err := Matcher(s.Workdir, s.Protect)
	if err != nil {
		return out, err
	}
	hide, err := Matcher(s.Workdir, s.Hide)
	if err != nil {
		return out, err
	}
	show, err := Matcher(s.Workdir, s.Show)
	if err != nil {
		return out, err
	}
	hidden := func(p string) bool { return hide(p) && !show(p) }
	protected := func(p string) bool { return protect(p) && !slices.Contains(s.Writable, p) }

	type id struct {
		dev int32
		ino uint64
	}
	type file struct {
		path              string
		protected, hidden bool
		names             int // not seen yet
	}
	files := map[id]*file{}
	closed := false
	stat := func(d fs.DirEntry) *syscall.Stat_t {
		i, err := d.Info()
		if err == nil && i.Mode().IsRegular() {
			return i.Sys().(*syscall.Stat_t)
		}
		closed = closed || err != nil && !errors.Is(err, fs.ErrNotExist)
		return nil
	}
	filepath.WalkDir(s.Workdir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if a, b := protected(p), hidden(p); a || b {
			if st := stat(d); st != nil && st.Nlink > 1 {
				k := id{st.Dev, st.Ino}
				if files[k] == nil {
					files[k] = &file{path: p, names: int(st.Nlink)}
				}
				files[k].protected, files[k].hidden = files[k].protected || a, files[k].hidden || b
			}
		}
		return nil
	})
	if len(files) == 0 {
		return out, nil
	}
	for _, dir := range slices.Concat([]string{s.Workdir, s.Home, s.Tmp}, s.Shared) {
		filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				// The agent can open a folder again only if it is the user's own.
				if i, err := os.Lstat(p); err == nil && i.Sys().(*syscall.Stat_t).Uid == uint32(os.Getuid()) {
					closed = true
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			st := stat(d)
			if st == nil || st.Nlink < 2 {
				return nil
			}
			f := files[id{st.Dev, st.Ino}]
			if f == nil {
				return nil
			}
			f.names--
			if f.protected && !protected(p) {
				out.Protected = append(out.Protected, p)
			}
			if f.hidden && !hidden(p) {
				out.Hidden = append(out.Hidden, p)
			}
			return nil
		})
	}
	for _, f := range files {
		if closed && f.names > 0 {
			out.Lost = append(out.Lost, f.path)
		}
	}
	slices.Sort(out.Lost)
	return out, nil
}
