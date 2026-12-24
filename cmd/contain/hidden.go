package main

import (
	"bufio"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	xterm "golang.org/x/term"

	"contain/internal/config"
	"contain/internal/lock"
)

// findHidden lists names of environment files in the project that the agent
// cannot read. Most dev servers stop with an error if they cannot read them.
func (a *app) findHidden() []string {
	hide, err1 := lock.Matcher(a.work, a.eff.Hide)
	show, err2 := lock.Matcher(a.work, a.eff.Show)
	if err1 != nil || err2 != nil {
		return nil
	}
	var out []string
	deadline := time.Now().Add(time.Second)
	filepath.WalkDir(a.work, func(p string, d fs.DirEntry, err error) error {
		if err != nil || time.Now().After(deadline) {
			return filepath.SkipDir
		}
		if d.IsDir() {
			if n := d.Name(); n == "node_modules" || n == ".git" || n == "vendor" || strings.Count(strings.TrimPrefix(p, a.work), "/") > 3 {
				return filepath.SkipDir
			}
			return nil
		}
		if n := d.Name(); strings.HasPrefix(n, ".env") && hide(p) && !show(p) && lock.CheckPattern(n) == nil && !slices.Contains(out, n) {
			out = append(out, n)
		}
		return nil
	})
	return out
}

// askHidden asks about files not decided on before. This happens before the
// agent starts, so the question and the answer cannot be faked.
func (a *app) askHidden() error {
	names := slices.DeleteFunc(a.findHidden(), func(n string) bool { return slices.Contains(a.saved.Hidden, n) })
	if len(names) == 0 {
		return nil
	}
	list := strings.Join(names, ", ")
	if !xterm.IsTerminal(int(os.Stdin.Fd())) || !xterm.IsTerminal(int(os.Stderr.Fd())) {
		say("%s stays hidden, so a dev server may not start. To change that: contain show %s", list, names[0])
		return nil
	}
	fmt.Fprintf(os.Stderr, `contain: this project has %s, which may hold passwords or keys.
  Most dev servers need it. If Claude can read it, so can Claude's maker and any site you approve.
  Let Claude read it in this project? [y/N] `, list)
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	yes := strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "y")
	if yes {
		a.eff.Show = append(slices.Clone(a.eff.Show), names...)
	}
	return a.edit(func(s *config.Saved) {
		for _, n := range names {
			s.Show = config.Toggle(s.Show, n, yes)
			s.Hidden = config.Toggle(s.Hidden, n, !yes)
		}
	})
}
