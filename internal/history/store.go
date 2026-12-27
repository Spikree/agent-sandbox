package history

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// git keeps the contents in a git repository of contain's own. The project's
// .git is not involved.
type git struct{ dir, work string }

func NewStore(dir, work string) (Store, error) {
	g := git{dir, work}
	if _, err := os.Stat(filepath.Join(dir, "ready")); err == nil {
		return g, nil
	}
	if _, err := exec.LookPath("git"); err != nil {
		return nil, errors.New("git is not installed")
	}
	// Names and contents are kept exactly as they are, and nothing of the
	// project's or user's git settings applies.
	config := `[core]
	repositoryformatversion = 0
	filemode = true
	symlinks = true
	ignorecase = false
	precomposeunicode = false
	protectHFS = false
	protectNTFS = false
	autocrlf = false
	safecrlf = false
	hooksPath = /dev/null
	looseCompression = 1
[gc]
	auto = 0
`
	for _, d := range []string{"info", "objects", "refs"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			return nil, err
		}
	}
	return g, errors.Join(
		os.WriteFile(filepath.Join(dir, "HEAD"), []byte("ref: refs/heads/none\n"), 0o600),
		os.WriteFile(filepath.Join(dir, "config"), []byte(config), 0o600),
		os.WriteFile(filepath.Join(dir, "info/attributes"), []byte("* -text -eol -ident -filter -working-tree-encoding\n"), 0o600),
		os.WriteFile(filepath.Join(dir, "ready"), nil, 0o600))
}

func (g git) run(in []byte, args ...string) ([]byte, error) {
	c := exec.Command("git", append([]string{"--git-dir=" + g.dir, "--work-tree=" + g.work, "--literal-pathspecs"}, args...)...)
	c.Dir = g.work
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "GIT_") {
			c.Env = append(c.Env, v)
		}
	}
	c.Env = append(c.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_ATTR_NOSYSTEM=1", "GIT_OPTIONAL_LOCKS=0")
	c.Stdin = bytes.NewReader(in)
	var problem bytes.Buffer
	c.Stderr = &problem
	out, err := c.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %.300s", args[0], err, strings.TrimSpace(problem.String()))
	}
	return out, nil
}

func (g git) Save(entries []Entry) (string, error) {
	old, err := g.run(nil, "ls-files", "-z")
	if err != nil {
		return "", err
	}
	now := map[string]bool{}
	var add, drop bytes.Buffer
	for _, e := range entries {
		if !e.Info.IsDir() {
			now[e.Path] = true
			add.WriteString(e.Path + "\x00")
		}
	}
	for _, p := range strings.Split(string(old), "\x00") {
		if p != "" && !now[p] {
			drop.WriteString(p + "\x00")
		}
	}
	if drop.Len() > 0 {
		if _, err := g.run(drop.Bytes(), "update-index", "--force-remove", "-z", "--stdin"); err != nil {
			return "", err
		}
	}
	if _, err := g.run(add.Bytes(), "update-index", "--add", "--remove", "--replace", "-z", "--stdin"); err != nil {
		return "", err
	}
	out, err := g.run(nil, "write-tree")
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(string(out))
	_, err = g.run(nil, "update-ref", "refs/contain/"+id, id)
	return id, err
}

func (g git) Load(id string) (map[string]string, error) {
	out, err := g.run(nil, "ls-tree", "-r", "-z", id)
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	for _, l := range strings.Split(string(out), "\x00") {
		if v, p, ok := strings.Cut(l, "\t"); ok {
			m[p] = v
		}
	}
	return m, nil
}

func (g git) Write(id string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	_, err := g.run([]byte(strings.Join(paths, "\x00")+"\x00"), "restore", "--source="+id, "--worktree", "--pathspec-from-file=-", "--pathspec-file-nul")
	return err
}

func (g git) Prune(keep []string) error {
	out, err := g.run(nil, "for-each-ref", "--format=%(refname)", "refs/contain/")
	if err != nil {
		return err
	}
	var drop strings.Builder
	for _, r := range strings.Fields(string(out)) {
		used := false
		for _, k := range keep {
			used = used || r == "refs/contain/"+k
		}
		if !used {
			drop.WriteString("delete " + r + "\n")
		}
	}
	if _, err := g.run([]byte(drop.String()), "update-ref", "--stdin"); err != nil {
		return err
	}
	_, err = g.run(nil, "gc", "-q", "--prune=now")
	return err
}
