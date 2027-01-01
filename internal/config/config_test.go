package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"contain/internal/lock"
)

func load(t *testing.T, s string) (Config, error) {
	p := filepath.Join(t.TempDir(), "c.toml")
	os.WriteFile(p, []byte(s), 0o600)
	return Load(p)
}

func TestMistakesAreErrors(t *testing.T) {
	for s, want := range map[string]string{
		`unknwon_sites = "block"`:                     "unknown setting",
		`unknown_sites = "blok"`:                      "must be",
		`level = "strong"`:                            "not available yet",
		`allow_sites = ["*"]`:                         "not a site",
		`allow_sites = ["https://a.com/x"]`:           "not a site",
		"[files]\nhide = [\"a?\"]":                    "pattern",
		"[files]\nhide = [\"../x\"]":                  "pattern",
		"[projects.\"rel\"]\n":                        "full path",
		"[projects.\"/a\"]\nunprotect = [\"nope\"]":   "does not match",
		"[projects.\"/a\"]\nallow_site = [\"a.com\"]": "unknown setting",
		"[projects.\"/a\"]\npass_env = [\"A=B\"]":     "variable name",
		"[projects.\"/a\"]\nlocal_ports = [0]":        "bad port",
	} {
		if _, err := load(t, s); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v", s, err)
		}
	}
}

func TestTemplateIsValidAndChangesNothing(t *testing.T) {
	c, err := load(t, Template)
	if err != nil {
		t.Fatal(err)
	}
	if d := Defaults(); c.UnknownSites != d.UnknownSites || !slices.Equal(c.Files.Hide, d.Files.Hide) || !slices.Equal(c.Files.Protect, d.Files.Protect) {
		t.Fatalf("%+v", c)
	}
}

func TestProjectSettingsApplyOnlyThere(t *testing.T) {
	c, err := load(t, "allow_sites=[\"all.com\"]\n[projects.\"/a\"]\nunknown_sites=\"allow\"\nallow_sites=[\"A.com:8443\"]\nunprotect=[\".vscode\"]\nshow=[\".env.test\"]\n")
	if err != nil {
		t.Fatal(err)
	}
	same := func(s string) (string, error) { return s, nil }
	a, b := c.For("/a", Saved{Sites: []string{"saved.com:443"}, Ports: []int{5432}}, same), c.For("/b", Saved{}, same)
	if a.UnknownSites != "allow" || !slices.Equal(a.Sites, []string{"all.com:443", "saved.com:443", "a.com:8443"}) || slices.Contains(a.Protect, ".vscode") || !slices.Contains(a.Hide, lock.Rule{Pattern: ".env.test", Show: true}) {
		t.Errorf("%+v", a)
	}
	if b.UnknownSites != "ask" || !slices.Equal(b.Sites, []string{"all.com:443"}) || !slices.Contains(b.Protect, ".vscode") || slices.Contains(b.Hide, lock.Rule{Pattern: ".env.test", Show: true}) {
		t.Errorf("%+v", b)
	}
}

func TestApprovals(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.json")
	add := func(s string) func(*Saved) { return func(v *Saved) { v.Sites = append(v.Sites, s) } }
	done := make(chan error)
	for _, s := range []string{"a", "b", "c", "d", "e"} {
		go func() { done <- EditSaved(p, "/w", add(s)) }()
	}
	for range 5 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	a, err := LoadSaved(p)
	if err != nil || len(a["/w"].Sites) != 5 {
		t.Fatal(a, err)
	}
}

func TestOldApprovalsAreKept(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.json")
	os.WriteFile(p, []byte(`{"/w":["a.com:443"]}`), 0o600)
	if err := EditSaved(p, "/w", func(s *Saved) { s.Ports = Toggle(s.Ports, 5432, true) }); err != nil {
		t.Fatal(err)
	}
	a, err := LoadSaved(p)
	if err != nil || !slices.Equal(a["/w"].Sites, []string{"a.com:443"}) || !slices.Equal(a["/w"].Ports, []int{5432}) {
		t.Fatal(a, err)
	}
}

func TestRiskyOptions(t *testing.T) {
	same := func(s string) (string, error) { return s, nil }
	c, err := load(t, "[risky]\ngit_push = \"allow\"\n[projects.\"/a\"]\nrisky.git_push = \"off\"\nrisky.shared_tmp = true\n")
	if err != nil {
		t.Fatal(err)
	}
	if r := c.For("/a", Saved{}, same).Risks; r != (Risks{false, "off", "off", true}) {
		t.Error(r)
	}
	if r := c.For("/b", Saved{}, same).Risks; r != (Risks{false, "allow", "off", false}) {
		t.Error(r)
	}
	// The template with every risky line switched on must be valid too.
	on := Template
	for _, l := range []string{`git_push = "ask"`, `brew_install = "ask"`, `shared_tmp = true`, `docker = true`} {
		if !strings.Contains(on, "\n# "+l) {
			t.Error("missing", l)
		}
		on = strings.Replace(on, "\n# "+l, "\n"+l, 1)
	}
	if c, err = load(t, on); err != nil || c.For("/b", Saved{}, same).Risks != (Risks{true, "ask", "ask", true}) {
		t.Error(err)
	}
	if c, _ = load(t, Template); c.For("/b", Saved{}, same).Risks != (Risks{false, "off", "off", false}) {
		t.Error("the template switches something on")
	}
	for _, bad := range []string{"[risky]\ngit_push = \"yes\"", "[risky]\ndocker = \"full\"", "[projects.\"/a\"]\nrisky.brew_install = \"on\""} {
		if _, err := load(t, bad); err == nil {
			t.Error("accepted", bad)
		}
	}
}
