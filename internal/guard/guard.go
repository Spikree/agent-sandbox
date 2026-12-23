// Package guard handles, from outside the lock, the few project files that an
// agent has good reasons to change even though other programs act on them.
//
// Git settings go through a private copy (GitSync). Claude's saved choices have
// to be written in place, so Guard watches that file and undoes anything else.
package guard

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"syscall"
	"time"
)

const (
	maxFile  = 1 << 20
	maxUndos = 3 // then the agent is stopped: it is trying to win a race
)

type File struct {
	Dir, Name string                        // Dir must be a folder the agent cannot move
	Check     func(base, now []byte) string // names the problem, or ""
	Base      []byte                        // content before the agent started
	Existed   bool

	good  []byte // last accepted content
	exist bool   // whether good was ever a real file
	root  *os.Root
}

type Guard struct {
	Files  []*File
	Undone func(f *File, problem string, content []byte)
	Stop   func() // called when the agent keeps trying

	mu    sync.Mutex
	undos int
	quit  chan struct{}
	done  chan struct{}
}

func (f *File) Path() string { return filepath.Join(f.Dir, f.Name) }

// read refuses links, pipes and files that also exist under another name.
func (f *File) read() ([]byte, string, error) {
	h, err := f.root.OpenFile(f.Name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		if _, lerr := f.root.Lstat(f.Name); errors.Is(lerr, os.ErrNotExist) {
			return nil, "", os.ErrNotExist
		}
	}
	if err != nil {
		return nil, "not an ordinary file", nil
	}
	defer h.Close()
	st, err := h.Stat()
	if err != nil {
		return nil, "unreadable", nil
	}
	if s, ok := st.Sys().(*syscall.Stat_t); !st.Mode().IsRegular() || !ok || s.Nlink != 1 || st.Size() > maxFile {
		return nil, "not an ordinary file", nil
	}
	b, err := io.ReadAll(io.LimitReader(h, maxFile+1))
	if err != nil || len(b) > maxFile {
		return nil, "unreadable", nil
	}
	return b, "", nil
}

func (f *File) write(b []byte) error {
	var r [8]byte
	rand.Read(r[:])
	tmp := f.Name + ".contain-" + hex.EncodeToString(r[:])
	h, err := f.root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = h.Write(b)
	if cerr := h.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = f.root.Rename(tmp, f.Name)
	}
	if err != nil {
		f.root.Remove(tmp)
	}
	return err
}

func (f *File) put(b []byte, exists bool) error {
	if exists {
		return f.write(b)
	}
	if err := f.root.RemoveAll(f.Name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Load reads the starting content.
func (f *File) Load() error {
	var err error
	if f.root, err = os.OpenRoot(f.Dir); err != nil {
		return err
	}
	b, problem, err := f.read()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if problem != "" {
		return fmt.Errorf("%s is %s", f.Path(), problem)
	}
	f.Base, f.Existed, f.good, f.exist = b, true, b, true
	return nil
}

// Set replaces the content before the agent starts.
func (f *File) Set(b []byte) error {
	if err := f.write(b); err != nil {
		return err
	}
	f.good, f.exist = b, true
	return nil
}

func (g *Guard) check(f *File) error {
	b, problem, err := f.read()
	if err != nil || problem == "" && f.exist && bytes.Equal(b, f.good) {
		return nil // missing is harmless; the end of the session deals with it
	}
	if problem == "" {
		if problem = f.Check(f.Base, b); problem == "" {
			f.good, f.exist = b, true
			return nil
		}
	}
	err = f.put(f.good, f.exist)
	g.undos++
	if g.Undone != nil {
		g.Undone(f, problem, b)
	}
	if (err != nil || g.undos >= maxUndos) && g.Stop != nil {
		g.Stop()
	}
	return err
}

func (g *Guard) checkAll() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	var errs []error
	for _, f := range g.Files {
		errs = append(errs, g.check(f))
	}
	return errors.Join(errs...)
}

// Start watches until End. macOS reports changes at once; the short timer is a
// second line of defence.
func (g *Guard) Start() error {
	g.quit, g.done = make(chan struct{}), make(chan struct{})
	kq, err := syscall.Kqueue()
	if err != nil {
		return err
	}
	syscall.CloseOnExec(kq)
	const flags = syscall.NOTE_WRITE | syscall.NOTE_EXTEND | syscall.NOTE_DELETE | syscall.NOTE_RENAME | syscall.NOTE_LINK | syscall.NOTE_ATTRIB
	const evtOnly = 0x8000 // O_EVTONLY
	watch := func(path string) int {
		fd, err := syscall.Open(path, evtOnly|syscall.O_CLOEXEC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return -1
		}
		ev := syscall.Kevent_t{Ident: uint64(fd), Filter: syscall.EVFILT_VNODE, Flags: syscall.EV_ADD | syscall.EV_CLEAR, Fflags: flags}
		syscall.Kevent(kq, []syscall.Kevent_t{ev}, nil, nil)
		return fd
	}
	dirs, open := []int{}, make([]int, len(g.Files))
	for i, f := range g.Files {
		dirs = append(dirs, watch(f.Dir))
		open[i] = watch(f.Path())
	}
	go func() {
		defer close(g.done)
		defer func() {
			for _, fd := range append(dirs, open...) {
				if fd >= 0 {
					syscall.Close(fd)
				}
			}
			syscall.Close(kq)
		}()
		events := make([]syscall.Kevent_t, 16)
		for {
			select {
			case <-g.quit:
				return
			default:
			}
			wait := syscall.NsecToTimespec(int64(50 * time.Millisecond))
			n, _ := syscall.Kevent(kq, nil, events, &wait)
			g.checkAll()
			if n > 0 { // the file may be a new one now; watch that and look again
				for i, f := range g.Files {
					if open[i] >= 0 {
						syscall.Close(open[i])
					}
					open[i] = watch(f.Path())
				}
				g.checkAll()
			}
		}
	}()
	return nil
}

// End stops watching and checks one last time. Every process in the lock must
// have been stopped before.
func (g *Guard) End() error {
	if g.quit != nil {
		close(g.quit)
		<-g.done
	}
	return g.checkAll()
}

// Now returns the last accepted content.
func (f *File) Now() []byte { return f.good }

// Restore puts the starting content back.
func (f *File) Restore() error { return f.put(f.Base, f.Existed) }

// RemoveTemp deletes temporary files left beside the file.
func (f *File) RemoveTemp(suffix string) {
	re := regexp.MustCompile("^" + regexp.QuoteMeta(f.Name) + suffix + "$")
	d, err := f.root.Open(".")
	if err != nil {
		return
	}
	defer d.Close()
	names, _ := d.Readdirnames(-1)
	for _, n := range names {
		if re.MatchString(n) {
			f.root.RemoveAll(n)
		}
	}
}
