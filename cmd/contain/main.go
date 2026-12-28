// Command contain runs an AI coding agent so that it can only reach the folder
// you are working in.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"contain/internal/agent"
	"contain/internal/ask"
	"contain/internal/config"
	"contain/internal/folder"
	"contain/internal/lock"
	"contain/internal/proxy"
	"contain/internal/term"
)

var version = "dev"

const usage = `contain runs an AI coding agent so it can only reach the folder you are in.

  contain claude [...]      start Claude Code in this folder, locked
  contain init              only make contain.toml, to set the rules before the first start
  contain status            show what an agent can and cannot reach here
  contain check             test the lock in this folder without starting an agent
  contain allow <site>      approve a site for this folder, e.g. registry.npmjs.org
  contain disallow <site>   take that approval back
  contain show <file>       let an agent read a hidden file here, e.g. .env
  contain hide <file>       hide it again
  contain port <number>     let an agent use another program on this Mac, e.g. a database
  contain unport <number>   take that back
  contain changes           list the files the last session changed
  contain undo              put everything back to before the last session
  contain undo <file>       put back one file or folder
  contain undo <number>     go back to before that session
  contain redo              take back the last undo
  contain history           list the saved sessions
  contain log               show the connections made from this folder
  contain config            open the settings file
  contain version
`

type app struct {
	home, data, work, id string
	cfg                  config.Config
	eff                  config.Effective
	here                 []string // paths that start with the project's own name
	saved                config.Saved
	file                 *config.Project // the project's contain.toml, as written
	asks                 []config.Grant  // what it asks for that has no yes yet
	agreed               []string        // what it asks for that has one
	tools                []string        // developer tools in the user's home folder
}

func (a *app) path(p ...string) string { return filepath.Join(append([]string{a.data}, p...)...) }
func (a *app) logPath() string         { return a.path("logs", a.id+".jsonl") }

func say(f string, v ...any) { fmt.Fprintf(os.Stderr, "contain: "+f+"\n", v...) }

