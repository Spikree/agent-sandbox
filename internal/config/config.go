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

type Project struct {
	Features        Features `toml:"features"`
	UnknownSites    string   `toml:"unknown_sites"`
	AllowSites      []string `toml:"allow_sites"`
	ReadOnlyFolders []string `toml:"read_only_folders"`
	Show            []string `toml:"show"`
	Hide            []string `toml:"hide"`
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
	Projects     map[string]Project `toml:"projects"`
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

const Template = `# contain settings. The agent cannot read or change this file.
# Changes apply the next time you start an agent.

# What to do when the agent wants a site that is not approved:
#   "ask"    show a pop-up (default)
#   "block"  refuse without asking
#   "allow"  allow every site. The agent can then send your project anywhere.
#            Connections are still logged.
unknown_sites = "ask"

# Sites every project may use.
allow_sites = []

# Conveniences. All are on; set one to false to switch it off.
[features]
git_setup = true          # git init, git push -u, new branches and remotes
git_identity = true       # let the agent commit with your git name and email
remember_choices = true   # keep Claude's "don't ask again" answers
go_downloads = true       # go get, gh and other Go programs
local_servers = true      # dev servers and tests on this Mac (not ports your other apps use)
home_tools = true         # nvm, pyenv, cargo and similar tools in your home folder, read-only
home_network = true       # ask about devices on your own network; false blocks them

# Settings for one project. Copy this block and change the path.
# [projects."/Users/me/code/my-app"]
# allow_sites = ["registry.npmjs.org"]
# read_only_folders = ["/Users/me/code/shared-lib"]
# show = [".env.test"]          # let the agent read a file that is hidden by default
# unprotect = [".vscode"]       # let the agent change a file that is protected by default
# pass_env = ["NODE_ENV"]       # environment variables to hand over; the rest are withheld
# local_ports = [5432]          # let the agent use another program on this Mac, such as a database
# features.git_setup = false    # any of the features above, for this project only
`

// Effective is the outcome for one project.
type Effective struct {
	On                       On
	UnknownSites             string
	Sites                    []string
	Hide, Show, Protect      []string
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
		return c, fmt.Errorf("%s: unknown setting %q", path, u[0].String())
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
	pats := slices.Concat(c.Files.Hide, c.Files.Show, c.Files.Protect)
	sites, envs := slices.Clone(c.AllowSites), slices.Clone(c.PassEnv)
	for dir, p := range c.Projects {
		if !filepath.IsAbs(dir) {
			return bad("project %q must be a full path starting with /", dir)
		}
		if p.UnknownSites != "" && !validUnknown(p.UnknownSites) {
			return bad("project %q: unknown_sites must be \"ask\", \"block\" or \"allow\"", dir)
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
		pats = append(pats, slices.Concat(p.Hide, p.Show)...)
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
	e := Effective{UnknownSites: c.UnknownSites, Hide: c.Files.Hide, Show: slices.Concat(c.Files.Show, saved.Show), LocalPorts: slices.Clone(saved.Ports), Protect: c.Files.Protect, PassEnv: c.PassEnv}
	e.On = c.Features.over(On{true, true, true, true, true, true, true})
	raw := slices.Concat(c.AllowSites, saved.Sites)
	for dir, p := range c.Projects {
		if d, err := canon(dir); err != nil || d != workdir {
			continue
		}
		e.On = p.Features.over(e.On)
		if p.UnknownSites != "" {
			e.UnknownSites = p.UnknownSites
		}
		raw = append(raw, p.AllowSites...)
		e.Hide, e.Show = slices.Concat(e.Hide, p.Hide), slices.Concat(e.Show, p.Show)
		e.Protect = slices.DeleteFunc(slices.Clone(e.Protect), func(s string) bool { return slices.Contains(p.Unprotect, s) })
		e.ReadOnlyFolders = append(e.ReadOnlyFolders, p.ReadOnlyFolders...)
		e.PassEnv = slices.Concat(e.PassEnv, p.PassEnv)
		e.LocalPorts = append(e.LocalPorts, p.LocalPorts...)
	}
	for _, s := range raw {
		if n, err := Site(s); err == nil && !slices.Contains(e.Sites, n) {
			e.Sites = append(e.Sites, n)
		}
	}
	return e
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
	Sites  []string `json:"sites,omitempty"`
	Show   []string `json:"show,omitempty"`   // hidden files the agent may read
	Hidden []string `json:"hidden,omitempty"` // hidden files the user chose to keep hidden
	Ports  []int    `json:"ports,omitempty"`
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
