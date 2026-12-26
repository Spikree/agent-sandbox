package session

import (
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/creack/pty"
)

// answer runs a session in a terminal, as a user would, and types the reply.
func (p *project) answer(reply, script string) string {
	c := p.cmd(script)
	m, err := pty.Start(c)
	if err != nil {
		p.t.Fatal(err)
	}
	defer m.Close()
	m.Write([]byte(reply))
	b, _ := io.ReadAll(m)
	c.Wait()
	return string(b)
}

func TestProjectFileIsCreatedAtTheFirstStart(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	want(t, p.agent("head -1 contain.toml; echo x >> contain.toml || echo REFUSED"), "created contain.toml", "# contain settings for this project", "REFUSED")
	first := p.read("contain.toml")
	if out := p.agent("true"); strings.Contains(out, "contain.toml") || p.read("contain.toml") != first {
		t.Error("not left alone at the second start:", out)
	}
	// A folder that cannot be written to is no reason to stop.
	q := newProject(t, "")
	q.agent("true")
	os.Remove(q.work + "/contain.toml")
	os.Chmod(q.work, 0o555)
	defer os.Chmod(q.work, 0o755)
	want(t, q.agent("echo STARTED"), "could not create contain.toml", "STARTED")
}

func TestProjectFile(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	c := exec.Command(p.contain, "init")
	c.Dir, c.Env = p.work, p.cmd("").Env
	if b, err := c.CombinedOutput(); err != nil || !strings.Contains(p.read("contain.toml"), "RISKY OPTIONS") {
		t.Fatal(string(b))
	}
	if out := p.agent("true"); strings.Contains(out, "asks for") || strings.Contains(out, "RISKY") || strings.Contains(out, "created") {
		t.Error("the fresh file changes something:", out)
	}

	file := "read_only = [\"core.ts\"]\nhide = [\"customers.csv\"]\npass_env = [\"MY_VAR\"]\n[risky]\nshared_tmp = true\n"
	os.WriteFile(p.work+"/contain.toml", []byte(file), 0o644)
	os.WriteFile(p.work+"/core.ts", []byte("core"), 0o644)
	os.WriteFile(p.work+"/customers.csv", []byte("PEOPLE"), 0o644)
	os.Setenv("MY_VAR", "x")
	const try = `echo x > core.ts; cat customers.csv; ls /tmp/ >/dev/null 2>&1 && echo TMP-OPEN; echo x >> contain.toml; mv contain.toml c; rm -f contain.toml; mkdir -p s; echo x > s/contain.toml; cat contain.toml | head -1; echo end`
	check := func(out string, open bool) {
		t.Helper()
		if p.read("core.ts") != "core" || strings.Contains(out, "PEOPLE") || p.read("contain.toml") != file || p.read("s/contain.toml") != "" {
			t.Error("the file does not protect:", out)
		}
		if strings.Contains(out, "TMP-OPEN") != open {
			t.Error("shared_tmp should be", open, out)
		}
		want(t, out, "end", "read_only = ")
	}
	out := p.agent(try) // nobody there to say yes
	check(out, false)
	want(t, out, "these are left out", "risky.shared_tmp = true", `pass_env: "MY_VAR"`)
	out = p.answer("n\n", try)
	check(out, false)
	want(t, out, "Allow all of this?", "starting without these")
	check(p.answer("\n", try), false)
	out = p.answer("y\n", try)
	check(out, true)
	want(t, out, "RISKY: shared_tmp")
	out = p.agent(try) // remembered
	check(out, true)
	if strings.Contains(out, "left out") {
		t.Error("asked again:", out)
	}

	// Something new needs a new yes, and a yes ends when the setting goes.
	file += "brew_install = \"allow\"\n"
	os.WriteFile(p.work+"/contain.toml", []byte(file), 0o644)
	out = p.agent(try)
	check(out, true)
	want(t, out, "these are left out", `risky.brew_install = "allow"`)
	os.WriteFile(p.work+"/contain.toml", []byte("hide = [\"customers.csv\"]\n"), 0o644)
	out = p.agent("true")
	want(t, out, "WARNING: contain.toml no longer has read_only: \"core.ts\"")
	if strings.Contains(p.agent("true"), "no longer") {
		t.Error("warned twice")
	}
	file = "read_only = [\"core.ts\"]\nhide = [\"customers.csv\"]\n[risky]\nshared_tmp = true\n"
	os.WriteFile(p.work+"/contain.toml", []byte(file), 0o644)
	check(p.agent(try), false)

	os.WriteFile(p.work+"/contain.toml", []byte("risky = 1"), 0o644)
	if out := p.agent("echo STARTED"); strings.Contains(out, "STARTED") {
		t.Error("started with a broken file:", out)
	}
}
