package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"contain/internal/ask"
	"contain/internal/config"
	"contain/internal/proxy"
	"contain/internal/push"
)

// The options in this file reach outside the lock. Each is off unless the
// user's settings file switches it on.

func (a *app) warnings() []string {
	r, out := a.eff.Risks, []string(nil)
	how := map[string]string{"ask": ", after asking you each time", "allow": " WITHOUT ASKING you each time"}
	if r.GitPush != "off" {
		out = append(out, "git_push is on: Claude can change this project's online repositories"+how[r.GitPush]+".")
	}
	if r.BrewInstall != "off" {
		out = append(out, "brew_install is on: Claude can install Homebrew programs on this Mac"+how[r.BrewInstall]+".")
	}
	if r.Docker {
		out = append(out, "docker is on: Claude can use your Docker, and through it any file on this Mac.")
	}
	if r.SharedTmp {
		out = append(out, "shared_tmp is on: Claude can read and change other programs' files in /tmp.")
	}
	return out
}

func (a *app) shared() []string {
	if a.eff.Risks.SharedTmp {
		return []string{"/private/tmp"}
	}
	return nil
}

// notes tells Claude which of these it can use here.
func (a *app) notes() string {
	r, n := a.eff.Risks, ""
	if r.SharedTmp {
		n += "- /tmp can be used too, but other programs share it. Prefer $TMPDIR.\n"
	} else {
		n += "- Use $TMPDIR for temporary files. /tmp is blocked.\n"
	}
	missing := []string{"sudo"}
	if r.Docker {
		n += "- Docker works and is the user's own. Do not touch containers, images or volumes of\n  other projects. Private registries need a \"docker login\" here first.\n"
	} else {
		missing = append(missing, "Docker")
	}
	if r.GitPush != "off" {
		n += "- \"git push\" and \"git pull\" use the user's login through contain, so remotes show\n  an address at contain.internal. The user may be asked first. If a push is\n  refused, do not retry it. Git LFS is not supported.\n"
	} else {
		missing = append(missing, "pushing with the user's git login")
	}
	if r.BrewInstall != "off" {
		n += "- \"brew install <name>\" works for plain package names. The user may be asked first.\n"
	} else {
		missing = append(missing, "\"brew install\"")
	}
	return n + "- Not available: " + strings.Join(missing, ", ") + ". Ask the user to do those.\n"
}

// gateway answers git push and pull, or is nil if that is off.
func (a *app) gateway(ctx context.Context, px *proxy.Proxy) (*push.Gateway, string) {
	if a.eff.Risks.GitPush == "off" {
		return nil, ""
	}
	repos := push.Remotes(filepath.Join(a.work, ".git", "config"))
	g := &push.Gateway{
		Repos: slices.Clone(a.eff.Repos), AskPush: a.eff.Risks.GitPush == "ask",
		Net: push.Transport(px.Connect), Note: px.Note, Login: push.UserLogin,
	}
	for _, r := range repos {
		host, _, _ := strings.Cut(r, "/")
		g.Allowed = append(g.Allowed, host)
	}
	refused := 0
	yes := func(msg, button string) bool {
		if refused >= 3 { // an agent cannot wear the user down
			return false
		}
		if !ask.Confirm(ctx, msg, button, "Block") {
			refused++
			return false
		}
		refused = 0
		return true
	}
	g.Approve = func(_ context.Context, repo string) bool {
		if !yes("Claude Code wants to use your git login for:\n\n"+repo+"\n\nProject: "+filepath.Base(a.work)+
			"\n\nIt could read this repository and change or delete what is in it. It does not see your login. This is remembered for this project.", "Allow") {
			return false
		}
		if err := a.edit(func(s *config.Saved) { s.Repos = config.Toggle(s.Repos, repo, true) }); err != nil {
			px.Note(repo, true, "allowed by you, but could not be saved: "+err.Error())
		}
		return true
	}
	g.Confirm = func(_ context.Context, repo, what string) bool {
		return yes("Claude Code wants to push to:\n\n"+repo+"\n\n"+what+"\n\nAn update can also replace earlier work.", "Push")
	}
	return g, push.GitConfig(proxy.HelperHost, repos)
}

var formula = regexp.MustCompile(`^[a-z0-9][a-z0-9@+._-]{0,99}$`)

// brew installs packages, outside the lock. Only plain names get through: no
// options, addresses or files, which could bring in the agent's own code.
func (h *helper) brew(w http.ResponseWriter, r *http.Request) {
	fail := func(s string) { fmt.Fprintf(w, "contain: %s\ncontain-exit 1\n", s) }
	names := r.URL.Query()["f"]
	if h.brewMode == "off" || h.brewMode == "" {
		fail("\"brew install\" is switched off. Ask the user to run it, or to set brew_install in contain's settings")
		return
	}
	bad := func(n string) bool { return !formula.MatchString(n) || strings.HasSuffix(n, ".rb") }
	if len(names) == 0 || len(names) > 20 || slices.ContainsFunc(names, bad) {
		fail("only plain package names can be installed, 20 at a time")
		return
	}
	brew := ""
	for _, p := range []string{"/opt/homebrew/bin/brew", "/usr/local/bin/brew"} {
		if _, err := os.Stat(p); err == nil && brew == "" {
			brew = p
		}
	}
	if brew == "" {
		fail("Homebrew is not installed")
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	list := strings.Join(names, ", ")
	if h.brewMode == "ask" {
		if h.brewRefused >= 2 || !ask.Confirm(h.ctx, "Claude Code wants to install with Homebrew:\n\n"+list+
			"\n\nThis runs outside the lock and stays on your Mac. Homebrew may update other packages too.", "Install", "Don't install") {
			h.brewRefused++
			h.note("brew install "+list, false, "refused by you")
			fail("the user did not want to install this")
			return
		}
		h.brewRefused = 0
	}
	if h.note("brew install "+list, true, "brew_install is on") != nil {
		fail("the log cannot be written")
		return
	}
	c := exec.CommandContext(h.ctx, brew, append([]string{"install", "--formula", "--"}, names...)...)
	c.Dir = "/"
	c.Env = append(os.Environ(), "HOMEBREW_NO_ENV_HINTS=1", "HOMEBREW_NO_INSTALL_CLEANUP=1", "NONINTERACTIVE=1")
	c.Cancel = func() error { return c.Process.Signal(os.Interrupt) }
	c.WaitDelay = 10 * time.Second
	out := &flusher{w}
	c.Stdout, c.Stderr = out, out
	if err := c.Run(); err != nil {
		fail(err.Error())
		return
	}
	fmt.Fprintln(w, "contain-exit 0")
}

type flusher struct{ w http.ResponseWriter }

func (f *flusher) Write(b []byte) (int, error) {
	n, err := f.w.Write(b)
	http.NewResponseController(f.w).Flush()
	if err != nil { // the agent stopped listening; let the install finish cleanly
		return len(b), nil
	}
	return n, nil
}

var _ io.Writer = (*flusher)(nil)
