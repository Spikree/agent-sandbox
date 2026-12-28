package config

import (
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// Settings may be added, but the ones people use must work forever.
func TestOldSettingsKeepWorking(t *testing.T) {
	b, err := os.ReadFile("testdata/project.toml")
	if err != nil {
		t.Fatal(err)
	}
	p, err := parseProject("contain.toml", string(b))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := project(t, string(b)); err != nil {
		t.Error(err)
	}
	// A new setting has to be added to that file too.
	var check func(v reflect.Value, name string)
	check = func(v reflect.Value, name string) {
		for i := range v.NumField() {
			f, n := v.Field(i), name+v.Type().Field(i).Tag.Get("toml")
			if f.Kind() == reflect.Struct {
				check(f, n+".")
			} else if f.IsZero() {
				t.Errorf("%s is missing in testdata/project.toml", n)
			}
		}
	}
	check(reflect.ValueOf(p), "")
	if _, err := Load("testdata/global.toml"); err != nil {
		t.Error(err)
	}
}

func TestUnknownSettingSaysWhatToDo(t *testing.T) {
	_, err := project(t, "[undo]\nfrom_the_future = 1\n")
	if err == nil || !strings.Contains(err.Error(), `unknown setting "undo.from_the_future". Check the spelling, or update contain`) {
		t.Error(err)
	}
}

// extended checks what must be true for every file.
func extended(t *testing.T, old string) (now, added string) {
	t.Helper()
	now, added = extend(old, ProjectTemplate)
	a, err1 := parseProject("", old)
	b, err2 := parseProject("", now)
	if err1 != nil || err2 != nil || !reflect.DeepEqual(a, b) {
		t.Errorf("the settings changed: %v %v\n%s", err1, err2, now)
	}
	rest := strings.Split(now, "\n")
	for _, l := range strings.Split(strings.TrimRight(old, "\r\n"), "\n") { // all there, in order
		for len(rest) > 0 && rest[0] != l {
			rest = rest[1:]
		}
		if len(rest) == 0 {
			t.Fatalf("lost the line %q in\n%s", l, now)
		}
		rest = rest[1:]
	}
	if again, more := extend(now, ProjectTemplate); more != "" || again != now {
		t.Errorf("not finished after one time:\n%s", more)
	}
	return now, added
}

func TestExtend(t *testing.T) {
	if _, added := extended(t, ProjectTemplate); added != "" {
		t.Error("a new file lacks:", added)
	}
	all, _ := blocks(ProjectTemplate)
	if len(all) != 18 { // to notice if the template is not understood
		t.Errorf("%d settings in the template", len(all))
	}
	files := map[string]string{
		"empty":           "",
		"own":             "# mine\nread_only = [\n  \"a.ts\", # why\n  # \"b.ts\",\n]\nunknown_sites = \"block\"\n\n# about risk\n[risky]\ngit_push = \"ask\"\n\n[features] # f\ngit_setup = false",
		"windows":         "hide = [\"a\"]\r\n\r\n[undo]\r\nkeep = 3\r\n",
		"only a section":  "[risky]\n",
		"short":           "undo.keep = 3\nrisky = { docker = true }\n",
		"all switched on": "",
	}
	b, _ := os.ReadFile("testdata/project.toml")
	files["all switched on"] = string(b)
	for _, a := range all { // as if this setting were new
		files["without "+a.section+"."+a.key] = strings.Replace(ProjectTemplate, a.text, "", 1)
	}
	for name, old := range files {
		t.Run(name, func(t *testing.T) {
			now, _ := extended(t, old)
			for _, a := range all {
				if name == "short" && a.section != "" && a.section != "features" {
					continue
				}
				if !strings.Contains(strings.ReplaceAll(now, "\r\n", "\n"), a.key+" =") {
					t.Errorf("%s is still missing", a.key)
				}
			}
			// Each works once the # is gone, so each is in the right section.
			on := regexp.MustCompile(`(?m)^# (\w+ = .*|  ".*",|\])(\r?)$`).ReplaceAllString(now, "$1$2")
			p, err := parseProject("", on)
			if err != nil {
				t.Fatalf("%v\n%s", err, on)
			}
			if name != "short" && (len(p.LocalPorts) == 0 || p.Undo.Keep == nil || p.Undo.Skip == nil || p.Risky.Docker == nil || p.Features.GitSetup == nil) {
				t.Errorf("not all of them count:\n%s", on)
			}
		})
	}
	// Next to its own kind, with the explanation.
	now, added := extended(t, "hide = []\n\n# about undo\n[undo]\n# keep = 1\n\n[risky]\n")
	if i, j, k := strings.Index(now, "# show = "), strings.Index(now, "# about undo\n[undo]"), strings.Index(now, "# skip = "); i < 0 || i > j || k < j || k > strings.Index(now, "[risky]") {
		t.Errorf("in the wrong place:\n%s", now)
	}
	if !strings.Contains(added, "# docker: use Docker on this Mac.") || strings.Contains(added, "hide =") {
		t.Error(added)
	}
}