func main() {
	code, err := run(os.Args[1:])
	if err != nil {
		say("%v", err)
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}

func run(args []string) (int, error) {
	if len(args) == 0 {
		fmt.Print(usage)
		return 2, nil
	}
	switch args[0] {
	case "help", "-h", "--help":
		fmt.Print(usage)
		return 0, nil
	case "version", "--version":
		fmt.Println("contain", version)
		return 0, nil
	case "config":
		return 0, openConfig()
	case "init", "claude", "status", "check", "log", "allow", "disallow", "show", "hide", "port", "unport", "changes", "undo", "redo", "history":
	case "codex":
		return 1, errors.New("Codex is not supported yet, only Claude Code is")
	default:
		return 2, fmt.Errorf("unknown command %q. Run \"contain help\"", args[0])
	}
	a, err := newApp()
	if err != nil {
		return 1, err
	}
	switch args[0] {
	case "init":
		if err := config.Init(a.work); err != nil {
			return 1, err
		}
		fmt.Printf("Created %s. Edit it, then run \"contain claude\".\n", filepath.Join(a.work, config.ProjectFile))
		return 0, nil
	case "claude":
		return a.claude(args[1:])
	case "status":
		return 0, a.status()
	case "check":
		return 0, a.check()
	case "log":
		return 0, a.showLog()
	case "history":
		return 0, a.showHistory()
	case "changes":
		return 0, a.showChanges(args[1:])
	case "undo", "redo":
		return 0, a.undo(args[1:], args[0] == "redo")
	}
	if len(args) != 2 {
		return 2, fmt.Errorf("use: contain %s <%s>", args[0], map[string]string{"allow": "site", "disallow": "site", "show": "file", "hide": "file", "port": "number", "unport": "number"}[args[0]])
	}
	switch args[0] {
	case "show", "hide":
		return 0, a.showFile(args[1], args[0] == "show")
	case "port", "unport":
		return 0, a.openPort(args[1], args[0] == "port")
	}
	return 0, a.approve(args[1], args[0] == "allow")
}

func dataDir() (home, data string, err error) {
	u, err := user.Current()
	if err != nil {
		return "", "", err
	}
	if home, err = folder.Canonical(u.HomeDir); err != nil {
		return "", "", err
	}
	data = filepath.Join(home, ".contain")
	if d := os.Getenv("CONTAIN_DIR"); d != "" { // used by the tests
		if err := os.MkdirAll(d, 0o700); err != nil {
			return "", "", err
		}
		if data, err = folder.Canonical(d); err != nil {
			return "", "", err
		}
	}
	return home, data, folder.EnsureRealDir(data)
}

func newApp() (*app, error) {
	home, data, err := dataDir()
	if err != nil {
		return nil, err
	}
	a := &app{home: home, data: data}
	wd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	if a.work, err = folder.Check(wd, home, data); err != nil {
		return nil, err
	}
	a.id = folder.ID(a.work)
	for _, d := range []string{a.path("logs"), a.path("canary"), a.path("login", "claude")} {
		if err := folder.EnsureRealDir(d); err != nil {
			return nil, err
		}
	}
	if made, err := config.Create(a.path("config.toml")); err != nil {
		return nil, err
	} else if made {
		say("created your settings file: %s", a.path("config.toml"))
	}
	if a.cfg, err = config.Load(a.path("config.toml")); err != nil {
		return nil, err
	}
	ap, err := config.LoadSaved(a.path("approvals.json"))
	if err != nil {
		return nil, err
	}
	a.saved = ap[a.work]
	if a.file, err = a.cfg.LoadProject(a.work, home); err != nil {
		return nil, err
	}
	return a, a.settle()
}

func (a *app) spec(programs string, proxyPort int, tty string) (lock.Spec, error) {
	s := lock.Spec{
		Workdir: a.work, Home: a.path("projects", a.id, "home"), Tmp: a.path("projects", a.id, "tmp"),
		Programs: append([]string{programs}, a.tools...), ReadOnly: a.eff.ReadOnlyFolders, Shared: a.shared(),
		Hide: a.eff.Hide, Show: a.eff.Show, Protect: slices.Concat(a.eff.Protect, a.eff.ReadOnly, []string{config.ProjectFile}),
		ProxyPort: proxyPort, LocalPorts: a.eff.LocalPorts, TTY: tty, Servers: a.eff.On.LocalServers,
	}
	if s.Servers {
		var err error
		if s.BusyPorts, err = lock.BusyPorts(); err != nil {
			return s, err
		}
	}
	if err := a.dockerSpec(&s); err != nil {
		return s, err
	}
	for _, d := range []string{s.Home, s.Tmp} {
		if err := folder.EnsureRealDir(d); err != nil {
			return s, err
		}
	}
	return s, nil
}

// The agent starts with an almost empty environment. Tokens in the user's
// shell are not passed on unless named in pass_env.
func (a *app) env(s lock.Spec, extra []string) []string {
	proxyURL := fmt.Sprintf("http://127.0.0.1:%d", s.ProxyPort)
	path := agent.Path(os.Getenv("PATH"), filepath.Join(s.Home, agent.BinDir), append(lock.SystemPrograms(), a.tools...))
	const local = "localhost,127.0.0.1,::1"
	env := []string{
		"PATH=" + path, "CONTAIN_PATH=" + path, "CONTAIN_HELPER=" + proxyURL, "NO_PROXY=" + local, "no_proxy=" + local,
		"HOME=" + s.Home, "TMPDIR=" + s.Tmp, "SHELL=/bin/zsh", "CONTAIN=1", "CONTAIN_WORK=" + a.work,
		"HTTPS_PROXY=" + proxyURL, "https_proxy=" + proxyURL, "HTTP_PROXY=" + proxyURL, "http_proxy=" + proxyURL,
		"TMPPREFIX=" + filepath.Join(s.Tmp, "zsh"), // or zsh empties the file in "cat > file <<END"
		"NODE_USE_ENV_PROXY=1", "GIT_TEMPLATE_DIR=", "GIT_CONFIG_SYSTEM=" + filepath.Join(s.Home, agent.GitIdentityFile),
	}
	if slices.ContainsFunc(a.tools, func(t string) bool { return strings.HasSuffix(t, "/.rustup/toolchains") }) {
		env = append(env, "RUSTUP_HOME="+filepath.Join(a.home, ".rustup"))
	}
	if a.eff.On.GoDownloads {
		// Go programs normally ask a macOS service to check certificates. That
		// service stays blocked; this makes them check against a file instead.
		env = append(env, "SSL_CERT_FILE=/private/etc/ssl/cert.pem", "GODEBUG=x509sslcertoverrideplatform=1")
	}
	env = append(env, dockerEnv(s)...)
	pass := append([]string{"TERM", "COLORTERM", "TERM_PROGRAM", "TERM_PROGRAM_VERSION", "LANG", "LC_ALL", "LC_CTYPE", "TZ", "USER", "LOGNAME"}, a.eff.PassEnv...)
	for _, k := range pass {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return append(env, extra...)
}

func (a *app) claude(args []string) (int, error) {
	if err := lock.Available(); err != nil {
		return 1, err
	}
	bin, programs, err := agent.Claude()
	if err != nil {
		return 1, err
	}
	if err := a.createProject(); err != nil {
		return 1, err
	}
	if err := a.askProject(); err != nil {
		return 1, err
	}
	if err := a.askHidden(); err != nil {
		return 1, err
	}
	if err := a.rememberHere(); err != nil {
		return 1, err
	}
	rec := a.record()
	defer rec.stop()
	logf, err := proxy.OpenLog(a.logPath())
	if err != nil {
		return 1, err
	}
	defer logf.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	px := &proxy.Proxy{Log: logf, Policy: &proxy.Policy{
		Unknown: a.eff.UnknownSites, Sites: slices.Concat(agent.ClaudeSites, a.eff.Sites, a.dockerSites()),
		OwnNetwork: a.eff.On.HomeNetwork,
		Ask: func(_ context.Context, site string, own bool) ask.Answer {
			return ask.Site(ctx, "Claude Code", site, filepath.Base(a.work), own)
		},
		Save: func(site string) error { return a.save(site, true) },
	}}
	port, err := px.Start()
	if err != nil {
		return 1, err
	}
	defer px.Close()

	master, slave, err := term.Open()
	if err != nil {
		return 1, err
	}
	tty := ""
	if slave != nil {
		tty = slave.Name()
	}
	s, err := a.spec(programs, port, tty)
	if err != nil {
		return 1, err
	}
	ses, err := a.open(s.Home)
	if err != nil {
		return 1, err
	}
	defer ses.close()
	s.Marker, s.Writable = ses.marker, ses.writable
	if s.Names, err = s.OtherNames(); err != nil {
		return 1, err
	}
	for _, f := range s.Names.Lost {
		say("WARNING: %q has a second name, maybe in a folder that contain cannot open. The agent may be able to use the file through that.", strings.TrimPrefix(f, a.work+"/"))
	}
	if err := a.dockerConfig(s, ses.home); err != nil {
		return 1, err
	}
	h := &helper{ctx: ctx, marker: ses.marker, brewMode: a.eff.Risks.BrewInstall, note: px.Note}
	gw, gitConfig := a.gateway(ctx, px)
	if gw != nil {
		h.git = gw
	}
	px.Helper = h
	profile, err := lock.Profile(s)
	if err != nil {
		return 1, err
	}
	if err := lock.Preflight(profile, s, a.path("canary")); err != nil {
		return 1, fmt.Errorf("THE LOCK IS NOT WORKING, so Claude was not started: %w", err)
	}
	shared := a.path("login", "claude")
	if err := agent.LoginIn(shared, s.Home, a.notes()); err != nil {
		return 1, fmt.Errorf("could not prepare the login: %w", err)
	}

	name, email := "", ""
	if a.eff.On.GitIdentity {
		name, email = agent.GitIdentity()
	}
	if err := agent.WriteGitIdentity(s.Home, name, email, gitConfig); err != nil {
		return 1, fmt.Errorf("could not prepare git: %w", err)
	}

	say("locked to %s", a.work)
	for _, r := range a.warnings() {
		say("RISKY: %s", r)
	}
	for _, p := range a.unmatched(func(p config.Project) []string { return p.ReadOnly }) {
		say("WARNING: read_only %q matches no file here, so it protects nothing yet. Check the spelling.", p)
	}
	for _, p := range a.unmatched(func(p config.Project) []string { return p.Hide }) {
		say("WARNING: hide %q matches no file here, so it hides nothing yet. Check the spelling.", p)
	}
	if a.eff.UnknownSites == "allow" {
		say("WARNING: every site is allowed. Claude could send this project anywhere.")
	}
	c := lock.Command(profile, a.env(s, agent.ClaudeEnv(s.Tmp)), append([]string{bin}, args...))
	c.Dir = a.work
	protected, err := lock.Matcher(a.work, a.eff.Protect)
	if err != nil {
		return 1, err
	}
	watched := func(p string) bool { return protected(p) || agent.Instructions(p) }
	before := agent.Look(a.work, watched, lookFor)
	versions, err := a.gitVersions(s, profile)
	if err != nil {
		return 1, err
	}
	if err := ses.start(); err != nil {
		return 1, err
	}
	go a.watchSettings(ctx)
	code, err := term.Run(c, master, slave)
	ses.close()

	if e := agent.LoginOut(shared, s.Home); e != nil {
		say("the login was not saved: %v", e)
	}
	// Changes to these were either made or already checked by contain.
	rec.end()
	a.afterwards(px, before, protected, append(ses.writable, filepath.Join(a.work, ".git", "config")))
	versions()
	return code, err
}

// lookFor limits the search for planted files, once before and once after a session.
const lookFor = 5 * time.Second

func (a *app) afterwards(px *proxy.Proxy, before agent.Snapshot, protected func(string) bool, guarded []string) {
	if n := px.Blocked.Load(); n > 0 {
		say("%d connection attempts were blocked. See them with: contain log", n)
	}
	now := agent.Look(a.work, func(p string) bool { return protected(p) || agent.Instructions(p) }, lookFor)
	repos, files, closed := now.Since(before)
	var told []string
	files = slices.DeleteFunc(files, func(f string) bool {
		if protected(f) {
			return false
		}
		told = append(told, strings.Trim(strconv.Quote(strings.TrimPrefix(f, a.work+"/")), `"`))
		return true
	})
	if n := len(told); n > 5 {
		told = append(told[:5], fmt.Sprintf("and %d more", n-5))
	}
	if len(told) > 0 {
		say("NOTE: %s changed during the session", strings.Join(told, ", "))
	}
	files = slices.DeleteFunc(files, func(f string) bool { return slices.Contains(guarded, f) }) // already dealt with
	a.list(repos, "NOTE: new git repositories in this project:")
	a.list(files, "NOTE: these files changed during the session:")
	a.list(closed, "NOTE: contain could not look inside these folders:")
	if !before.Complete || !now.Complete {
		say("this project is too large to check every folder for planted git hooks and editor tasks.")
	}
}

// gitVersions looks at what git holds now. The function it returns looks again
// and tells about other versions of files that the agent may not change.
func (a *app) gitVersions(s lock.Spec, profile string) (func(), error) {
	program := agent.FindGit()
	if program == "" {
		return func() {}, nil
	}
	protected, err := lock.Matcher(a.work, s.Protect)
	if err != nil {
		return nil, err
	}
	g := &agent.Git{Workdir: a.work, Protected: protected, Run: func(argv []string) *exec.Cmd {
		return lock.Command(profile, a.env(s, nil), append([]string{program}, argv[1:]...))
	}}
	before, err1 := g.Look(lookFor)
	return func() {
		now, err2 := g.Look(lookFor)
		found, err3 := g.Since(before, now)
		if len(found) > 0 {
			say("NOTE: git now holds another version of these protected files:")
			for i, f := range found {
				if i == 20 {
					fmt.Fprintf(os.Stderr, "    and %d more\n", len(found)-i)
					break
				}
				fmt.Fprintf(os.Stderr, "    %s\n", f)
			}
		}
		if err := errors.Join(err1, err2, err3); err != nil {
			say("could not fully check git for other versions of protected files: %v", err)
		}
	}, nil
}

func (a *app) list(paths []string, title string) {
	if len(paths) == 0 {
		return
	}
	say("%s", title)
	for i, p := range paths {
		if i == 20 {
			fmt.Fprintf(os.Stderr, "    and %d more\n", len(paths)-i)
			break
		}
		fmt.Fprintf(os.Stderr, "    %q\n", strings.TrimPrefix(p, a.work+"/"))
	}
}

// unmatched returns the entries in one of this project's lists that fit no file,
// which is most likely a typing mistake.
func (a *app) unmatched(list func(config.Project) []string) []string {
	var out []string
	var mine [][]string
	if a.file != nil {
		mine = append(mine, list(*a.file))
	}
	for dir, p := range a.cfg.Projects {
		if d, err := folder.Canonical(dir); err == nil && d == a.work {
			mine = append(mine, list(p))
		}
	}
	for _, pats := range mine {
		for _, pat := range pats {
			m, err := lock.Matcher(a.work, a.fromHere([]string{pat}))
			if err != nil {
				continue // already refused when the settings were read
			}
			found, seen := false, 0
			filepath.WalkDir(a.work, func(f string, _ os.DirEntry, err error) error {
				if seen++; seen > 100000 {
					found = true // too large to be sure, so say nothing
				} else if err == nil && f != a.work {
					found = m(f)
				}
				if found {
					return filepath.SkipAll
				}
				return nil
			})
			if !found {
				out = append(out, pat)
			}
		}
	}
	return out
}

func (a *app) check() error {
	_, programs, err := agent.Claude()
	if err != nil {
		return err
	}
	s, err := a.spec(programs, 1, "")
	if err != nil {
		return err
	}
	profile, err := lock.Profile(s)
	if err != nil {
		return err
	}
	if err := lock.Preflight(profile, s, a.path("canary")); err != nil {
		return fmt.Errorf("THE LOCK IS NOT WORKING: %w", err)
	}
	fmt.Println("The lock works here. Reading, creating and deleting files outside this folder, and direct connections, were all blocked.")
	return nil
}

func (a *app) edit(f func(*config.Saved)) error {
	return config.EditSaved(a.path("approvals.json"), a.work, f)
}

func (a *app) save(site string, add bool) error {
	return a.edit(func(s *config.Saved) { s.Sites = config.Toggle(s.Sites, site, add) })
}

func (a *app) showFile(name string, show bool) error {
	if err := lock.CheckPattern(name); err != nil {
		return err
	}
	if err := a.edit(func(s *config.Saved) {
		s.Show, s.Hidden = config.Toggle(s.Show, name, show), config.Toggle(s.Hidden, name, !show)
	}); err != nil {
		return err
	}
	if show {
		fmt.Printf("Agents may now read %s in %s. Restart a running agent.\n", name, a.work)
	} else {
		fmt.Printf("%s is no longer shown because of an earlier answer. Restart a running agent.\n", name)
	}
	return nil
}

func (a *app) openPort(arg string, open bool) error {
	n, err := strconv.Atoi(arg)
	if err != nil || n < 1 || n > 65535 || n >= lock.FirstProxyPort && n <= lock.LastProxyPort {
		return fmt.Errorf("%q is not a port that can be opened", arg)
	}
	if err := a.edit(func(s *config.Saved) { s.Ports = config.Toggle(s.Ports, n, open) }); err != nil {
		return err
	}
	if open {
		fmt.Printf("Agents in %s may now use whatever runs on port %d. Restart a running agent.\n", a.work, n)
	} else {
		fmt.Printf("Port %d is closed again, unless your settings file opens it.\n", n)
	}
	return nil
}

func (a *app) approve(arg string, add bool) error {
	site, err := config.Site(arg)
	if err != nil {
		return err
	}
	if err := a.save(site, add); err != nil {
		return err
	}
	if add {
		fmt.Printf("%s is approved for %s. An agent that is already running must be restarted.\n", site, a.work)
		return nil
	}
	fmt.Printf("%s is no longer approved from the pop-up or \"contain allow\" for %s.\n", site, a.work)
	if slices.Contains(a.cfg.For(a.work, config.Saved{}, folder.Canonical).Sites, site) {
		fmt.Println("It is still approved in your settings file (\"contain config\") or this project's contain.toml.")
	}
	return nil
}

func (a *app) status() error {
	list := func(v []string) string {
		if len(v) == 0 {
			return "none"
		}
		return strings.Join(v, ", ")
	}
	unknown := map[string]string{"ask": "ask you with a pop-up", "block": "blocked", "allow": "ALL ALLOWED - an agent can send this project anywhere"}
	project := "none yet (the first start makes contain.toml)"
	if a.file != nil {
		project = config.ProjectFile
		if len(a.asks) > 0 {
			var keys []string
			for _, g := range a.asks {
				keys = append(keys, g.Key)
			}
			project += ", except what still needs your yes: " + strings.Join(keys, ", ")
		}
	}
	fmt.Printf(`Folder:  %s
Project settings:  %s

An agent here can
  read and change     everything in this folder, except as listed below
  read                %s
  connect to          %s
  other sites         %s
  run local servers   %s
  use local programs  %s
  see variables       %s

Conveniences (change them with "contain config")
  git_setup           %s
  git_identity        %s
  remember_choices    %s
  go_downloads        %s
  home_tools          %s
  home_network        %s

Risky options, off unless you switch them on
  git_push            %s
  brew_install        %s
  shared_tmp          %s
  docker              %s

Undo                  %s

In this folder it cannot
  read                %s
    except            %s
  change              %s
  change (your list)  %s

It cannot reach your other files, Keychain, clipboard, screen or other apps.
Anything it can read, it can send to the sites above, and the agent's maker
sees your messages and whatever the agent reads.
`, a.work, project, list(a.eff.ReadOnlyFolders), list(slices.Concat(agent.ClaudeSites, a.eff.Sites)), unknown[a.eff.UnknownSites],
		onOff(a.eff.On.LocalServers, "yes, except on ports your other programs use"),
		list(strings.Fields(strings.Trim(fmt.Sprint(a.eff.LocalPorts), "[]"))), list(a.eff.PassEnv),
		onOff(a.eff.On.GitSetup, "on"), onOff(a.eff.On.GitIdentity, "on"), onOff(a.eff.On.RememberChoices, "on"),
		onOff(a.eff.On.GoDownloads, "on"), onOff(a.eff.On.HomeTools, "on"), onOff(a.eff.On.HomeNetwork, "ask first"),
		a.eff.Risks.GitPush, a.eff.Risks.BrewInstall, onOff(a.eff.Risks.SharedTmp, "ON"), onOff(a.eff.Risks.Docker, "ON - the agent can reach every file through it"),
		onOff(a.eff.Undo.Enabled, fmt.Sprintf("on, for the last %d sessions", a.eff.Undo.Keep)),
		list(a.eff.Hide), list(a.eff.Show), list(a.eff.Protect), list(a.eff.ReadOnly))
	return nil
}

func (a *app) showLog() error {
	f, err := os.Open(a.logPath())
	if errors.Is(err, os.ErrNotExist) {
		fmt.Println("No connections yet from this folder.")
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e proxy.Entry
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		verdict := "BLOCKED"
		if e.Allowed {
			verdict = "allowed"
		}
		// The address comes from the agent; %q keeps it from controlling the terminal.
		fmt.Printf("%s  %s  %s  (%s)\n", e.Time.Local().Format("2006-01-02 15:04:05"), verdict, strings.Trim(fmt.Sprintf("%q", e.Site), `"`), e.Reason)
	}
	return sc.Err()
}

func openConfig() error {
	_, data, err := dataDir()
	if err != nil {
		return err
	}
	p := filepath.Join(data, "config.toml")
	if _, err := config.Create(p); err != nil {
		return err
	}
	fmt.Println(p)
	if ed := os.Getenv("EDITOR"); ed != "" {
		c := exec.Command("/bin/sh", "-c", ed+` "$1"`, "sh", p)
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		return c.Run()
	}
	return exec.Command("/usr/bin/open", "-t", p).Run()
}

func onOff(v bool, on string) string {
	if v {
		return on
	}
	return "off"
}
