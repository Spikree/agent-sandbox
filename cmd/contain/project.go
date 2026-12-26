package main

import (
	"bufio"
	"fmt"
	"os"
	"slices"
	"strings"

	xterm "golang.org/x/term"

	"contain/internal/agent"
	"contain/internal/config"
	"contain/internal/folder"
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
