package main

import (
	"bufio"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	xterm "golang.org/x/term"

	"contain/internal/config"
	"contain/internal/history"
	"contain/internal/lock"
)

// bigFolder is the size from which contain asks before it saves a folder.
var bigFolder int64 = 500e6

func (a *app) historyDir() string { return a.state("undo") }

// scan lists the project's files as undo sees them. Hidden files are left out:
// the agent cannot change them, and they hold passwords.
func (a *app) scan(ask bool) (history.Scan, error) {
	skip, err1 := lock.Matcher(a.work, append(slices.Clone(a.eff.Undo.Skip), "/"+config.ProjectFile, "/"+config.LogFile))
	hide, err2 := lock.Matcher(a.work, a.eff.Hide)
	show, err3 := lock.Matcher(a.work, a.eff.Show)
	if err := errors.Join(err1, err2, err3); err != nil {
		return history.Scan{}, err
	}
	r := history.Rules{MaxFile: a.eff.Undo.MaxFile, Leave: a.saved.NotBig, Skip: func(p string) bool {
		return skip(p) || hide(p) && !show(p)
	}}
	s, err := history.Look(a.work, r)
	if err != nil {
		return s, err
	}
	big := slices.DeleteFunc(s.Big(bigFolder), func(d string) bool { return slices.Contains(a.saved.Big, d) })
	if len(big) == 0 {
		return s, nil
	}
	if err := a.leaveBig(big, ask); err != nil {
		return s, err
	}
	r.Leave = a.saved.NotBig
	return history.Look(a.work, r)
}

// recording saves the project around one session.
type recording struct {
	a       *app
	n       int
	running history.Running
}

// record saves the project before a session. Undo is a safety net and no part
// of the lock, so a problem here is reported and does not stop the session.
func (a *app) record() *recording {
	if !a.eff.Undo.Enabled {
		return nil
	}
	fail := func(err error) *recording {
		say("this session cannot be undone: %v", err)
		return nil
	}
	f, alone, err := history.Busy(a.historyDir())
	if err != nil {
		return fail(err)
	}
	r := &recording{a: a, running: f}
	if alone {
		err = history.With(a.historyDir(), a.work, false, func(h *history.History) error {
			_, err := a.finish(h)
			return err
		})
	}
	var s history.Scan
	if err == nil {
		s, err = a.scan(true)
	}
	if err == nil {
		err = history.With(a.historyDir(), a.work, false, func(h *history.History) error {
			r.n, err = h.Begin(s, alone)
			return err
		})
	}
	if err != nil {
		f.Close()
		return fail(err)
	}
	return r
}

// finish completes an undo or redo that was cut off, if there is one.
func (a *app) finish(h *history.History) (did bool, err error) {
	what := h.Unfinished()
	if what == "" {
		return false, nil
	}
	n, failed, err := h.Finish(func() (history.Scan, error) { return a.scan(false) })
	if err != nil {
		return true, fmt.Errorf("the last %s was cut off and could not be finished: %w", what, err)
	}
	say("the last %s was cut off. It is finished now: %s put back.", what, files(n))
	notPutBack(failed)
	return true, nil
}

func notPutBack(failed map[string]string) {
	for _, f := range slices.Sorted(maps.Keys(failed)) {
		fmt.Printf("    not put back: %q (%s)\n", f, failed[f])
	}
}

// leaveBig decides on very large folders, by asking once about each. Without a
// question they are left out this time.
func (a *app) leaveBig(dirs []string, ask bool) error {
	terminal := xterm.IsTerminal(int(os.Stdin.Fd())) && xterm.IsTerminal(int(os.Stderr.Fd()))
	a.saved.NotBig = slices.Clone(a.saved.NotBig)
	for _, d := range dirs {
		if !ask || !terminal {
			if ask {
				say("%q is very large, so undo does not cover it. Start contain in a terminal to choose.", d)
			}
			a.saved.NotBig = append(a.saved.NotBig, d)
			continue
		}
		fmt.Fprintf(os.Stderr, "contain: the folder %q is very large. Save it too, so that \"contain undo\" can bring it back? [y/N] ", d)
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		yes := strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "y")
		a.saved.Big, a.saved.NotBig = config.Toggle(a.saved.Big, d, yes), config.Toggle(a.saved.NotBig, d, !yes)
		if err := a.edit(func(s *config.Saved) {
			s.Big, s.NotBig = config.Toggle(s.Big, d, yes), config.Toggle(s.NotBig, d, !yes)
		}); err != nil {
			return err
		}
	}
	return nil
}

// end saves the project after the session. Every process in the lock must have
// been stopped before.
func (r *recording) end() {
	if r == nil {
		return
	}
	s, err := r.a.scan(false)
	n := 0
	if err == nil {
		err = history.With(r.a.historyDir(), r.a.work, false, func(h *history.History) error {
			n, err = h.End(r.n, s, r.a.eff.Undo.Keep)
			return err
		})
	}
	if err != nil {
		say("the end of this session could not be saved for undo: %v", err)
	}
	if n > 0 {
		say("%s changed. To look: contain changes. To take it back: contain undo", files(n))
	}
}

// stop lets "contain undo" run again. A session that never got going has saved
// nothing worth keeping, and the next start tidies it up.
func (r *recording) stop() {
	if r != nil {
		r.running.Close()
	}
}

func files(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}

func when(t time.Time) string { return t.Local().Format("Jan 2 15:04") }

