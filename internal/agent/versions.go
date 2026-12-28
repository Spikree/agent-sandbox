package agent

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The lock keeps a protected file on the disk as it is, but the agent can still
// give git another version of it, which the user would get with the next
// checkout. So contain compares what git holds before and after a session.

// Git looks into the project's repository. The agent can write there, so git
// itself has to run in the lock, through Run.
type Git struct {
	Workdir   string
	Protected func(path string) bool
	Run       func(argv []string) *exec.Cmd
	deadline  time.Time
	answers   map[string]bool // of Protected, which is slow for a large project
}

// Versions is what git and the disk held at one moment.
type Versions struct {
	repo     bool
	refs     map[string]string // everything with a name, and its commit
	head     map[string]string // protected files in the current commit
	index    map[string]string // and in the next one
	disk     map[string]string
	branches []string
}

func (g *Git) git(in string, args ...string) (string, error) {
	c := g.Run(append([]string{"git", "--git-dir=" + g.Workdir + "/.git", "--work-tree=" + g.Workdir, "-c", "core.fsmonitor=false", "-c", "log.showRoot=true"}, args...))
	c.Dir = g.Workdir
	c.Env = append(c.Env, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "GIT_PAGER=cat")
	c.Stdin = strings.NewReader(in)
	c.WaitDelay = time.Second
	var out bytes.Buffer
	c.Stdout = &out
	if err := c.Start(); err != nil {
		return "", err
	}
	stop := time.AfterFunc(time.Until(g.deadline), func() { c.Process.Kill() })
	defer stop.Stop()
	if err := c.Wait(); err != nil {
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return out.String(), nil
}

// files reads lines of "<mode> ... <path>" and keeps the protected ones. id says
// which word names the contents.
func (g *Git) files(list string, id int) map[string]string {
	out := map[string]string{}
	for _, l := range strings.Split(list, "\x00") {
		info, p, ok := strings.Cut(l, "\t")
		if f := strings.Fields(info); ok && len(f) > id && g.protected(p) {
			out[p] = f[id]
		}
	}
	return out
}

func (g *Git) protected(p string) bool {
	yes, ok := g.answers[p]
	if !ok {
		if g.answers == nil {
			g.answers = map[string]bool{}
		}
		yes = g.Protected(g.Workdir + "/" + p)
		g.answers[p] = yes
	}
	return yes
}

func (g *Git) tree(commit string) (map[string]string, error) {
	out, err := g.git("", "ls-tree", "-r", "-z", "--full-tree", commit)
	return g.files(out, 2), err
}

// Look takes at most limit. A project without a repository of its own is fine.
func (g *Git) Look(limit time.Duration) (v Versions, err error) {
	g.deadline = time.Now().Add(limit)
	if st, err := os.Lstat(filepath.Join(g.Workdir, ".git", "HEAD")); err != nil || !st.Mode().IsRegular() {
		return v, nil
	}
	v.repo, v.refs = true, map[string]string{}
	out, err := g.git("", "for-each-ref", "--format=%(objectname) %(refname)")
	if err != nil {
		return v, err
	}
	for l := range strings.Lines(out) {
		id, name, _ := strings.Cut(strings.TrimSpace(l), " ")
		v.refs[name] = id
		if strings.HasPrefix(name, "refs/heads/") || name == "refs/stash" {
			v.branches = append(v.branches, name)
		}
	}
	if id, err := g.git("", "rev-parse", "-q", "--verify", "HEAD^{commit}"); err == nil { // fails before the first commit
		v.refs["HEAD"] = strings.TrimSpace(id)
		if v.head, err = g.tree("HEAD"); err != nil {
			return v, err
		}
	}
	if out, err = g.git("", "ls-files", "-s", "-z"); err != nil {
		return v, err
	}
	v.index = g.files(out, 1)

	// What git would make of the files on the disk.
	v.disk = map[string]string{}
	var paths []string
	for p := range v.index {
		paths = append(paths, p)
	}
	for p := range v.head {
		if _, ok := v.index[p]; !ok {
			paths = append(paths, p)
		}
	}
	return v, g.onDisk(&v, paths)
}

func (g *Git) onDisk(v *Versions, paths []string) error {
	var ask []string
	for _, p := range paths {
		if _, ok := v.disk[p]; ok || strings.ContainsAny(p, "\n\"") {
			continue
		}
		if st, err := os.Lstat(filepath.Join(g.Workdir, p)); err == nil && st.Mode().IsRegular() {
			ask = append(ask, p)
		}
	}
	if len(ask) == 0 {
		return nil
	}
	out, err := g.git(strings.Join(ask, "\n")+"\n", "hash-object", "--stdin-paths")
	if err != nil {
		return err
	}
	ids := strings.Fields(out)
	if len(ids) != len(ask) {
		return errors.New("git hash-object: unexpected answer")
	}
	for i, p := range ask {
		v.disk[p] = ids[i]
	}
	return nil
}

// Since lists protected files of which git holds another version than before:
// neither the one that was there, nor the one on the disk.
func (g *Git) Since(before, now Versions) (out []string, err error) {
	if !now.repo {
		return nil, nil
	}
	compare := func(where string, old, new map[string]string, only map[string]bool) error {
		if err := g.onDisk(&now, slices.Collect(maps.Keys(new))); err != nil {
			return err
		}
		for _, p := range slices.Sorted(maps.Keys(new)) {
			id := new[p]
			if id != old[p] && id != now.disk[p] && id != before.disk[p] && (only == nil || only[p]) {
				out = append(out, fmt.Sprintf("%q %s", p, where))
			}
		}
		for _, p := range slices.Sorted(maps.Keys(old)) {
			if _, ok := new[p]; !ok {
				if _, err := os.Lstat(filepath.Join(g.Workdir, p)); err == nil {
					out = append(out, fmt.Sprintf("%q deleted %s", p, where))
				}
			}
		}
		return nil
	}
	seen := map[string]bool{}
	for _, name := range now.branches {
		id, old := now.refs[name], before.refs[name]
		if id == old {
			continue
		}
		in := "in " + strings.TrimPrefix(strings.TrimPrefix(name, "refs/heads/"), "refs/")
		in = strings.Trim(fmt.Sprintf("%q", in), `"`) // the agent chose the name
		tree, err := g.tree(id)
		if err != nil {
			return out, err
		}
		var was map[string]string
		var only map[string]bool
		if old != "" {
			if was, err = g.tree(old); err != nil {
				return out, err
			}
		} else if only, err = g.touched(id, before.refs); err != nil { // a new branch may start at an old commit
			return out, err
		}
		n := len(out)
		if err := compare(in, was, tree, only); err != nil {
			return out, err
		}
		if len(out) > n {
			seen[id] = true
		}
	}
	// By content, not by commit: git can be told to show something else for one.
	if !seen[now.refs["HEAD"]] {
		if err := compare("in the current commit", before.head, now.head, nil); err != nil {
			return out, err
		}
	}
	n := len(out)
	if err := compare("in the next commit", before.index, now.index, nil); err != nil {
		return out, err
	}
	// A commit leaves the same version there for the next one. Once is enough.
	staged := slices.Clone(out[n:])
	out = out[:n]
	for _, s := range staged {
		p := strings.TrimSuffix(strings.TrimSuffix(s, " in the next commit"), " deleted")
		if !slices.ContainsFunc(out, func(o string) bool { return strings.HasPrefix(o, p+" ") }) {
			out = append(out, s)
		}
	}
	return out, nil
}

// touched lists the files that the commits of a new branch change.
func (g *Git) touched(id string, known map[string]string) (map[string]bool, error) {
	in := id + "\n--not\n"
	for _, k := range known {
		in += k + "\n"
	}
	out, err := g.git(in, "log", "--stdin", "--ignore-missing", "-c", "--no-renames", "--no-ext-diff", "--no-show-signature", "--name-only", "--format=", "-z")
	if err != nil {
		return nil, err
	}
	m := map[string]bool{}
	for _, p := range strings.Split(out, "\x00") {
		m[strings.TrimLeft(p, "\n")] = true
	}
	return m, nil
}
