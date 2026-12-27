package history

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/gob"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// store is contain's own way of keeping contents:
//
//	files/ab/cdef...   one copy of every version of every file, named by its hash
//	states/<id>        the list of paths of one state, and which version each has
//	known              dates and hashes of the last save, so that a file that has
//	                   not changed since is not read again
//
// On an APFS disk a copy shares its space with the original until one of them
// changes.
type store struct{ dir, work string }

// stamp changes whenever a file does. A program cannot set the ctime in it.
type stamp struct {
	Ino                uint64
	Size, Mtime, Ctime int64
	Hash               string
}

func NewStore(dir, work string) (Store, error) {
	s := store{dir, work}
	for i := range 256 {
		if err := os.MkdirAll(filepath.Join(dir, "files", fmt.Sprintf("%02x", i)), 0o700); err != nil {
			return nil, err
		}
	}
	return s, os.MkdirAll(filepath.Join(dir, "states"), 0o700)
}

func (s store) file(hash string) string {
	return filepath.Join(s.dir, "files", hash[:2], hash[2:])
}
func (s store) state(id string) string { return filepath.Join(s.dir, "states", id) }

func (s store) known() map[string]stamp {
	m := map[string]stamp{}
	if f, err := os.Open(filepath.Join(s.dir, "known")); err == nil {
		defer f.Close()
		if gob.NewDecoder(bufio.NewReader(f)).Decode(&m) != nil {
			return map[string]stamp{} // everything is read again
		}
	}
	return m
}

func (s store) remember(m map[string]stamp) error {
	return replace(filepath.Join(s.dir, "known"), flush, func(w io.Writer) error { return gob.NewEncoder(w).Encode(m) })
}

// flush hands a file to the disk, but does not wait until the disk itself is
// done with it as Sync does. That would take too long for every single file; one
// Sync after them covers them all.
func flush(f *os.File) error { return unix.Fsync(int(f.Fd())) }

// replace writes a file so that it is either the old or the complete new one.
func replace(path string, sync func(*os.File) error, write func(io.Writer) error) error {
	f, err := os.OpenFile(path+".new", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	b := bufio.NewWriter(f)
	if err := errors.Join(write(b), b.Flush(), sync(f), f.Close()); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

func (s store) Save(entries []Entry) (string, error) {
	root, err := os.OpenRoot(s.work)
	if err != nil {
		return "", err
	}
	defer root.Close()
	old, now := s.known(), make(map[string]stamp, len(entries))
	type job struct {
		path string
		stamp
		flags uint32
	}
	var jobs []job
	for _, e := range entries {
		if !e.Info.Mode().IsRegular() {
			continue
		}
		st := e.Info.Sys().(*syscall.Stat_t)
		k := stamp{st.Ino, st.Size, st.Mtimespec.Nano(), st.Ctimespec.Nano(), ""}
		o := old[e.Path]
		if k.Hash = o.Hash; k == o {
			now[e.Path] = k
			continue
		}
		jobs = append(jobs, job{e.Path, k, st.Flags})
	}
	todo := make(chan int)
	errs := make([]error, len(jobs))
	var wg sync.WaitGroup
	for w := range min(8, len(jobs)) {
		wg.Go(func() {
			tmp := filepath.Join(s.dir, "new"+strconv.Itoa(w))
			for i := range todo {
				jobs[i].Hash, errs[i] = s.keep(root, jobs[i].path, tmp, jobs[i].flags)
			}
		})
	}
	for i := range jobs {
		todo <- i
	}
	close(todo)
	wg.Wait()
	for i, j := range jobs {
		if errs[i] == nil {
			now[j.path] = j.stamp
		} else if !errors.Is(errs[i], fs.ErrNotExist) { // gone since the scan
			return "", fmt.Errorf("%q: %w", j.path, errs[i])
		}
	}

	var b bytes.Buffer
	for _, e := range entries {
		var v string
		switch m := e.Info.Mode(); {
		case m.IsDir():
			v = Folder
		case m.IsRegular():
			k, ok := now[e.Path]
			if !ok {
				continue
			}
			v = fmt.Sprintf("%03o %s", m.Perm(), k.Hash)
		default:
			t, err := root.Readlink(e.Path)
			if err != nil {
				continue
			}
			v = "link " + t
		}
		fmt.Fprintf(&b, "%q %q\n", e.Path, v)
	}
	sum := sha256.Sum256(b.Bytes())
	id := hex.EncodeToString(sum[:])
	if _, err := os.Stat(s.state(id)); err != nil {
		if err := replace(s.state(id), flush, func(w io.Writer) error {
			z, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
			_, err := z.Write(b.Bytes())
			return errors.Join(err, z.Close())
		}); err != nil {
			return "", err
		}
	}
	if len(jobs) == 0 && len(now) == len(old) {
		return id, nil
	}
	return id, s.remember(now)
}

// keep copies one file into the store and returns its hash. The hash is taken
// from the copy, which nobody else can change.
func (s store) keep(root *os.Root, path, tmp string, flags uint32) (string, error) {
	f, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return "", fs.ErrNotExist
	}
	os.Remove(tmp)
	// A locked file would give a copy that cannot be moved.
	if flags&(unix.UF_IMMUTABLE|unix.UF_APPEND) != 0 || unix.Fclonefileat(int(f.Fd()), unix.AT_FDCWD, tmp, 0) != nil {
		if err := copyTo(tmp, f); err != nil {
			return "", err
		}
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return "", err
	}
	c, err := os.Open(tmp)
	if err != nil {
		return "", err
	}
	defer c.Close()
	hash, err := hashOf(c)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(s.file(hash)); err == nil {
		return hash, os.Remove(tmp)
	}
	if err := flush(c); err != nil {
		return "", err
	}
	return hash, os.Rename(tmp, s.file(hash))
}

func copyTo(path string, r io.Reader) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	return errors.Join(err, f.Close())
}

