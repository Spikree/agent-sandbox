// Package config reads the settings file. The file lives outside the lock, so
// an agent can neither read nor change it.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"contain/internal/lock"
)

type Files struct {
	Hide    []string `toml:"hide"`
	Show    []string `toml:"show"`
	Protect []string `toml:"protect"`
	// ReadOnly is the user's own list. Unlike Protect it has no defaults to lose.
	ReadOnly []string `toml:"read_only"`
}

// Features are conveniences that are on unless switched off. Each is built so
// that it does not open a way out of the lock; see the README.
type Features struct {
	GitSetup        *bool `toml:"git_setup"`
	GitIdentity     *bool `toml:"git_identity"`
	RememberChoices *bool `toml:"remember_choices"`
	GoDownloads     *bool `toml:"go_downloads"`
	HomeNetwork     *bool `toml:"home_network"`
	LocalServers    *bool `toml:"local_servers"`
	HomeTools       *bool `toml:"home_tools"`
}

type On struct{ GitSetup, GitIdentity, RememberChoices, GoDownloads, HomeNetwork, LocalServers, HomeTools bool }

func (f Features) over(o On) On {
	for dst, v := range map[*bool]*bool{&o.GitSetup: f.GitSetup, &o.GitIdentity: f.GitIdentity, &o.RememberChoices: f.RememberChoices,
		&o.GoDownloads: f.GoDownloads, &o.HomeNetwork: f.HomeNetwork, &o.LocalServers: f.LocalServers, &o.HomeTools: f.HomeTools} {
		if v != nil {
			*dst = *v
		}
	}
	return o
}

// Risky options are off unless the user switches them on. Each one gives the
// agent something that reaches beyond the project folder.
type Risky struct {
	Docker      *bool   `toml:"docker"`
	GitPush     *string `toml:"git_push"`
	BrewInstall *string `toml:"brew_install"`
	SharedTmp   *bool   `toml:"shared_tmp"`
}

// Risks is the outcome. GitPush and BrewInstall are "off", "ask" or "allow".
type Risks struct {
	Docker               bool
	GitPush, BrewInstall string
	SharedTmp            bool
}

func (r Risky) over(o Risks) Risks {
	if r.Docker != nil {
		o.Docker = *r.Docker
	}
	if r.GitPush != nil {
		o.GitPush = *r.GitPush
	}
	if r.BrewInstall != nil {
		o.BrewInstall = *r.BrewInstall
	}
	if r.SharedTmp != nil {
		o.SharedTmp = *r.SharedTmp
	}
	return o
}

func (r Risky) check() error {
	for name, v := range map[string]*string{"git_push": r.GitPush, "brew_install": r.BrewInstall} {
		if v != nil && *v != "off" && *v != "ask" && *v != "allow" {
			return fmt.Errorf("%s must be \"off\", \"ask\" or \"allow\", not %q", name, *v)
		}
	}
	return nil
}

// Undo says what contain saves before and after each session.
type Undo struct {
	Enabled *bool    `toml:"enabled"`
	Keep    *int     `toml:"keep"`
	Skip    []string `toml:"skip"`
	MaxFile *string  `toml:"max_file"`
}

// Saves is the outcome.
type Saves struct {
	Enabled bool
	Keep    int
	Skip    []string
	MaxFile int64
}

// DefaultSkip lists folders that a tool can make again.
var DefaultSkip = []string{
	"node_modules", ".venv", "venv", "__pycache__", ".next", ".nuxt", ".turbo", ".cache",
	"target", "Pods", ".gradle", ".build", "DerivedData", ".terraform", ".tox",
}

func (u Undo) over(o Saves) Saves {
	if u.Enabled != nil {
		o.Enabled = *u.Enabled
	}
	if u.Keep != nil {
		o.Keep = *u.Keep
	}
	if u.Skip != nil {
		o.Skip = u.Skip
	}
	if u.MaxFile != nil {
		o.MaxFile, _ = size(*u.MaxFile) // checked when it was read
	}
	return o
}

