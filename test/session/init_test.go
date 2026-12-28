package session

import (
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestInitAddsNewSettings(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	path := p.work + "/contain.toml"
	want(t, p.run("init"), "Created")
	want(t, p.run("init"), "has every setting already")

	const mine = "# mine\nread_only = [\"a\"]\n"
	os.WriteFile(path, []byte(mine), 0o600)
	os.Chmod(path, 0o600)
	want(t, p.run("init"), "+ # hide = []", "+ # keep = 10", "Add -y")
	if p.read("contain.toml") != mine {
		t.Error("changed without a yes")
	}

	// Not while an agent runs.
	c := p.cmd("echo x > started; sleep 20")
	c.Start()
	for i := 0; i < 100 && p.read("started") == ""; i++ {
		time.Sleep(50 * time.Millisecond)
	}
	want(t, p.run("init", "-y"), "an agent is still running")
	c.Process.Signal(syscall.SIGTERM)
	c.Wait()
	if p.read("contain.toml") != mine {
		t.Error("changed while an agent runs")
	}

	want(t, p.run("init", "-y"), "Done.")
	st, _ := os.Stat(path)
	if s := p.read("contain.toml"); !strings.HasPrefix(s, mine) || !strings.Contains(s, "# docker = true") || st.Mode().Perm() != 0o600 {
		t.Errorf("%v\n%s", st.Mode(), s)
	}
	if left := p.outside("ls -A | grep contain.toml-"); left != "" {
		t.Error("left", left)
	}
	want(t, p.agent("echo evil > a; echo RAN"), "RAN")
	if p.read("a") != "" {
		t.Error("the setting does not count any more")
	}

	os.WriteFile(path, []byte("read_onyl = [\"a\"]\n"), 0o644)
	want(t, p.agent("echo RAN"), `unknown setting "read_onyl". Check the spelling, or update contain`)
}
