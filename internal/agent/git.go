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

// GitIdentity returns the user's own git name and email.
func GitIdentity() (name, email string) {
	git, err := exec.LookPath("git")
	if err != nil {
		return
	}
	if git == "/usr/bin/git" { // without developer tools this would open an installer
		if exec.Command("/usr/bin/xcode-select", "-p").Run() != nil {
			return
		}
	}
	get := func(k string) string {
		c := exec.Command(git, "config", "--global", "--get", k)
		c.Dir = "/" // never inside the project, whose settings the agent may have written
		b, _ := c.Output()
		return strings.TrimSpace(string(b))
	}
	return get("user.name"), get("user.email")
}

func WriteGitIdentity(home, name, email string) error {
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
	return writeAtomic(h, GitIdentityFile, []byte(text), time.Time{})
}

// Paths inside the agent's home.
const (
	BinDir  = ".contain-bin"
	gitCopy = ".contain-git"
	GitCopy = gitCopy + "/.git/config"
)

//go:embed gitshim.sh
var gitShim []byte

// WriteGitShim puts a git command in the agent's home that works on a copy of
// the project's git settings. Everything written here is only used inside the lock.
func WriteGitShim(h *os.Root, config []byte) error {
	if err := h.RemoveAll(gitCopy); err != nil {
		return err
	}
	for _, d := range []string{BinDir, gitCopy, gitCopy + "/.git"} {
		if err := h.Mkdir(d, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	if err := writeAtomic(h, GitCopy, config, time.Time{}); err != nil {
		return err
	}
	if err := writeAtomic(h, BinDir+"/git", gitShim, time.Time{}); err != nil {
		return err
	}
	if err := h.Chmod(BinDir+"/git", 0o700); err != nil {
		return err
	}
	// Login shells reorder PATH; put the folder back in front.
	for _, f := range []string{".zprofile", ".bash_profile"} {
		if _, err := h.Lstat(f); errors.Is(err, os.ErrNotExist) {
			if err := writeAtomic(h, f, []byte("export PATH=\"$HOME/"+BinDir+":$PATH\"\n"), time.Time{}); err != nil {
				return err
			}
		}
	}
	return nil
}

// RemoveGitShim is used when the feature is off.
func RemoveGitShim(h *os.Root) error {
	return errors.Join(h.RemoveAll(gitCopy), h.RemoveAll(BinDir))
}
