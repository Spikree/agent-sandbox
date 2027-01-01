package main

import (
	"bufio"
	"errors"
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
// cannot read. Most dev servers stop with an error if they cannot read them. A
// file that the project's own settings hide is decided on already.
func (a *app) findHidden() []string {
	hidden, err1 := lock.Hidden(a.work, a.eff.Hide)
	own, err2 := lock.Matcher(a.work, a.eff.OwnHide)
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
		if n := d.Name(); strings.HasPrefix(n, ".env") && hidden(p) && !own(p) && lock.CheckPattern(n) == nil && !slices.Contains(out, n) {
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
	answer := func(s *config.Saved) {
		for _, n := range names {
			s.Show = config.Toggle(s.Show, n, yes)
			s.Hidden = config.Toggle(s.Hidden, n, !yes)
		}
	}
	answer(&a.saved)
	return errors.Join(a.edit(answer), a.settle())
}

// hideFile handles "contain hide" and "contain show". Both change the project's
// file, where everyone can see what counts.
func (a *app) hideFile(name string, show bool) error {
	if rest, ok := strings.CutPrefix(name, a.work+"/"); ok { // dragged into the terminal
		name = "/" + rest
	}
	if err := lock.CheckPattern(name); err != nil {
		return err
	}
	if a.file == nil {
		if err := config.Init(a.work); err != nil {
			return err
		}
		var err error
		if a.file, err = a.cfg.LoadProject(a.work, a.home); err != nil {
			return err
		}
	}
	old, file := *a.file, *a.file
	a.file = &file
	is := func(s string) bool {
		return strings.EqualFold(strings.TrimSuffix(s, "/"), strings.TrimSuffix(name, "/"))
	}
	without := func(l []string) []string { return slices.DeleteFunc(slices.Clone(l), is) }
	file.Hide, file.Show = without(file.Hide), without(file.Show)

	// What was decided about this name before must not come back later.
	earlier := slices.ContainsFunc(a.saved.Hidden, is)
	if !show {
		earlier = slices.ContainsFunc(a.saved.Show, is)
	}
	change := func(s *config.Saved) {
		s.Show, s.Hidden = without(s.Show), without(s.Hidden)
		// The user typed this, so the next start need not ask about it, nor warn.
		s.Granted = config.Toggle(s.Granted, config.Key("show", name), slices.Contains(file.Show, name))
		for _, g := range old.Guards() {
			if !slices.Contains(file.Guards(), g) {
				s.Guards = config.Toggle(s.Guards, g, false)
			}
		}
	}
	change(&a.saved)
	if !show {
		file.Hide = append(file.Hide, name)
		for _, f := range file.Show { // it must stay hidden after a yes to these too
			a.saved.Granted = append(slices.Clone(a.saved.Granted), config.Key("show", f))
		}
	}
	there, other, err := a.decided(name, show)
	if err == nil && other != nil && show { // hidden by another rule, such as the usual one for .env
		file.Show = append(file.Show, name)
		change(&a.saved)
		there, other, err = a.decided(name, show)
	}
	if err != nil {
		return err
	}
	if other != nil {
		verb := map[bool]string{true: "show", false: "hide"}[other.Show]
		return fmt.Errorf("nothing was changed, because %s = %q also covers it and wins. First take that out of %s, or of your own settings (contain config)", verb, other.Pattern, config.ProjectFile)
	}
	if err := config.SetLists(a.work, file.Hide, file.Show); err != nil {
		return err
	}
	if err := a.edit(change); err != nil {
		return err
	}

	// The name may come from anywhere; %q keeps it from controlling the terminal.
	in := func(l []string) bool { return slices.ContainsFunc(l, is) }
	switch {
	case !show:
		fmt.Printf("%q is now hidden from agents in this folder. It is under hide in %s.\n", name, config.ProjectFile)
	case in(file.Show):
		fmt.Printf("Agents in this folder may now read %q. It is under show in %s.\n", name, config.ProjectFile)
	case in(old.Hide):
		fmt.Printf("Agents in this folder may now read %q. It is no longer under hide in %s.\n", name, config.ProjectFile)
	default:
		fmt.Printf("Agents in this folder may read %q. Nothing hides it.\n", name)
	}
	if earlier {
		fmt.Printf("Your earlier answer to %s it no longer counts.\n", map[bool]string{true: "hide", false: "show"}[show])
	}
	if !there {
		fmt.Printf("No file here matches %q yet. Check the spelling.\n", name)
	}
	fmt.Println("Restart a running agent.")
	return nil
}

// decided checks whether name is shown, or hidden, as wanted. If not, other is the
// rule that is in the way. there tells whether such a file exists.
func (a *app) decided(name string, show bool) (there bool, other *lock.Rule, err error) {
	if err := a.settle(); err != nil {
		return false, nil, err
	}
	names := []string{name}
	if !show { // as in the settings
		names = a.fromHere(names)
	}
	covers, err1 := lock.Matcher(a.work, names)
	rule, err2 := lock.Decider(a.work, a.eff.Hide)
	if err := errors.Join(err1, err2); err != nil {
		return false, nil, err
	}
	look := func(p string) {
		if r, ok := rule(p); ok && r.Show != show && other == nil {
			other = &r
		}
	}
	// A file that is not there yet counts too.
	for _, n := range names {
		look(filepath.Join(a.work, strings.ReplaceAll(strings.TrimPrefix(n, "**/"), "*", "x")))
	}
	seen := 0
	err = filepath.WalkDir(a.work, func(p string, d fs.DirEntry, err error) error {
		if seen++; seen > 200000 {
			return filepath.SkipAll
		}
		if err != nil || p == a.work || !covers(p) {
			return nil
		}
		there = true
		look(p)
		if d.IsDir() { // single files in it may have rules of their own
			return filepath.SkipDir
		}
		return nil
	})
	return there, other, err
}
