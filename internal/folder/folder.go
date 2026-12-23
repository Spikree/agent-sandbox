// Package folder decides which folders may ever be shared with an agent.
package folder

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unsafe"
)

const fGetPath = 50 // F_GETPATH from <fcntl.h>

// Canonical returns the path exactly as the kernel spells it: symlinks resolved
// and upper/lower case as stored on disk. Seatbelt compares against this form.
func Canonical(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	var buf [1024]byte
	if _, _, e := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), fGetPath, uintptr(unsafe.Pointer(&buf[0]))); e != 0 {
		return "", fmt.Errorf("cannot resolve %s: %w", p, e)
	}
	n := bytes.IndexByte(buf[:], 0)
	if n <= 0 {
		return "", fmt.Errorf("cannot resolve %s", p)
	}
	return string(buf[:n]), nil
}

// Inside reports whether child is parent or lies below it. macOS disks usually
// ignore case, so this does too: it is only used to refuse things.
func Inside(parent, child string) bool {
	parent, child = strings.ToLower(parent), strings.ToLower(child)
	return child == parent || strings.HasPrefix(child, strings.TrimSuffix(parent, "/")+"/")
}

// Folders directly in the home folder that hold passwords, keys or app data.
var secretInHome = []string{
	"Library", ".ssh", ".gnupg", ".aws", ".azure", ".config", ".kube", ".docker", ".contain",
	".claude", ".codex", ".password-store", ".mozilla", ".local",
}

var systemRoots = []string{
	"/System", "/Library", "/Applications", "/usr", "/bin", "/sbin", "/dev", "/cores", "/opt",
	"/private/etc", "/private/var/db", "/private/var/root",
}

// Check returns the canonical form of dir, or an error if sharing it would
// expose more than a project. home and dataDir must be canonical.
func Check(dir, home, dataDir string) (string, error) {
	p, err := Canonical(dir)
	if err != nil {
		return "", err
	}
	st, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if !st.IsDir() {
		return "", fmt.Errorf("%s is not a folder", p)
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f || r == '"' || r == '\\' {
			return "", fmt.Errorf("folder name %q contains a character contain does not support", p)
		}
	}
	refuse := func(why string) (string, error) { return "", fmt.Errorf("refusing to share %s: %s", p, why) }
	if Inside(p, home) {
		return refuse("it contains your whole home folder. Use a project folder instead")
	}
	if Inside(p, dataDir) || Inside(dataDir, p) {
		return refuse("it holds contain's own settings")
	}
	if strings.Count(p, "/") < 2 || p == "/private/tmp" || p == "/private/var" || p == "/private/var/folders" {
		return refuse("it is a system-wide folder. Use a project folder instead")
	}
	for _, s := range systemRoots {
		if Inside(s, p) {
			return refuse("it is a system folder")
		}
	}
	for _, s := range secretInHome {
		if Inside(filepath.Join(home, s), p) {
			return refuse("~/" + s + " can hold passwords or keys")
		}
	}
	return p, nil
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// ID is a short, stable, filesystem-safe name for a project folder.
func ID(p string) string {
	sum := sha256.Sum256([]byte(p))
	name := strings.Trim(unsafeName.ReplaceAllString(filepath.Base(p), "-"), "-")
	if len(name) > 24 {
		name = name[:24]
	}
	return name + "-" + hex.EncodeToString(sum[:5])
}

// EnsureRealDir creates dir if needed and refuses anything that is not a plain
// folder at exactly that path. The agent can write near some of these folders;
// a planted symlink must never redirect the lock somewhere else.
func EnsureRealDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	c, err := Canonical(dir)
	if err != nil {
		return err
	}
	if c != dir {
		return fmt.Errorf("%s has been replaced by a link to %s; refusing to continue", dir, c)
	}
	return nil
}
