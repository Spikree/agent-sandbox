package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	xterm "golang.org/x/term"

	"contain/internal/agent"
	"contain/internal/config"
	"contain/internal/folder"
	"contain/internal/lock"
)

// settle works out what applies here, leaving out what the project's own file
// asks for without the user's yes.
func (a *app) settle() error {
	a.asks, a.agreed = nil, nil
	if a.file != nil {
		c := a.cfg
		c.File = nil
		base := c.For(a.work, a.saved, folder.Canonical)
		limited, asks := a.file.Limit(base, func(key string) bool { return slices.Contains(a.saved.Granted, key) })
		a.cfg.File = &limited
		for _, g := range asks {
			if slices.Contains(a.saved.Granted, g.Key) {
				a.agreed = append(a.agreed, g.Key)
			} else {
				a.asks = append(a.asks, g)
			}
		}
	}
	a.eff = a.cfg.For(a.work, a.saved, folder.Canonical)
	a.eff.ReadOnly = a.fromHere(a.eff.ReadOnly)
	a.eff.OwnHide = a.fromHere(a.eff.OwnHide)
	var hide []lock.Rule
	for _, r := range a.eff.Hide {
		paths := []string{r.Pattern}
		if !r.Show {
			paths = a.fromHere(paths)
		}
		for _, p := range paths {
			hide = append(hide, lock.Rule{Pattern: p, Show: r.Show})
		}
	}
	a.eff.Hide = hide
	a.eff.Undo.Skip = a.fromHere(a.eff.Undo.Skip)
	for i, f := range a.eff.ReadOnlyFolders {
		var err error
		if a.eff.ReadOnlyFolders[i], err = folder.Check(f, a.home, a.data); err != nil {
			return fmt.Errorf("read_only_folders: %w", err)
		}
	}
	a.tools = nil
	if a.eff.On.HomeTools {
		a.tools = agent.HomeTools(a.home)
	}
	return nil
}

// fromHere lets a path start with the name of the project folder itself: in the
// folder shop, "shop/pay.ts" means pay.ts, unless there is a folder shop inside.
//
// The agent can make such a folder, which must not open the file the next time.
// So contain remembers what a path meant, and then covers both. "show" does not
// work this way, because a wrong guess there would reveal a file.
func (a *app) fromHere(paths []string) (out []string) {
	name := filepath.Base(a.work)
	st, err := os.Lstat(filepath.Join(a.work, name))
	inside := err == nil && st.IsDir()
	for _, p := range paths {
		first, rest, _ := strings.Cut(strings.TrimPrefix(p, "/"), "/")
		here := rest != "" && strings.EqualFold(first, name) && (!inside || slices.Contains(a.saved.FromHere, p))
		if !here || inside {
			out = append(out, p)
		}
		if here {
			out = append(out, "/"+rest)
			if !slices.Contains(a.here, p) {
				a.here = append(a.here, p)
			}
		}
	}
	return out
}

// rememberHere has to run before the agent does.
func (a *app) rememberHere() error {
	if !slices.ContainsFunc(a.here, func(p string) bool { return !slices.Contains(a.saved.FromHere, p) }) {
		return nil
	}
	return a.edit(func(s *config.Saved) {
		for _, p := range a.here {
			s.FromHere = config.Toggle(s.FromHere, p, true)
		}
	})
}

// createProject makes the project's file at the first start. It is all comments
// and empty lists, so it changes nothing until the user edits it.
func (a *app) createProject() error {
	if a.file != nil {
		return nil
	}
	if err := config.Init(a.work); err != nil {
		say("could not create %s here, so your default settings apply: %v", config.ProjectFile, err)
		return nil
	}
	say("created %s with this project's settings. Edit it and start again to change them.", config.ProjectFile)
	var err error
	if a.file, err = a.cfg.LoadProject(a.work, a.home); err != nil {
		return err
	}
	return a.settle()
}

// init makes the project's file, or offers to add the settings it lacks.
func (a *app) init(args []string) error {
	yes := slices.Equal(args, []string{"-y"})
	if len(args) > 0 && !yes {
		return errors.New("use: contain init")
	}
	if a.file == nil {
		if err := config.Init(a.work); err != nil {
			return err
		}
		fmt.Printf("Created %s. Edit it, then run \"contain claude\".\n", filepath.Join(a.work, config.ProjectFile))
		return nil
	}
	added, write, err := config.Update(a.work)
	if err != nil {
		return err
	}
	if added == "" {
		fmt.Printf("Your %s has every setting already.\n", config.ProjectFile)
		return nil
	}
	fmt.Printf("Your %s does not have these settings yet:\n\n", config.ProjectFile)
	for l := range strings.Lines(added) {
		fmt.Print("  + ", l)
	}
	fmt.Println("\nThey are added as comments, so nothing changes until you remove a #. Your own lines stay as they are.")
	if !yes {
		if !xterm.IsTerminal(int(os.Stdin.Fd())) {
			return errors.New("nothing was changed. Add -y to do it without a question")
		}
		fmt.Print("Add them? [y/N] ")
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "y") {
			fmt.Println("Nothing was changed.")
			return nil
		}
	}
	// An agent could reach the new file before it takes the place of the old one.
	if err := os.MkdirAll(filepath.Dir(a.state("session.lock")), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(a.state("session.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return errors.New("an agent is still running in this folder. Quit it first")
	}
	if err := write(); err != nil {
		return err
	}
	fmt.Println("Done.")
	return nil
}

// askProject asks about settings in the project's file that give the agent more
// than the user's own settings do. This happens before the agent starts.
func (a *app) askProject() error {
	var guards []string
	if a.file != nil {
		guards = a.file.Guards()
	}
	var gone []string
	for _, g := range a.saved.Guards {
		if !slices.Contains(guards, g) {
			gone = append(gone, g)
		}
	}
	if len(gone) > 0 {
		say("WARNING: %s no longer has %s. If you did not change that, check the file.", config.ProjectFile, strings.Join(gone, ", "))
	}
	granted := a.agreed // a yes ends when the setting leaves the file
	if len(a.asks) > 0 {
		var b strings.Builder
		for _, g := range a.asks {
			fmt.Fprintf(&b, "    %-34s %s\n", g.Key, g.Why)
		}
		if !xterm.IsTerminal(int(os.Stdin.Fd())) || !xterm.IsTerminal(int(os.Stderr.Fd())) {
			say("%s asks for more than you allowed, so these are left out:\n%s  Start contain in a terminal to say yes.", config.ProjectFile, b.String())
		} else {
			fmt.Fprintf(os.Stderr, "contain: this project's %s wants to let Claude:\n%s  Say yes only if you know who wrote that file. Allow all of this? [y/N] ", config.ProjectFile, b.String())
			line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "y") {
				granted = slices.Clone(granted)
				for _, g := range a.asks {
					granted = append(granted, g.Key)
				}
			} else {
				say("starting without these.")
			}
		}
	}
	if slices.Equal(granted, a.saved.Granted) && slices.Equal(guards, a.saved.Guards) {
		return nil
	}
	a.saved.Granted, a.saved.Guards = granted, guards
	if err := a.edit(func(s *config.Saved) { s.Granted, s.Guards = granted, guards }); err != nil {
		return err
	}
	return a.settle()
}
