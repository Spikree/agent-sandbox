package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/BurntSushi/toml"
)

// ProjectFile holds a project's own settings, in the project folder. The agent
// cannot change it, but others can: it may arrive with a downloaded project or a
// merge. So it may make things stricter freely, and looser only once the user
// has said yes to that very setting. See Limit.
const ProjectFile = "contain.toml"

// LogFile is where contain writes its messages for the user, also in the project
// folder. It is hidden from the agent unless the user shows it, and the agent can
// never change it.
const LogFile = "contain.log"

// unknown stops contain: the setting may be a protection that the user counts on.
func unknown(path string, u toml.Key) error {
	return fmt.Errorf("%s: unknown setting %q. Check the spelling, or update contain", path, u.String())
}

func parseProject(path, text string) (p Project, err error) {
	md, err := toml.Decode(text, &p)
	if err != nil {
		return p, fmt.Errorf("%s: %w", path, err)
	}
	if u := md.Undecoded(); len(u) > 0 {
		return p, unknown(path, u[0])
	}
	return p, nil
}

// LoadProject reads the project's file, if there is one.
func (c Config) LoadProject(work, home string) (*Project, error) {
	path := filepath.Join(work, ProjectFile)
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if errors.Is(err, syscall.ELOOP) {
		return nil, fmt.Errorf("%s is a link; it must be an ordinary file", path)
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() || st.Size() > 1<<20 {
		return nil, fmt.Errorf("%s is not an ordinary file", path)
	}
	b, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return nil, err
	}
	p, err := parseProject(path, string(b))
	if err != nil {
		return nil, err
	}
	for i, d := range p.ReadOnlyFolders { // people have their projects in different places
		if rest, ok := strings.CutPrefix(d, "~/"); ok {
			p.ReadOnlyFolders[i] = filepath.Join(home, rest)
		} else if !filepath.IsAbs(d) {
			p.ReadOnlyFolders[i] = filepath.Join(work, d)
		}
	}
	only := c
	only.Projects = map[string]Project{work: p}
	return &p, only.check(path)
}

// Grant is one setting of a project file that gives the agent more than the
// user's own settings do.
type Grant struct{ Key, Why string }

var rank = map[string]int{"off": 0, "block": 0, "ask": 1, "allow": 2}

// Key names one entry of a list, for a Grant or a guard.
func Key(list, item string) string { return fmt.Sprintf("%s: %q", list, item) }

// Limit takes out of p everything that loosens base without a yes. It returns
// what p asks for, approved or not.
func (p Project) Limit(base Effective, approved func(key string) bool) (Project, []Grant) {
	var asks []Grant
	ok := func(why, key string, a ...any) bool {
		g := Grant{fmt.Sprintf(key, a...), why}
		asks = append(asks, g)
		return approved(g.Key)
	}
	list := func(name, why string, items []string, have func(string) bool) []string {
		var out []string
		for _, s := range items {
			if have(s) || ok(why, "%s", Key(name, s)) {
				out = append(out, s)
			}
		}
		return out
	}
	among := func(have []string) func(string) bool {
		return func(s string) bool { return slices.Contains(have, s) }
	}
	level := func(name, why string, v **string, now string) {
		if *v != nil && rank[**v] > rank[now] && !ok(why, "%s = %q", name, **v) {
			*v = nil
		}
	}
	turnOn := func(name, why string, v **bool, now bool) {
		if *v != nil && **v && !now && !ok(why, "%s = true", name) {
			*v = nil
		}
	}
	r := &p.Risky
	turnOn("risky.docker", "use your Docker, and through it ANY file on this Mac", &r.Docker, base.Risks.Docker)
	level("risky.git_push", "push and pull with your git login", &r.GitPush, base.Risks.GitPush)
	level("risky.brew_install", "install Homebrew programs on this Mac", &r.BrewInstall, base.Risks.BrewInstall)
	turnOn("risky.shared_tmp", "read and change other programs' files in /tmp", &r.SharedTmp, base.Risks.SharedTmp)
	if p.UnknownSites != "" && rank[p.UnknownSites] > rank[base.UnknownSites] {
		why := "connect to new sites after asking you"
		if p.UnknownSites == "allow" {
			why = "connect to ANY site without asking"
		}
		if !ok(why, "unknown_sites = %q", p.UnknownSites) {
			p.UnknownSites = ""
		}
	}
	p.AllowSites = list("allow_sites", "connect there without asking", p.AllowSites, func(s string) bool {
		n, err := Site(s)
		return err == nil && slices.Contains(base.Sites, n)
	})
	_, shown := base.HideLists()
	p.Show = list("show", "read this file, which is hidden otherwise", p.Show, among(shown))
	p.ReadOnlyFolders = list("read_only_folders", "read this folder outside the project", p.ReadOnlyFolders, among(base.ReadOnlyFolders))
	p.PassEnv = list("pass_env", "see this variable from your terminal", p.PassEnv, among(base.PassEnv))
	p.Unprotect = list("unprotect", "change this, which other programs may run outside the lock", p.Unprotect, func(s string) bool { return !slices.Contains(base.Protect, s) })
	var ports []int
	for _, n := range p.LocalPorts {
		if slices.Contains(base.LocalPorts, n) || ok("use the program on this port of your Mac", "local_ports: %d", n) {
			ports = append(ports, n)
		}
	}
	p.LocalPorts = ports
	f, on := &p.Features, base.On
	const why = "switched off in your own settings"
	turnOn("features.git_setup", why, &f.GitSetup, on.GitSetup)
	turnOn("features.git_identity", why, &f.GitIdentity, on.GitIdentity)
	turnOn("features.remember_choices", why, &f.RememberChoices, on.RememberChoices)
	turnOn("features.go_downloads", why, &f.GoDownloads, on.GoDownloads)
	turnOn("features.home_network", why, &f.HomeNetwork, on.HomeNetwork)
	turnOn("features.local_servers", why, &f.LocalServers, on.LocalServers)
	turnOn("features.home_tools", why, &f.HomeTools, on.HomeTools)
	return p, asks
}

