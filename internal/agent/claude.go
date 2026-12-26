// Package agent knows what each supported agent needs in order to run.
package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"contain/internal/folder"
)

// Sites Claude Code cannot work without: the model, and renewing the login.
var ClaudeSites = []string{"api.anthropic.com:443", "platform.claude.com:443"}

// Claude finds the installed program and the folder it needs to read.
func Claude() (bin, programs string, err error) {
	p, err := exec.LookPath("claude")
	if err != nil {
		return "", "", errors.New("Claude Code is not installed (no \"claude\" command found)")
	}
	if bin, err = folder.Canonical(p); err != nil {
		return "", "", err
	}
	if i := strings.Index(bin, ".app/Contents/"); i > 0 {
		return bin, bin[:i+4], nil
	}
	f, err := os.Open(bin)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	var magic [4]byte
	io.ReadFull(f, magic[:])
	if magic == [4]byte{0xcf, 0xfa, 0xed, 0xfe} || magic == [4]byte{0xca, 0xfe, 0xba, 0xbe} {
		return bin, bin, nil // one self-contained program: share that file only
	}
	return "", "", fmt.Errorf("%s is not the native version of Claude Code, which contain needs. See https://code.claude.com/docs/en/setup", bin)
}

func ClaudeEnv(tmp string) []string {
	return []string{
		"CLAUDE_CODE_TMPDIR=" + tmp,
		"DISABLE_AUTOUPDATER=1",
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", // a courtesy; the proxy is what enforces it
	}
}

// Each project gets its own home, so an agent in one project cannot read the
// conversations of another or leave instructions there. Only the login is
// carried between them, through the shared folder.
//
// Files in home were written by the agent. They are opened through os.Root,
// which refuses links that lead out of home, and checked before being kept.
const (
	credFile = ".claude/.credentials.json"
	confFile = ".claude.json"
	maxLogin = 1 << 20
)

// Settings that make up "being logged in". Everything else in Claude's own
// settings, such as tool servers and hooks, stays in its project.
var loginKeys = []string{"oauthAccount", "hasCompletedOnboarding", "lastOnboardingVersion", "theme", "userID"}

func readRegular(root *os.Root, name string) ([]byte, time.Time, error) {
	st, err := root.Lstat(name)
	if err != nil {
		return nil, time.Time{}, err
	}
	if !st.Mode().IsRegular() || st.Size() > maxLogin {
		return nil, time.Time{}, fmt.Errorf("%s is not an ordinary file", name)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxLogin))
	return b, st.ModTime(), err
}

func writeAtomic(root *os.Root, name string, b []byte, at time.Time) error {
	tmp := name + ".contain-new"
	root.Remove(tmp)
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if !at.IsZero() {
		root.Chtimes(tmp, at, at)
	}
	return root.Rename(tmp, name)
}

func jsonObject(b []byte) (map[string]json.RawMessage, error) {
	m := map[string]json.RawMessage{}
	return m, json.Unmarshal(b, &m)
}

// LoginIn copies the shared login into a project's home if it is newer.
func LoginIn(shared, home, notes string) error {
	return withRoots(shared, home, func(s, h *os.Root) error {
		if err := h.Mkdir(".claude", 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if b, at, err := readRegular(s, "credentials.json"); err == nil {
			if _, have, err := readRegular(h, credFile); err != nil || have.Before(at) {
				if err := writeAtomic(h, credFile, b, at); err != nil {
					return err
				}
			}
		}
		if err := WriteNotes(h, notes); err != nil {
			return err
		}
		b, _, err := readRegular(s, "profile.json")
		if err != nil {
			return nil // not logged in yet
		}
		login, err := jsonObject(b)
		if err != nil {
			return err
		}
		conf := map[string]json.RawMessage{}
		if b, _, err := readRegular(h, confFile); err == nil {
			if c, err := jsonObject(b); err == nil && c != nil {
				conf = c
			}
		}
		for _, k := range loginKeys {
			if v, ok := login[k]; ok {
				conf[k] = v
			}
		}
		b, err = json.MarshalIndent(conf, "", "  ")
		if err != nil {
			return err
		}
		return writeAtomic(h, confFile, b, time.Time{})
	})
}

// LoginOut keeps a login made or renewed in a project's home.
func LoginOut(shared, home string) error {
	return withRoots(shared, home, func(s, h *os.Root) error {
		b, at, err := readRegular(h, credFile)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if m, err := jsonObject(b); err != nil || m["claudeAiOauth"] == nil {
			return nil
		}
		if _, have, err := readRegular(s, "credentials.json"); err == nil && !at.After(have) {
			return nil
		}
		if at.After(time.Now()) { // a future date would block later renewals
			at = time.Now()
		}
		if err := writeAtomic(s, "credentials.json", b, at); err != nil {
			return err
		}
		if b, _, err = readRegular(h, confFile); err != nil {
			return nil
		}
		conf, err := jsonObject(b)
		if err != nil {
			return nil
		}
		keep := map[string]json.RawMessage{}
		for _, k := range loginKeys {
			if v, ok := conf[k]; ok {
				keep[k] = v
			}
		}
		if b, err = json.Marshal(keep); err != nil {
			return err
		}
		return writeAtomic(s, "profile.json", b, time.Time{})
	})
}

func withRoots(shared, home string, f func(s, h *os.Root) error) error {
	s, err := os.OpenRoot(shared)
	if err != nil {
		return err
	}
	defer s.Close()
	h, err := os.OpenRoot(home)
	if err != nil {
		return err
	}
	defer h.Close()
	return f(s, h)
}

// Changed lists files matching a protected pattern that appeared or changed
// since start. The lock stops direct changes; this catches a folder prepared
// elsewhere and moved in whole.
func Changed(workdir string, protected func(string) bool, start time.Time) (found []string, complete bool) {
	deadline := time.Now().Add(5 * time.Second)
	complete = true
	filepath.WalkDir(workdir, func(p string, d os.DirEntry, err error) error {
		if time.Now().After(deadline) || len(found) >= 20 {
			complete = false
			return filepath.SkipAll
		}
		if err != nil {
			return nil
		}
		if d.IsDir() || !protected(p) {
			return nil
		}
		if st, err := d.Info(); err == nil && ctime(st).After(start) {
			found = append(found, p)
		}
		return nil
	})
	return found, complete
}
