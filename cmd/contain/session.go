package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"contain/internal/agent"
	"contain/internal/folder"
	"contain/internal/guard"
	"contain/internal/lock"
)

// A session looks after the files an agent may change under guard: it prepares
// them, and when the agent is gone it puts back what does not belong there.
type session struct {
	a        *app
	marker   string
	writable []string
	guard    guard.Guard
	git      *guard.GitSync
	home     *os.Root
	refused  []string
	choices  *guard.File
	made     []string // folders created only for this session
	lockFile *os.File
	undone   []string
	closed   bool
}

// record is kept on disk while an agent runs, so the next start can finish the
// job if contain was killed.
type record struct {
	Marker  string   `json:"marker"`
	Choices *saved   `json:"choices,omitempty"`
	Made    []string `json:"made,omitempty"`
}

type saved struct {
	Base    []byte `json:"base"`
	Existed bool   `json:"existed"`
}

func (a *app) state(p ...string) string {
	return a.path(append([]string{"projects", a.id}, p...)...)
}

func (a *app) choicesFile() *guard.File {
	return &guard.File{Dir: filepath.Join(a.work, ".claude"), Name: "settings.local.json", Check: guard.CheckChoices}
}

func (a *app) open(home string) (*session, error) {
	var r [16]byte
	if _, err := rand.Read(r[:]); err != nil {
		return nil, err
	}
	s := &session{a: a, marker: hex.EncodeToString(r[:])}
	s.guard.Undone = s.wasUndone
	s.guard.Stop = func() { lock.KillAll(s.marker) }

	var err error
	if s.home, err = os.OpenRoot(home); err != nil {
		return nil, err
	}
	if err := agent.WriteTools(s.home); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(a.state("session.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		say("another agent is already running in this folder, so this one cannot change git settings or save choices.")
		return s, nil
	}
	s.lockFile = f
	if err := a.recover(); err != nil {
		s.close()
		return nil, fmt.Errorf("the last session did not end cleanly, and repairing it failed: %w", err)
	}

	rec := record{Marker: s.marker}
	if a.eff.On.GitSetup && slices.Contains(a.eff.Protect, "**/.git/config") {
		if err := s.prepareGit(); err != nil {
			say("git settings stay protected this time: %v", err)
		}
	}
	if s.git == nil {
		if err := agent.RemoveGitCopy(s.home); err != nil {
			s.close()
			return nil, err
		}
	}
	if a.eff.On.RememberChoices && slices.Contains(a.eff.Protect, ".claude") {
		s.choices = s.prepare(a.choicesFile(), "saved choices", func(b []byte) error {
			if guard.CheckChoices(b, b) != "" {
				return errors.New("it cannot be read")
			}
			return nil
		})
	}
	if s.choices != nil {
		rec.Choices = &saved{s.choices.Base, s.choices.Existed}
	}
	rec.Made = s.made
	b, err := json.Marshal(rec)
	if err == nil {
		err = os.WriteFile(a.state("session.json"), b, 0o600)
	}
	if err != nil {
		s.close()
		return nil, err
	}
	if s.choices != nil {
		var c guard.Choices
		if b, err := os.ReadFile(a.state("choices.json")); err == nil {
			json.Unmarshal(b, &c)
		}
		if b, err := guard.Merge(s.choices.Base, c); err == nil && string(b) != string(s.choices.Base) {
			if err := s.choices.Set(b); err != nil {
				s.close()
				return nil, err
			}
		}
	}
	return s, nil
}

func (s *session) prepareGit() error {
	dir := filepath.Join(s.a.work, ".git")
	if ok, err := s.folder(dir); !ok {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	g := &guard.GitSync{Home: s.home, Copy: agent.GitCopy, GitDir: root, Refused: func(p string) {
		if len(s.refused) < 20 && !slices.Contains(s.refused, p) {
			s.refused = append(s.refused, p)
		}
	}}
	b, err := g.Load()
	if err == nil {
		err = agent.WriteGitShim(s.home, b)
	}
	if err != nil {
		root.Close()
		return err
	}
	s.git = g
	return nil
}

// folder makes sure dir exists. If the agent could create it, it could move in
// one it had prepared, with git hooks or Claude hooks already inside. A link or
// file, as in a git worktree, gives false: the settings are elsewhere.
func (s *session) folder(dir string) (bool, error) {
	st, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		if err = os.Mkdir(dir, 0o755); err == nil {
			s.made = append(s.made, dir)
		}
		return err == nil, err
	}
	return err == nil && st.IsDir(), err
}

// prepare opens one file to the agent, or leaves it protected and says why.
func (s *session) prepare(f *guard.File, what string, usable func([]byte) error) *guard.File {
	ok, err := s.folder(f.Dir)
	if err == nil && !ok {
		return nil
	}
	if err == nil {
		err = f.Load()
	}
	if err == nil {
		err = usable(f.Base)
	}
	if err != nil {
		say("%s stay protected this time: %v", what, err)
		return nil
	}
	s.guard.Files = append(s.guard.Files, f)
	s.writable = append(s.writable, f.Path())
	return f
}

// wasUndone keeps a copy, in case the change was the user's own.
func (s *session) wasUndone(f *guard.File, problem string, content []byte) {
	dir := s.a.state("undone")
	kept := ""
	if folder.EnsureRealDir(dir) == nil && content != nil {
		p := filepath.Join(dir, time.Now().Format("20060102-150405.000-")+f.Name)
		if os.WriteFile(p, content, 0o600) == nil {
			kept = " (copy: " + p + ")"
		}
	}
	name, _ := filepath.Rel(s.a.work, f.Path())
	s.undone = append(s.undone, fmt.Sprintf("%s: %.200q%s", name, problem, kept))
}

func (s *session) start() error {
	if s.git != nil {
		s.git.Start()
	}
	return s.guard.Start()
}

// close stops every process in the lock and settles the files. Safe to call twice.
func (s *session) close() {
	if s.closed {
		return
	}
	s.closed = true
	stopped := lock.KillAll(s.marker)
	if stopped != nil {
		say("WARNING: %v. Restart your Mac before using git in this folder.", stopped)
	}
	if err := s.guard.End(); err != nil {
		say("WARNING: could not check the project's Claude settings: %v", err)
	}
	if len(s.undone) > 0 {
		say("WARNING: undid %d changes that could have run programs outside the lock:", len(s.undone))
		for _, u := range s.undone[:min(len(s.undone), 5)] {
			fmt.Fprintln(os.Stderr, "   ", u)
		}
	}
	if s.git != nil {
		if err := s.git.End(); err != nil {
			say("some git settings were not carried over: %v", err)
		}
		s.git.GitDir.Close()
		if len(s.refused) > 0 {
			say("kept these git settings out of the project, because they could run programs or redirect your code:")
			for _, l := range s.refused {
				fmt.Fprintf(os.Stderr, "    %.200q\n", l)
			}
		}
		if added := s.git.Added(); len(added) > 0 {
			say("new git settings in this project:")
			for _, l := range added {
				fmt.Fprintln(os.Stderr, "   ", l)
			}
		}
	}
	s.home.Close()
	if s.choices != nil {
		if err := s.a.settleChoices(s.choices, s.choices.Now()); err != nil {
			say("your choices could not be saved: %v", err)
		}
	}
	for _, d := range s.made {
		os.Remove(d) // only succeeds if it is still empty
	}
	if s.lockFile != nil {
		if stopped == nil {
			os.Remove(s.a.state("session.json"))
		}
		s.lockFile.Close()
	}
}

// settleChoices moves the agent's answers into contain's own folder and puts
// the project's file back, so they never apply to Claude outside the lock.
func (a *app) settleChoices(f *guard.File, now []byte) error {
	b, err := json.MarshalIndent(guard.Extract(f.Base, now), "", "  ")
	if err != nil {
		return err
	}
	f.RemoveTemp(lock.TempSuffix)
	if err := f.Restore(); err != nil {
		return err
	}
	return os.WriteFile(a.state("choices.json"), b, 0o600)
}

func (a *app) recover() error {
	b, err := os.ReadFile(a.state("session.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var rec record
	if err := json.Unmarshal(b, &rec); err != nil || strings.Trim(rec.Marker, "0123456789abcdef") != "" || rec.Marker == "" {
		return os.Remove(a.state("session.json")) // cut off while being written: nothing had started
	}
	if err := lock.KillAll(rec.Marker); err != nil {
		return err
	}
	settle := func(f *guard.File, old *saved, done func(*guard.File, bool) error) error {
		if old == nil {
			return nil
		}
		err := f.Load()
		if err == nil {
			f.RemoveTemp(lock.TempSuffix)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		now := f.Base
		f.Base, f.Existed = old.Base, old.Existed
		if err != nil { // a link or other surprise
			return f.Restore()
		}
		if f.Check(old.Base, now) != "" {
			say("undid a change to %s left by the last session, which was cut off", f.Path())
			return f.Restore()
		}
		return done(f, len(now) > 0)
	}
	c := a.choicesFile()
	err = settle(c, rec.Choices, func(f *guard.File, any bool) error {
		if !any {
			return nil
		}
		return a.settleChoices(f, f.Now())
	})
	if err != nil {
		return err
	}
	for _, d := range rec.Made {
		if filepath.Dir(d) == a.work {
			os.Remove(d)
		}
	}
	return os.Remove(a.state("session.json"))
}