// Guards lists what p protects, to notice if some of it disappears.
func (p Project) Guards() []string {
	var out []string
	for _, s := range p.ReadOnly {
		out = append(out, Key("read_only", s))
	}
	for _, s := range p.Hide {
		out = append(out, Key("hide", s))
	}
	return out
}

// ProjectTemplate is what "contain init" writes.
const ProjectTemplate = `# contain settings for this project. Keep this file in git: everyone who works on
# the project with contain then gets the same settings.
#
# The agent can read this file but not change it. Changes count from the next time
# you start contain. Settings that give the agent more are listed then, and count
# only after you say yes.

# Sites this project needs.
allow_sites = [
  # "registry.npmjs.org",
]

# Files the agent may read but never change: a name, a path or folder from here,
# or an ending such as "*.sql".
#   "Main.java"    every Main.java, in all folders. The agent cannot create one either
#   "/Main.java"   only the one in this folder
read_only = [
  # "src/billing.ts",
]

# More files the agent must not read, written the same way. .env, keys and the like
# are hidden already. "contain hide" and "contain show" change these lists for you.
hide = []

# unknown_sites = "block"         # "ask" (default), "block" or "allow" for all other sites
# show = [".env.test"]            # let the agent read a file that is hidden by default
# local_ports = [5432]            # let it use another program on this Mac, such as a database
# read_only_folders = ["../lib"]  # let it read another folder
# pass_env = ["NODE_ENV"]         # hand over variables from your terminal
# unprotect = [".vscode"]         # let it change files that are protected by default

# Conveniences, all on. For example:
[features]
# git_setup = false

# What "contain undo" can take back. These win over your own settings.
[undo]
# enabled = false
# keep = 10                       # how many sessions
# max_file = "50MB"               # bigger files are not saved
# skip = ["node_modules", "data"] # folders that are not saved; replaces the usual list

# ----------------------------------------------------------------------------
# WARNING: RISKY OPTIONS
#
# Everything below is OFF. Each option lets the agent do something outside this
# folder. Read what it does before you remove the # in front of it.
# ----------------------------------------------------------------------------
[risky]

` + riskyOptions

// Init writes the project's file if there is none yet.
func Init(work string) error {
	f, err := os.OpenFile(filepath.Join(work, ProjectFile), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("this project already has a %s", ProjectFile)
	}
	if err != nil {
		return err
	}
	_, err = f.WriteString(ProjectTemplate)
	return errors.Join(err, f.Close())
}
