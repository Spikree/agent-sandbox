package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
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
	a, b := c.For("/a", []string{"saved.com:443"}, same), c.For("/b", nil, same)
	if a.UnknownSites != "allow" || !slices.Equal(a.Sites, []string{"all.com:443", "saved.com:443", "a.com:8443"}) || slices.Contains(a.Protect, ".vscode") || !slices.Contains(a.Show, ".env.test") {
		t.Errorf("%+v", a)
	}
	if b.UnknownSites != "ask" || !slices.Equal(b.Sites, []string{"all.com:443"}) || !slices.Contains(b.Protect, ".vscode") || slices.Contains(b.Show, ".env.test") {
		t.Errorf("%+v", b)
	}
}

func TestApprovals(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.json")
	add := func(s string) func([]string) []string { return func(v []string) []string { return append(v, s) } }
	done := make(chan error)
	for _, s := range []string{"a", "b", "c", "d", "e"} {
		go func() { done <- EditApprovals(p, "/w", add(s)) }()
	}
	for range 5 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	a, err := LoadApprovals(p)
	if err != nil || len(a["/w"]) != 5 {
		t.Fatal(a, err)
	}
}
