package agent

import (
	_ "embed"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"
)

// GitIdentityFile is read by git as the lowest-priority settings, so a name set
// in the project itself still wins.
const GitIdentityFile = ".contain-gitconfig"

// FindGit returns the installed git, or "".
func FindGit() string {
	git, err := exec.LookPath("git")
	if err != nil {
		return ""
	}
	if git == "/usr/bin/git" { // without developer tools this would open an installer
		if exec.Command("/usr/bin/xcode-select", "-p").Run() != nil {
			return ""
		}
	}
	return git
}

// GitIdentity returns the user's own git name and email.
func GitIdentity() (name, email string) {
	git := FindGit()
	if git == "" {
		return
	}
	get := func(k string) string {
		c := exec.Command(git, "config", "--global", "--get", k)
		c.Dir = "/" // never inside the project, whose settings the agent may have written
		b, _ := c.Output()
		return strings.TrimSpace(string(b))
	}
	return get("user.name"), get("user.email")
}

func WriteGitIdentity(home, name, email, more string) error {
	h, err := os.OpenRoot(home)
	if err != nil {
		return err
	}
	defer h.Close()
	quote := func(s string) string {
		s = strings.Map(func(r rune) rune {
			if r < 0x20 {
				return -1
			}
			return r
		}, s)
		return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
	}
	text := "# written by contain\n"
	if name != "" || email != "" {
		text += "[user]\n"
	}
	if name != "" {
		text += "\tname = " + quote(name) + "\n"
	}
	if email != "" {
		text += "\temail = " + quote(email) + "\n"
	}
	return writeAtomic(h, GitIdentityFile, []byte(text+more), time.Time{})
}

// Paths inside the agent's home.
const (
	BinDir  = ".contain-bin"
	gitCopy = ".contain-git"
	GitCopy = gitCopy + "/.git/config"
)

//go:embed gitshim.sh
var gitShim []byte

//go:embed brew.sh
var brew []byte

//go:embed tools.sh
var tools []byte

// WriteTools puts small commands in the agent's home, ahead of the normal ones.
// Everything here only runs inside the lock.
func WriteTools(h *os.Root) error {
	if err := h.RemoveAll(BinDir); err != nil {
		return err
	}
	if err := h.Mkdir(BinDir, 0o700); err != nil {
		return err
	}
	for _, n := range []string{"open", "ps", "pgrep", "pkill", "killall", "lsof"} {
		if err := writeProgram(h, BinDir+"/"+n, tools); err != nil {
			return err
		}
	}
	if err := writeProgram(h, BinDir+"/brew", brew); err != nil {
		return err
	}
	if err := writeProgram(h, BinDir+"/git", gitShim); err != nil {
		return err
	}
	// Login shells reorder PATH; put it back.
	for _, f := range []string{".zprofile", ".bash_profile"} {
		if err := writeOnce(h, f, "export PATH=\"$CONTAIN_PATH\"\n"); err != nil {
			return err
		}
	}
	return nil
}

func writeProgram(h *os.Root, name string, b []byte) error {
	if err := writeAtomic(h, name, b, time.Time{}); err != nil {
		return err
	}
	return h.Chmod(name, 0o700)
}

func writeOnce(h *os.Root, name, text string) error {
	if _, err := h.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return writeAtomic(h, name, []byte(text), time.Time{})
}

// WriteGitCopy makes the git command in BinDir work on a copy of the project's
// git settings, in sessions with CONTAIN_GIT. In others it is the normal git.
func WriteGitCopy(h *os.Root, config []byte) error {
	if err := RemoveGitCopy(h); err != nil {
		return err
	}
	for _, d := range []string{gitCopy, gitCopy + "/.git"} {
		if err := h.Mkdir(d, 0o700); err != nil {
			return err
		}
	}
	return writeAtomic(h, GitCopy, config, time.Time{})
}

func RemoveGitCopy(h *os.Root) error { return h.RemoveAll(gitCopy) }

const notesMark = "<!-- written by contain; delete this line to keep your own version -->"

// WriteNotes tells Claude what is different here, so it does not waste time
// finding out. It is advice only; the lock does not depend on it.
func WriteNotes(h *os.Root, more string) error {
	const name = ".claude/CLAUDE.md"
	if b, _, err := readRegular(h, name); err == nil && !strings.HasPrefix(string(b), notesMark) {
		return nil
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return writeAtomic(h, name, []byte(notesMark+`
# You are running inside contain

Only the project folder, your home folder and $TMPDIR can be written.

- Dev servers and tests on localhost work normally. Ports used by the user's
  other programs, and database ports, are blocked. If you need one, ask the user
  to run "contain port <number>" and restart.
- "ps", "pgrep", "pkill", "lsof -i :PORT" and "open http://localhost:PORT" work,
  for processes you started. "open" asks the user first.
- New sites ask the user for approval. If one is refused, do not retry it.
- Some secret files such as .env may be hidden. If you need one, ask the user to
  run "contain show <file>" and restart.
- contain.toml holds this project's contain settings. You can read it, but only the
  user can change it. If the project needs another setting, suggest the lines.
- git works in the project folder, but a new repository in a folder inside it is
  blocked. If one is needed, ask the user to make it in a normal terminal.
- The user may have made some files read-only. If changing one is refused, do not
  work around it. Tell the user what you wanted to change.
`+more), time.Time{})
}
