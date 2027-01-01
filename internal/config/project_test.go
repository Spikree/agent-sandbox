package config

import (
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"contain/internal/lock"
)

func project(t *testing.T, text string) (*Project, error) {
	d := t.TempDir()
	os.WriteFile(d+"/"+ProjectFile, []byte(text), 0o644)
	return Defaults().LoadProject(d, "/Users/me")
}

func same(s string) (string, error) { return s, nil }

// Whatever a project's file says, without a yes it must not loosen anything.
func TestProjectFileCannotLoosenAlone(t *testing.T) {
	p, err := project(t, `unknown_sites = "allow"
allow_sites = ["evil.com"]
show = [".env"]
unprotect = [".vscode"]
pass_env = ["AWS_SECRET"]
local_ports = [5432]
read_only_folders = ["/Users/me/other", "~/x", "../y"]
read_only = ["a.ts"]
hide = ["b.csv"]
[risky]
docker = true
git_push = "allow"
brew_install = "ask"
shared_tmp = true
[features]
git_setup = true
home_network = true
`)
	if err != nil {
		t.Fatal(err)
	}
	off := false
	c := Defaults()
	c.Features.GitSetup = &off
	base := c.For("/p", Saved{}, same)
	no, asks := p.Limit(base, func(string) bool { return false })
	c.File = &no
	got := c.For("/p", Saved{}, same)
	if !slices.Equal(got.ReadOnly, []string{"a.ts"}) || !slices.Contains(got.Hide, lock.Rule{Pattern: "b.csv"}) {
		t.Error("stricter settings were lost")
	}
	got.ReadOnly = base.ReadOnly
	got.Hide = slices.DeleteFunc(got.Hide, func(r lock.Rule) bool { return r.Pattern == "b.csv" })
	if got.Risks != base.Risks || got.On != base.On || got.UnknownSites != base.UnknownSites || len(got.Sites)+len(got.PassEnv)+len(got.LocalPorts)+len(got.ReadOnlyFolders) > 0 ||
		!slices.Equal(got.Hide, base.Hide) || !slices.Equal(got.Protect, base.Protect) {
		t.Errorf("loosened without a yes: %+v", got)
	}
	if len(asks) != 14 {
		t.Errorf("%d questions: %v", len(asks), asks)
	}
	yes, _ := p.Limit(base, func(string) bool { return true })
	c.File = &yes
	if got := c.For("/p", Saved{}, same); got.Risks != (Risks{true, "allow", "ask", true}) || !got.On.GitSetup || got.UnknownSites != "allow" || len(got.ReadOnlyFolders) != 3 || got.ReadOnlyFolders[1] != "/Users/me/x" {
		t.Errorf("%+v", got)
	}
	// A yes to "ask" is not a yes to "allow".
	some, _ := p.Limit(base, func(k string) bool { return k == `risky.git_push = "ask"` })
	if some.Risky.GitPush != nil {
		t.Error("a yes was used for another value")
	}
	// The user's own block for the project wins.
	c.Projects = map[string]Project{"/p": {Risky: Risky{Docker: &off}}}
	if c.For("/p", Saved{}, same).Risks.Docker {
		t.Error("the project's file overrules the user")
	}
}

func TestStricterProjectFileAsksNothing(t *testing.T) {
	p, err := project(t, "unknown_sites = \"block\"\nread_only = [\"x\"]\n[risky]\ndocker = false\n[features]\ngit_setup = false\nlocal_servers = true\n")
	if err != nil {
		t.Fatal(err)
	}
	if _, asks := p.Limit(Defaults().For("/p", Saved{}, same), func(string) bool { return false }); len(asks) > 0 {
		t.Error(asks)
	}
}

func TestProjectFileMistakes(t *testing.T) {
	for text, want := range map[string]string{
		"dokcer = true":                "unknown setting",
		"[risky]\ndocker = \"yes\"":    "docker",
		"level = \"standard\"":         "unknown setting",
		"[projects.\"/x\"]\nhide = []": "unknown setting",
		"read_only = [\"a\\u001bb?\"]": "pattern",
		"allow_sites = [\"*\"]":        "not a site",
	} {
		if _, err := project(t, text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", text, err)
		}
	}
	d := t.TempDir()
	os.Symlink("/etc/passwd", d+"/"+ProjectFile)
	if _, err := Defaults().LoadProject(d, "/"); err == nil || strings.Contains(err.Error(), "root") {
		t.Error("followed a link:", err)
	}
}

func TestProjectTemplate(t *testing.T) {
	p, err := project(t, ProjectTemplate)
	if err != nil {
		t.Fatal(err)
	}
	if _, asks := p.Limit(Defaults().For("/p", Saved{}, same), func(string) bool { return false }); len(asks) > 0 || len(p.Guards()) > 0 {
		t.Error("the template changes something:", asks)
	}
	// Every line that is commented out must work when switched on.
	var on []string
	for _, l := range strings.Split(ProjectTemplate, "\n") {
		t := strings.TrimPrefix(strings.TrimSpace(l), "# ")
		if strings.HasPrefix(t, "\"") && strings.HasSuffix(t, ",") || strings.Contains(t, " = ") && !strings.Contains(strings.SplitN(t, " = ", 2)[0], " ") {
			l = t
		}
		on = append(on, l)
	}
	if p, err = project(t, strings.Join(on, "\n")); err != nil {
		t.Fatal(err)
	}
	if _, asks := p.Limit(Defaults().For("/p", Saved{}, same), func(string) bool { return false }); len(asks) != 10 {
		t.Error(len(asks), asks)
	}
}

func TestUndoTemplateListsTheDefaults(t *testing.T) {
	path := t.TempDir() + "/config.toml"
	if _, err := Create(path); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	same := func(s string) (string, error) { return s, nil }
	if got, plain := c.For("/x", Saved{}, same).Undo, Defaults().For("/x", Saved{}, same).Undo; !reflect.DeepEqual(got, plain) || !got.Enabled || got.MaxFile != 50e6 {
		t.Errorf("%+v is not %+v", got, plain)
	}
}