func (s store) Load(id string) (map[string]string, error) {
	f, err := os.Open(s.state(id))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(z)
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	for l := range strings.Lines(string(b)) {
		q, err := strconv.QuotedPrefix(l)
		if err != nil {
			return nil, err
		}
		p, err1 := strconv.Unquote(q)
		v, err2 := strconv.Unquote(strings.TrimSpace(l[len(q):]))
		if err := errors.Join(err1, err2); err != nil {
			return nil, err
		}
		m[p] = v
	}
	return m, nil
}

func (s store) Write(id string, paths []string, temp string) error {
	m, err := s.Load(id)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(s.work)
	if err != nil {
		return err
	}
	defer root.Close()
	var errs []error
	for _, p := range paths {
		if err := s.put(root, p, m[p], temp); err != nil {
			errs = append(errs, fmt.Errorf("%q: %w", p, err))
		}
	}
	return errors.Join(errs...)
}

// put makes path what v says. The caller has checked that no link is on the way.
func (s store) put(root *os.Root, path, v, temp string) error {
	if v == Folder {
		if st, err := root.Lstat(path); err == nil && !st.IsDir() {
			if err := root.Remove(path); err != nil {
				return err
			}
		}
		return root.MkdirAll(path, 0o755)
	}
	dir, name := filepath.Split(path)
	dir = filepath.Clean("./" + dir)
	if err := root.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// Write beside it and move it into place, so that an interruption never
	// leaves half a file, and other names of the old file are not affected.
	at := filepath.Join(dir, temp)
	defer root.Remove(at) // is gone if all went well
	if t, ok := strings.CutPrefix(v, "link "); ok {
		return errors.Join(root.Symlink(t, at), root.Rename(at, filepath.Join(dir, name)))
	}
	mode, hash, _ := strings.Cut(v, " ")
	perm, err := strconv.ParseUint(mode, 8, 9)
	if err != nil || len(hash) != 64 {
		return fmt.Errorf("not understood: %q", v)
	}
	src, err := os.Open(s.file(hash))
	if err != nil {
		return err
	}
	defer src.Close()
	d, err := root.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	if unix.Fclonefileat(int(src.Fd()), int(d.Fd()), temp, 0) != nil {
		f, err := root.OpenFile(at, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, src)
		if err := errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	f, err := root.Open(at)
	if err != nil {
		return err
	}
	defer f.Close()
	if got, err := hashOf(f); err != nil || got != hash {
		return errors.Join(err, errors.New("the saved copy is damaged"))
	}
	now := time.Now() // so that build tools notice
	return errors.Join(root.Chtimes(at, now, now), root.Chmod(at, fs.FileMode(perm)), flush(f), root.Rename(at, filepath.Join(dir, name)))
}

func hashOf(r io.Reader) (string, error) {
	h := sha256.New()
	_, err := io.Copy(h, r)
	return hex.EncodeToString(h.Sum(nil)), err
}

func (s store) Prune(keep []string) error {
	used := map[string]bool{}
	for _, id := range keep {
		m, err := s.Load(id)
		if err != nil {
			return err
		}
		for _, v := range m {
			if _, hash, ok := strings.Cut(v, " "); ok {
				used[hash] = true
			}
		}
	}
	// First forget, then delete: the other way round, a later save could take a
	// file for kept that is gone.
	known := s.known()
	maps.DeleteFunc(known, func(_ string, k stamp) bool { return !used[k.Hash] })
	if err := s.remember(known); err != nil {
		return err
	}
	states, err := os.ReadDir(filepath.Join(s.dir, "states"))
	if err != nil {
		return err
	}
	for _, d := range states {
		if !slices.Contains(keep, d.Name()) {
			if err := os.Remove(s.state(d.Name())); err != nil {
				return err
			}
		}
	}
	for i := range 256 {
		sub := fmt.Sprintf("%02x", i)
		list, err := os.ReadDir(filepath.Join(s.dir, "files", sub))
		if err != nil {
			return err
		}
		for _, d := range list {
			if !used[sub+d.Name()] {
				if err := os.Remove(filepath.Join(s.dir, "files", sub, d.Name())); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
