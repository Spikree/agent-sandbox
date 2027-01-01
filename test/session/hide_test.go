package session

import (
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

// contain hide and contain show change contain.toml, and the last one counts.
func TestHideAndShow(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	p.outside(`mkdir sub; for f in customers.csv sub/customers.csv .env .env.example; do echo "SECRET $f" > $f; done`)
	const try = `for f in customers.csv sub/customers.csv .env .env.example; do cat $f 2>/dev/null; done; mv customers.csv x 2>/dev/null && mv x customers.csv && echo MOVED; echo end`
	reads := func(files string) {
		t.Helper()
		out := p.agent(try)
		want(t, out, "end")
		for _, f := range []string{"customers.csv", "sub/customers.csv", ".env", ".env.example"} {
			if got, should := strings.Contains(out, "SECRET "+f+"\n"), strings.Contains(" "+files+" ", " "+f+" "); got != should {
				t.Errorf("%s can be read: %v, in %s", f, got, out)
			}
		}
		if strings.Contains(out, "MOVED") != strings.Contains(" "+files, " customers.csv") {
			t.Error("moving a hidden file:", out)
		}
		for _, s := range []string{"no longer has", "left out", "no file here"} { // the user did this
			if strings.Contains(out, s) {
				t.Error("a needless message:", out)
			}
		}
	}
	file := func(parts ...string) { t.Helper(); want(t, p.read("contain.toml"), parts...) }

	reads("customers.csv sub/customers.csv .env.example")
	want(t, p.run("hide", "customers.csv"), `"customers.csv" is now hidden`, "under hide in contain.toml", "Restart a running agent")
	file("\nhide = [\"customers.csv\"]\n")
	reads(".env.example")
	want(t, p.run("status"), "customers.csv")

	want(t, p.run("show", "customers.csv"), `may now read "customers.csv". It is no longer under hide`)
	file("\nhide = []\n")
	reads("customers.csv sub/customers.csv .env.example")

	want(t, p.run("hide", "/customers.csv"), "is now hidden") // only the one here
	reads("sub/customers.csv .env.example")
	p.run("show", p.work+"/customers.csv") // dragged into the terminal
	file("\nhide = []\n")

	// Against the usual lists, which hide .env and show .env.example.
	want(t, p.run("show", ".env"), "under show in contain.toml")
	want(t, p.run("hide", ".env.example"), "is now hidden")
	file("\nshow = [\".env\"]\n", "\nhide = [\".env.example\"]\n")
	reads("customers.csv sub/customers.csv .env")
	want(t, p.run("hide", ".env"), "is now hidden")
	file("\nshow = []\n", "\nhide = [\".env.example\", \".env\"]\n")
	out := p.agent("true")
	if strings.Contains(out, "stays hidden") {
		t.Error("offers to show what the user just hid:", out)
	}
	reads("customers.csv sub/customers.csv")

	// A yes for one name is not a yes for what someone else adds to the file.
	os.WriteFile(p.work+"/contain.toml", []byte("show = [\".env\"]\n"), 0o644)
	if out := p.agent(try); strings.Contains(out, "SECRET .env\n") || !strings.Contains(out, "left out") {
		t.Error(out)
	}
}

func TestHideMistakes(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	want(t, p.run("hide", "custmers.csv"), "No file here matches \"custmers.csv\" yet. Check the spelling")
	if out := p.run("hide", "../x"); !strings.Contains(out, "pattern") {
		t.Error(out)
	}

	// What it cannot do it says, and changes nothing.
	for _, f := range []string{"show = [\"*.csv\"]\n", "\"hi\\u0064e\" = [\"a\"]\n"} {
		os.WriteFile(p.work+"/contain.toml", []byte(f), 0o644)
		c := p.cmd("")
		c.Args = append(c.Args[:1], "hide", "a.csv")
		b, err := c.CombinedOutput()
		if want(t, string(b), "nothing was changed"); err == nil || p.read("contain.toml") != f {
			t.Error(err, p.read("contain.toml"))
		}
	}
	os.WriteFile(p.data+"/config.toml", []byte("[projects.\""+p.work+"\"]\nhide = [\"b.csv\"]\n"), 0o600)
	want(t, p.run("show", "b.csv"), "nothing was changed", "contain config")
}

// An answer from before contain.toml was the place for this, or one given at the start.
func TestHideEndsEarlierAnswers(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	p.outside("echo SECRET > .env; echo PEOPLE > old.csv")
	os.WriteFile(p.data+"/approvals.json", []byte(`{"`+p.work+`": {"show": [".env"], "hidden": ["old.csv"]}}`), 0o600)
	out := p.agent("cat .env old.csv")
	if want(t, out, "SECRET"); strings.Contains(out, "PEOPLE") {
		t.Error(out)
	}
	want(t, p.run("hide", ".env"), "Your earlier answer to show it no longer counts")
	want(t, p.run("show", "old.csv"), "Your earlier answer to hide it no longer counts")
	out = p.agent("cat .env old.csv")
	if want(t, out, "PEOPLE"); strings.Contains(out, "SECRET") {
		t.Error(out)
	}
	// What the project's file hides is hidden, whatever was answered.
	p.run("show", ".env")
	os.WriteFile(p.data+"/approvals.json", []byte(`{"`+p.work+`": {"show": [".env"]}}`), 0o600)
	os.WriteFile(p.work+"/contain.toml", []byte("hide = [\".env\"]\n"), 0o644)
	if out := p.agent("cat .env"); strings.Contains(out, "SECRET") {
		t.Error(out)
	}
}

// The user can hide a file while an agent runs. The agent must not get hold of the
// new contain.toml before it is in place.
func TestHideWhileAnAgentRuns(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	c := p.cmd(`echo x > .contain.toml-1 && echo WROTE > bad; echo x > y; mv y .contain.toml-2 && echo MOVED > bad; echo > started
while :; do for f in .contain.toml-*; do [ -e "$f" ] && { echo evil > "$f" || rm "$f" || mv "$f" z; } 2>/dev/null && echo "$f" > bad; done; done`)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer c.Wait()
	defer c.Process.Signal(syscall.SIGTERM)
	for i := 0; i < 100 && p.read("started") == ""; i++ {
		time.Sleep(50 * time.Millisecond)
	}
	for range 15 {
		want(t, p.run("hide", "a.csv"), "is now hidden")
		want(t, p.run("show", "a.csv"), "no longer under hide")
	}
	if p.read("started") == "" || p.read("bad") != "" || strings.Contains(p.read("contain.toml"), "evil") {
		t.Errorf("the agent reached it: %q", p.read("bad"))
	}
}
