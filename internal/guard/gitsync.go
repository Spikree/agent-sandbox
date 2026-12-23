package guard

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
)

// GitSync lets git work inside the lock although .git/config itself is locked.
//
// Inside, git is pointed at a private copy of the config (see the git script in
// agent/gitshim.sh). GitSync reads that copy from outside, and carries lines
// that pass CheckGit over to the real file. The real file therefore never holds
// a dangerous setting, not even for a moment, and there is no race to win.
type GitSync struct {
	Home    *os.Root // the agent's home: everything in it is untrusted
	Copy    string   // path of the private config in Home
	GitDir  *os.Root // the project's .git, which the agent cannot move
	Refused func(problem string)

	base   []byte // the real config when the session started
	synced []byte // what we last read from or wrote to the real file
	seen   []byte
	mu     sync.Mutex
	quit   chan struct{}
	done   chan struct{}
}

func readPlain(r *os.Root, name string) ([]byte, error) {
	f, err := r.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > maxFile {
		return nil, errors.New("not an ordinary file")
	}
	return io.ReadAll(io.LimitReader(f, maxFile))
}

// Load reads the real config, which may not exist yet.
func (g *GitSync) Load() ([]byte, error) {
	b, err := readPlain(g.GitDir, "config")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	g.base, g.synced, g.seen = b, b, b
	return b, GitUsable(b)
}

// Step carries over what is new. It returns an error only if the real file
// could not be read or written.
func (g *GitSync) Step() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	now, err := readPlain(g.Home, g.Copy)
	if err != nil || bytes.Equal(now, g.seen) {
		return nil
	}
	if p := CheckGit(g.base, now); p != "" {
		g.seen = now
		if g.Refused != nil {
			g.Refused(p)
		}
		return nil
	}
	real, err := readPlain(g.GitDir, "config")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	next := now
	if !bytes.Equal(real, g.synced) { // changed outside meanwhile: only add to it
		next = appendGit(real, AddedGit(g.base, now))
	}
	if !bytes.Equal(next, real) {
		// The same lock file git uses, so this never collides with git outside.
		f, err := g.GitDir.OpenFile("config.lock", os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0o644)
		if err != nil {
			return err // try again at the next step
		}
		_, err = f.Write(next)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		// The agent can write in .git, so make sure this is still our text.
		if err == nil {
			if b, rerr := readPlain(g.GitDir, "config.lock"); rerr != nil || !bytes.Equal(b, next) {
				err = errors.New("the new settings were tampered with")
			}
		}
		if err == nil {
			err = g.GitDir.Rename("config.lock", "config")
		}
		if err != nil {
			g.GitDir.Remove("config.lock")
			return err
		}
	}
	g.synced, g.seen = next, now
	return nil
}

func appendGit(real []byte, added []string) []byte {
	have := map[string]bool{}
	section := ""
	for _, l := range lines(real) {
		if isHeader(l) {
			section = l
		}
		have[section+" "+l] = true
	}
	var b strings.Builder
	b.Write(real)
	if len(real) > 0 && !bytes.HasSuffix(real, []byte("\n")) {
		b.WriteByte('\n')
	}
	section = ""
	for _, a := range added {
		if have[a] {
			continue
		}
		i := strings.Index(a, "] ") + 1
		if a[:i] != section {
			section = a[:i]
			b.WriteString(section + "\n")
		}
		b.WriteString("\t" + a[i+1:] + "\n")
	}
	return []byte(b.String())
}

func (g *GitSync) Start() {
	g.quit, g.done = make(chan struct{}), make(chan struct{})
	go func() {
		defer close(g.done)
		for {
			select {
			case <-g.quit:
				return
			case <-time.After(150 * time.Millisecond):
				g.Step()
			}
		}
	}()
}

func (g *GitSync) End() error {
	if g.quit != nil {
		close(g.quit)
		<-g.done
	}
	return g.Step()
}

func (g *GitSync) Added() []string { return AddedGit(g.base, g.synced) }