func (a *app) history(idle bool, f func(*history.History) error) error {
	if _, err := os.Stat(a.historyDir()); err != nil {
		if !a.eff.Undo.Enabled {
			return errors.New("undo is switched off in your settings")
		}
		return errors.New("no session has been saved in this folder yet")
	}
	return history.With(a.historyDir(), a.work, idle, f)
}

func (a *app) showHistory() error {
	return a.history(false, func(h *history.History) error {
		all := h.Sessions()
		if len(all) == 0 {
			fmt.Println("No saved session with changes in this folder.")
		}
		for _, s := range slices.Backward(all) {
			what := files(s.Changes) + " changed"
			if s.After == nil {
				what = "running, or cut off"
			}
			if s.Undone {
				what += ", undone"
			}
			fmt.Printf("%4d   %-13s   %s\n", s.N, when(s.Start), what)
		}
		return nil
	})
}

func (a *app) showChanges(args []string) error {
	n := 0
	if len(args) == 1 {
		n, _ = strconv.Atoi(args[0])
	}
	if len(args) > 1 || len(args) == 1 && n < 1 {
		return errors.New("use: contain changes, or contain changes <session number>")
	}
	return a.history(false, func(h *history.History) error {
		s, err := a.scan(false)
		if err != nil {
			return err
		}
		ses, d, err := h.Changes(n, s)
		if err != nil {
			return err
		}
		fmt.Printf("Session %d, %s: %s changed\n", ses.N, when(ses.Start), files(len(d)))
		for _, c := range d {
			fmt.Printf("  %-8s %q\n", map[history.Kind]string{history.Added: "new", history.Changed: "changed", history.Deleted: "deleted"}[c.Kind], c.Path)
		}
		return nil
	})
}

// undo handles "contain undo [session] [file]" and "contain redo", each with -y
// to skip the question.
func (a *app) undo(args []string, redo bool) error {
	yes := slices.Contains(args, "-y")
	args = slices.DeleteFunc(slices.Clone(args), func(s string) bool { return s == "-y" })
	n, path := 0, ""
	if !redo && len(args) > 0 {
		if v, err := strconv.Atoi(args[0]); err == nil && v > 0 {
			n, args = v, args[1:]
		}
	}
	if !redo && len(args) == 1 && args[0] != "" && !strings.HasPrefix(args[0], "-") {
		p := args[0]
		if filepath.IsAbs(p) {
			p, _ = filepath.Rel(a.work, p)
		}
		if p = filepath.Clean(p); !filepath.IsLocal(p) || p == "." {
			return fmt.Errorf("%q is not a file in this project", args[0])
		}
		path, args = p, nil
	}
	if len(args) > 0 {
		if redo {
			return errors.New("use: contain redo")
		}
		return errors.New("use: contain undo, contain undo <session number>, or contain undo <file>")
	}
	return a.history(true, func(h *history.History) error {
		// Going on after this would take back one session more than was meant.
		if did, err := a.finish(h); did {
			return err
		}
		look := func() (history.Scan, error) { return a.scan(false) }
		s, err := look()
		if err != nil {
			return err
		}
		var p history.Plan
		title := "Bringing back what the last undo took away:"
		if redo {
			p, err = h.Redo(s)
		} else if p, err = h.Undo(n, path, s); err == nil {
			title = fmt.Sprintf("Going back to before session %d (%s):", p.Since.N, when(p.Since.Start))
		}
		if err != nil {
			return err
		}
		if len(p.Files()) > 0 {
			fmt.Println(title)
		}
		show := func(verb string, k history.Kind) {
			var list []string
			for _, i := range p.Files() {
				if i.Kind == k {
					list = append(list, i.Path)
				}
			}
			printed(verb, list)
		}
		show("change back", history.Changed)
		show("bring back", history.Deleted)
		show("delete", history.Added)
		var edited, final []string
		for _, i := range p.Files() {
			if i.Edited {
				edited = append(edited, i.Path)
			}
			if i.Final {
				final = append(final, i.Path)
			}
		}
		if len(edited) > 0 {
			fmt.Println("These were edited outside that session too, and those edits go as well:")
			printed("", edited)
		}
		if len(final) > 0 {
			fmt.Println("The present version of these is not saved, so \"contain redo\" cannot bring it back:")
			printed("", final)
		}
		if len(p.Cannot) > 0 {
			fmt.Println("These stay as they are, because they were not saved:")
			for _, f := range slices.Sorted(maps.Keys(p.Cannot)) {
				fmt.Printf("    %q (%s)\n", f, p.Cannot[f])
			}
		}
		if len(p.Files()) == 0 {
			fmt.Println("Nothing to put back: the files are already as they were.")
		} else if !yes {
			if !xterm.IsTerminal(int(os.Stdin.Fd())) {
				return errors.New("nothing was changed. Add -y to do it without a question")
			}
			fmt.Print("Do it? [y/N] ")
			line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
			if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "y") {
				fmt.Println("Nothing was changed.")
				return nil
			}
		}
		failed, err := h.Apply(p, look)
		if err != nil {
			return err
		}
		if len(p.Files()) == 0 {
			return nil
		}
		fmt.Printf("Done: %s put back.", files(len(p.Files())-len(failed)))
		if !redo {
			fmt.Print(" To take that back: contain redo")
		}
		fmt.Println()
		if len(failed) > 0 {
			notPutBack(failed)
			return errors.New("some files could not be put back")
		}
		return nil
	})
}

func printed(verb string, list []string) {
	for i, f := range list {
		if i == 20 {
			fmt.Printf("    %-12s and %d more\n", verb, len(list)-i)
			break
		}
		// The agent may have chosen the name; %q keeps it from controlling the terminal.
		fmt.Printf("    %-12s %q\n", verb, f)
	}
}
