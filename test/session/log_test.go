package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLogHoldsMessages(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	want(t, p.run("log"), "Nothing has been logged")
	os.WriteFile(p.work+"/contain.toml", []byte("hide = [\"nope.txt\"]\n"), 0o644)
	found, _ := filepath.Glob(p.data + "/logs/*")
	if len(found) != 0 {
		t.Fatal("logged before the first session", found)
	}
	p.agent(`cd "$HOME" && mkdir new && git init -q new && mv new "$CONTAIN_WORK/demo"; curl -s http://example.com`)
	found, _ = filepath.Glob(p.data + "/logs/*")
	if len(found) != 1 {
		t.Fatal(found)
	}
	log := found[0]

	out := p.run("log")
	at := 0
	for _, s := range []string{"  contain  locked to ", `  contain  WARNING: hide "nope.txt" matches no file`, "  BLOCKED  example.com", "  contain  1 connection attempts were blocked",
		"  contain  NOTE: new git repositories", `  contain      "demo"`} {
		i := strings.Index(out[at:], s)
		if i < 0 {
			t.Fatalf("%q is missing or in the wrong place in:\n%s", s, out)
		}
		at += i
	}
	if st, _ := os.Stat(log); st.Mode().Perm() != 0o600 {
		t.Error(st.Mode())
	}

	// The agent can neither read it nor change it.
	before, _ := os.ReadFile(log)
	got := p.agent("cat '" + log + "'; echo FAKE >> '" + log + "'; rm -f '" + log + "'; echo END")
	after, _ := os.ReadFile(log)
	if want(t, got, "END"); strings.Contains(got, `"message"`) || !strings.HasPrefix(string(after), string(before)) || strings.Contains(string(after), "FAKE") {
		t.Errorf("the agent reached the log: %s\n%s", got, after)
	}

	// Why an agent did not start is in it, mistakes in other commands are not.
	os.WriteFile(p.work+"/contain.toml", []byte("hidde = []\n"), 0o644)
	p.agent("true")
	p.run("status")
	os.Remove(p.work + "/contain.toml")
	p.run("port", "abc")
	f, _ := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"time":"2026-01-02T03:04:05Z","message":"one\u001b]0;evil\u0007\ntwo\n"}` + "\n")
	f.Close()
	out = p.run("log")
	if strings.Count(out, `unknown setting "hidde"`) != 1 || strings.Contains(out, "abc") {
		t.Error(out)
	}
	if want(t, out, "contain  one]0;evil\n", "contain  two\n"); strings.Contains(out, "\x1b") {
		t.Errorf("%q", out)
	}
}