func (u Undo) check() error {
	if u.Keep != nil && (*u.Keep < 1 || *u.Keep > 1000) {
		return errors.New("undo: keep must be from 1 to 1000. To switch undo off, use enabled = false")
	}
	if u.MaxFile != nil {
		if _, err := size(*u.MaxFile); err != nil {
			return err
		}
	}
	for _, s := range u.Skip {
		if err := lock.CheckPattern(s); err != nil {
			return err
		}
	}
	return nil
}

var sizeText = regexp.MustCompile(`^([1-9][0-9]{0,5}) ?(KB|MB|GB)$`)

func size(s string) (int64, error) {
	m := sizeText.FindStringSubmatch(strings.ToUpper(strings.TrimSpace(s)))
	if m == nil {
		return 0, fmt.Errorf("undo: max_file must be a size like \"50MB\", not %q", s)
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	return n * map[string]int64{"KB": 1e3, "MB": 1e6, "GB": 1e9}[m[2]], err
}

type Project struct {
	Undo            Undo     `toml:"undo"`
	Risky           Risky    `toml:"risky"`
	Features        Features `toml:"features"`
	UnknownSites    string   `toml:"unknown_sites"`
	AllowSites      []string `toml:"allow_sites"`
	ReadOnlyFolders []string `toml:"read_only_folders"`
	Show            []string `toml:"show"`
	Hide            []string `toml:"hide"`
	ReadOnly        []string `toml:"read_only"`
	Unprotect       []string `toml:"unprotect"`
	PassEnv         []string `toml:"pass_env"`
	LocalPorts      []int    `toml:"local_ports"`
}

type Config struct {
	Level        string             `toml:"level"`
	UnknownSites string             `toml:"unknown_sites"`
	AllowSites   []string           `toml:"allow_sites"`
	PassEnv      []string           `toml:"pass_env"`
	Files        Files              `toml:"files"`
	Features     Features           `toml:"features"`
	Risky        Risky              `toml:"risky"`
	Undo         Undo               `toml:"undo"`
	Projects     map[string]Project `toml:"projects"`
	File         *Project           `toml:"-"` // the project's own file, already limited
}

func Defaults() Config {
	return Config{
		Level: "standard", UnknownSites: "ask",
		Files: Files{
			Hide: []string{".env", ".env.*", ".envrc", "*.pem", "*.key", "id_rsa", "id_ed25519", ".netrc", ".npmrc", ".pypirc"},
			Show: []string{".env.example", ".env.sample", ".env.template", "*cacert.pem"},
			Protect: []string{
				"**/.git/hooks", "**/.git/config", "**/.git/config.worktree", "**/.git/commondir", "**/.git/modules",
				".gitmodules", ".husky", ".vscode", ".idea", ".cursor", ".claude", ".codex", ".mcp.json",
			},
		},
	}
}

const riskyOptions = `# git_push: push and pull with your git login.
#   The agent CAN  change, overwrite or delete branches and tags in the online
#                  repositories of this project, publish your code there, and
#                  start whatever runs there after a push, such as a deployment.
#                  It can also read those repositories if they are private.
#   It CANNOT      see your password or token, or use other repositories.
#   contain asks once for each repository.
#   "ask"          also asks before every push, and shows the branches
#   "allow"        pushes without asking again
# git_push = "ask"

# brew_install: install programs with Homebrew.
#   The agent CAN  add programs from Homebrew to your Mac. They and their install
#                  steps run outside the lock, and stay after the session.
#                  Homebrew may also update programs you already have.
#   It CANNOT      install apps (casks), its own packages, or packages by address.
#   "ask"          asks before every install, and shows the names
#   "allow"        installs without asking
# brew_install = "ask"

# docker: use Docker on this Mac.
#   The agent CAN  do everything you can do with Docker: build and run containers,
#                  and use or delete all your images, containers and volumes.
#                  Through a container it can also read, change and delete ANY of
#                  your files, not only this project, and use the internet without
#                  asking or being logged. A hostile agent is NOT held back by the
#                  lock while this is on.
# docker = true

# shared_tmp: use the /tmp folder that all programs on this Mac share.
#   The agent CAN  read, change and delete what your other programs keep in /tmp,
#                  and leave files there. If another program trusts a file in
#                  /tmp, the agent may be able to run commands outside the lock.
#                  There is no question and no log.
# shared_tmp = true
`

const Template = `# contain settings for ALL projects. The agent cannot read or change this file.
# Each project has a contain.toml in its own folder, made at the first start. It
# adds to this file and can be shared through git.
#
# Changes apply the next time you start an agent.

# What to do when the agent wants a site that is not approved:
#   "ask"    show a pop-up (default)
#   "block"  refuse without asking
#   "allow"  allow every site. The agent can then send your project anywhere.
#            Connections are still logged.
unknown_sites = "ask"

# Sites every project may use.
allow_sites = []

# Files the agent may read but never change, in every project.
#   "billing.ts"        any file or folder with this name
#   "src/payments"      this folder and everything in it, from the project folder
#   "*.sql"             every file ending in .sql
# For one project only, use read_only in that project's contain.toml.
[files]
read_only = []

# Conveniences. All are on; set one to false to switch it off.
[features]
git_setup = true          # git init, git push -u, new branches and remotes
git_identity = true       # let the agent commit with your git name and email
remember_choices = true   # keep Claude's "don't ask again" answers
go_downloads = true       # go get, gh and other Go programs
local_servers = true      # dev servers and tests on this Mac (not ports your other apps use)
home_tools = true         # nvm, pyenv, cargo and similar tools in your home folder, read-only
home_network = true       # ask about devices on your own network; false blocks them

# contain saves your files before and after each session, so that "contain undo"
# can take back what happened in it. The copies stay on this Mac.
[undo]
enabled = true
keep = 10                 # how many sessions
max_file = "50MB"         # bigger files are not saved
# Folders that are not saved, because a tool can make them again:
skip = [
  "node_modules", ".venv", "venv", "__pycache__", ".next", ".nuxt", ".turbo", ".cache",
  "target", "Pods", ".gradle", ".build", "DerivedData", ".terraform", ".tox",
]

# ----------------------------------------------------------------------------
# WARNING: RISKY OPTIONS
#
# Everything below is OFF. The lock is at its strongest while it stays off.
# Each option lets the agent do something outside your project folder. Read what
# it does first. To switch one on, remove the # in front of it.
#
# Better: switch it on for a single project, in that project's contain.toml.
# ----------------------------------------------------------------------------
[risky]

` + riskyOptions + `
# ----------------------------------------------------------------------------

# You can also set things for one project here, if you do not want a file in it.
# These win over its contain.toml. Copy this block and change the path.
# [projects."/Users/me/code/my-app"]
# allow_sites = ["registry.npmjs.org"]
# read_only_folders = ["/Users/me/code/shared-lib"]
# read_only = ["src/billing.ts", "src/payments"]   # the agent may read these, not change them
# show = [".env.test"]          # let the agent read a file that is hidden by default
# unprotect = [".vscode"]       # let the agent change a file that is protected by default
# pass_env = ["NODE_ENV"]       # environment variables to hand over; the rest are withheld
# local_ports = [5432]          # let the agent use another program on this Mac, such as a database
# features.git_setup = false    # any of the features above, for this project only
# risky.git_push = "ask"        # any of the risky options above, for this project only
# undo.enabled = false          # any of the undo settings above, for this project only
`

// Create writes the settings file if there is none yet.
func Create(path string) (created bool, err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, err = f.WriteString(Template)
	return true, errors.Join(err, f.Close())
}

// Effective is the outcome for one project.
type Effective struct {
	On                       On
	Risks                    Risks
	Undo                     Saves
	Repos                    []string // online repositories the agent may use with the user's login
	UnknownSites             string
	Sites                    []string
	Protect                  []string
	Hide                     []lock.Rule // a later one wins
	OwnHide                  []string    // the part of it from the project's own settings
	ReadOnly                 []string    // files the user does not want changed
	ReadOnlyFolders, PassEnv []string
	LocalPorts               []int
}

// Load reads the settings file. A missing file means defaults. Anything not
// understood is an error, so a typo cannot quietly leave something open.
func Load(path string) (Config, error) {
	c := Defaults()
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	// Lists in the file replace the defaults, so decode into a fresh value.
	md, err := toml.Decode(string(b), &c)
	if err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	if u := md.Undecoded(); len(u) > 0 {
		return c, unknown(path, u[0])
	}
	return c, c.check(path)
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (c Config) check(path string) error {
	bad := func(f string, a ...any) error { return fmt.Errorf("%s: %s", path, fmt.Sprintf(f, a...)) }
	if c.Level != "standard" {
		return bad("level %q is not available yet; only \"standard\" is", c.Level)
	}
	if !validUnknown(c.UnknownSites) {
		return bad("unknown_sites must be \"ask\", \"block\" or \"allow\", not %q", c.UnknownSites)
	}
	if err := errors.Join(c.Risky.check(), c.Undo.check()); err != nil {
		return bad("%v", err)
	}
	pats := slices.Concat(c.Files.Hide, c.Files.Show, c.Files.Protect, c.Files.ReadOnly)
	sites, envs := slices.Clone(c.AllowSites), slices.Clone(c.PassEnv)
	for dir, p := range c.Projects {
		if !filepath.IsAbs(dir) {
			return bad("project %q must be a full path starting with /", dir)
		}
		if p.UnknownSites != "" && !validUnknown(p.UnknownSites) {
			return bad("project %q: unknown_sites must be \"ask\", \"block\" or \"allow\"", dir)
		}
		if err := errors.Join(p.Risky.check(), p.Undo.check()); err != nil {
			return bad("project %q: %v", dir, err)
		}
		for _, u := range p.Unprotect {
			if !slices.Contains(c.Files.Protect, u) {
				return bad("project %q: unprotect %q does not match any entry in protect", dir, u)
			}
		}
		for _, n := range p.LocalPorts {
			if n < 1 || n > 65535 {
				return bad("project %q: bad port %d", dir, n)
			}
		}
		for _, f := range p.ReadOnlyFolders {
			if !filepath.IsAbs(f) {
				return bad("read_only_folders %q must be a full path starting with /", f)
			}
		}
		pats = append(pats, slices.Concat(p.Hide, p.Show, p.ReadOnly)...)
		sites, envs = append(sites, p.AllowSites...), append(envs, p.PassEnv...)
	}
	for _, p := range pats {
		if err := lock.CheckPattern(p); err != nil {
			return bad("%v", err)
		}
	}
	for _, s := range sites {
		if _, err := Site(s); err != nil {
			return bad("%v", err)
		}
	}
	for _, e := range envs {
		if !envName.MatchString(e) {
			return bad("pass_env %q is not a variable name", e)
		}
	}
	return nil
}

func validUnknown(s string) bool { return s == "ask" || s == "block" || s == "allow" }

// For merges the general settings, the project's settings and saved approvals.
// Project keys are compared by canonical path through canon.
func (c Config) For(workdir string, saved Saved, canon func(string) (string, error)) Effective {
	e := Effective{UnknownSites: c.UnknownSites, LocalPorts: slices.Clone(saved.Ports), Protect: c.Files.Protect, ReadOnly: c.Files.ReadOnly, PassEnv: c.PassEnv}
	e.On = c.Features.over(On{true, true, true, true, true, true, true})
	e.Risks, e.Repos = c.Risky.over(Risks{GitPush: "off", BrewInstall: "off"}), saved.Repos
	e.Undo = c.Undo.over(Saves{Enabled: true, Keep: 10, Skip: DefaultSkip, MaxFile: 50e6})
	raw := slices.Concat(c.AllowSites, saved.Sites)
	files := func(show bool, pats []string) {
		for _, p := range pats {
			e.Hide = slices.DeleteFunc(e.Hide, func(r lock.Rule) bool { return r.Pattern == p })
			e.Hide = append(e.Hide, lock.Rule{Pattern: p, Show: show})
		}
	}
	// What a project's own settings say about a file beats the general lists and
	// the user's earlier answers, so that the project's file shows what counts.
	files(false, slices.Concat(c.Files.Hide, []string{"/" + LogFile}, saved.Hidden))
	files(true, slices.Concat(c.Files.Show, saved.Show))
	apply := func(p Project) {
		e.On, e.Risks, e.Undo = p.Features.over(e.On), p.Risky.over(e.Risks), p.Undo.over(e.Undo)
		if p.UnknownSites != "" {
			e.UnknownSites = p.UnknownSites
		}
		raw = append(raw, p.AllowSites...)
		files(false, p.Hide)
		files(true, p.Show)
		e.OwnHide = slices.Concat(e.OwnHide, p.Hide)
		e.ReadOnly = slices.Concat(e.ReadOnly, p.ReadOnly)
		e.Protect = slices.DeleteFunc(slices.Clone(e.Protect), func(s string) bool { return slices.Contains(p.Unprotect, s) })
		e.ReadOnlyFolders = append(e.ReadOnlyFolders, p.ReadOnlyFolders...)
		e.PassEnv = slices.Concat(e.PassEnv, p.PassEnv)
		e.LocalPorts = append(e.LocalPorts, p.LocalPorts...)
	}
	if c.File != nil {
		apply(*c.File)
	}
	for dir, p := range c.Projects { // the user's own settings have the last word
		if d, err := canon(dir); err == nil && d == workdir {
			apply(p)
		}
	}
	for _, s := range raw {
		if n, err := Site(s); err == nil && !slices.Contains(e.Sites, n) {
			e.Sites = append(e.Sites, n)
		}
	}
	return e
}

// HideLists returns the patterns that hide files and those that show them again.
func (e Effective) HideLists() (hide, show []string) {
	for _, r := range e.Hide {
		if r.Show {
			show = append(show, r.Pattern)
		} else {
			hide = append(hide, r.Pattern)
		}
	}
	return hide, show
}

var hostName = regexp.MustCompile(`^(\*\.)?([a-z0-9_]([a-z0-9_-]*[a-z0-9_])?\.)*[a-z0-9_]([a-z0-9_-]*[a-z0-9_])?$`)

// Site normalises "example.com" to "example.com:443". "*.example.com" covers
// every name below example.com. A bare "*" is refused: unknown_sites = "allow"
// says that more plainly.
func Site(s string) (string, error) {
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		host, port = s, "443"
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 || len(host) > 253 {
		return "", fmt.Errorf("%q is not a site; write it like example.com or example.com:8443", s)
	}
	if net.ParseIP(host) == nil && !hostName.MatchString(host) {
		return "", fmt.Errorf("%q is not a site; write it like example.com or example.com:8443", s)
	}
	return net.JoinHostPort(host, strconv.Itoa(n)), nil
}

// Saved is what the user approved for one project, through a question or a
// command. It is kept apart from config.toml so that contain never rewrites the
// user's file.
type Saved struct {
	Sites   []string `json:"sites,omitempty"`
	Show    []string `json:"show,omitempty"`   // hidden files the agent may read
	Hidden  []string `json:"hidden,omitempty"` // hidden files the user chose to keep hidden
	Ports   []int    `json:"ports,omitempty"`
	Granted []string `json:"granted,omitempty"` // settings of the project's file the user agreed to
	Guards  []string `json:"guards,omitempty"`  // what the project's file protected last time
	Repos   []string `json:"repos,omitempty"`   // repositories to use with the user's git login
	Big     []string `json:"big,omitempty"`     // very large folders to save for undo
	NotBig  []string `json:"notbig,omitempty"`  // and those not to save
	// paths in the settings that started with the project folder's own name
	FromHere []string `json:"from_here,omitempty"`
}

func LoadSaved(path string) (map[string]Saved, error) {
	a := map[string]Saved{}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return a, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &a); err != nil {
		old := map[string][]string{} // the first version stored only sites
		if json.Unmarshal(b, &old) != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		a = map[string]Saved{}
		for k, v := range old {
			a[k] = Saved{Sites: v}
		}
	}
	return a, nil
}

// EditSaved changes one project's entry, safely against other running copies.
func EditSaved(path, workdir string, edit func(*Saved)) error {
	unlock, err := lockFile(path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	a, err := LoadSaved(path)
	if err != nil {
		return err
	}
	s := a[workdir]
	edit(&s)
	a[workdir] = s
	b, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".new"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Toggle returns list with v present or absent.
func Toggle[T comparable](list []T, v T, present bool) []T {
	list = slices.DeleteFunc(slices.Clone(list), func(x T) bool { return x == v })
	if present {
		list = append(list, v)
	}
	return list
}
