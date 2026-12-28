package main

import (
	"context"
	"path/filepath"
	"reflect"
	"time"

	"contain/internal/ask"
	"contain/internal/config"
)

// watchSettings tells the user when they change contain.toml during a session.
// The lock of a running program cannot be changed, so it needs a restart.
func (a *app) watchSettings(ctx context.Context) {
	load := func() (*config.Project, error) { return a.cfg.LoadProject(a.work, a.home) }
	watch(ctx, time.Second, a.file, load, func(broken bool) {
		msg := "Restart contain in " + filepath.Base(a.work) + " to use the new settings."
		if broken {
			msg = "There is a mistake in it. contain will not start in " + filepath.Base(a.work) + " until it is fixed."
		}
		note("%s changed. %s", config.ProjectFile, msg) // a notification is soon gone
		ask.Notify(ctx, config.ProjectFile+" changed", msg)
	})
}

// watch calls tell once for every change that lasts for two looks, so not for
// each letter if the editor saves while the user types. Comments do not count.
func watch(ctx context.Context, every time.Duration, used *config.Project, load func() (*config.Project, error), tell func(broken bool)) {
	type state struct {
		p   *config.Project
		err string
	}
	told := state{p: used}
	last := told
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		var now state
		var err error
		if now.p, err = load(); err != nil {
			now = state{err: err.Error()}
		}
		if reflect.DeepEqual(now, last) && !reflect.DeepEqual(now, told) {
			told = now
			if now.err != "" || !reflect.DeepEqual(now.p, used) { // not if it was put back
				tell(now.err != "")
			}
		}
		last = now
	}
}
