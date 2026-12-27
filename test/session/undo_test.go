package session

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/creack/pty"
)

func (p *project) run(args ...string) string {
	c := p.cmd("")
	c.Args = append(c.Args[:1], args...)
	b, _ := c.CombinedOutput()
	return string(b)
}

func TestUndoCommands(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	want(t, p.run("undo"), "no session has been saved")
	p.outside(`git init -q; mkdir src node_modules; echo one > src/a; echo two > src/b; echo m > node_modules/m; echo SECRET-1 > .env`)

	out := p.agent(`echo ONE > src/a; rm src/b; echo new > src/c; echo M > node_modules/m; echo done`)
	want(t, out, "done", "3 files changed", "contain undo")
	want(t, p.run("changes"), "Session 1", `changed  "src/a"`, `deleted  "src/b"`, `new      "src/c"`)
	want(t, p.run("history"), "   1 ", "3 files changed")
	want(t, p.run("undo"), "Going back to before session 1", "Add -y")
	if p.read("src/a") != "ONE\n" {
		t.Error("undid without a yes")
	}

	// In a terminal it asks.
	answer := func(reply string, args ...string) string {
		c := p.cmd("")
		c.Args = append(c.Args[:1], args...)
		m, err := pty.Start(c)
		if err != nil {
			t.Fatal(err)
		}
		defer m.Close()
		m.WriteString(reply + "\n")
		var b strings.Builder
		buf := make([]byte, 4096)
		for {
			n, err := m.Read(buf)
			b.Write(buf[:n])
			if err != nil {
				break
			}
		}
		c.Wait()
		return b.String()
	}
	want(t, answer("n", "undo"), "Do it?", "Nothing was changed")
	want(t, answer("y", "undo", "src/a"), `change back  "src/a"`, "1 file put back")
	if p.read("src/a") != "one\n" || p.read("src/c") != "new\n" {
		t.Error("wrong files put back")
	}
	want(t, answer("y", "undo"), `bring back   "src/b"`, `delete       "src/c"`, "2 files put back", "contain redo")
	if p.read("src/a")+p.read("src/b")+p.read("src/c") != "one\ntwo\n" {
		t.Error("not back to the start")
	}
	want(t, p.run("history"), "undone")
	want(t, p.run("redo", "-y"), "2 files put back")
	if p.read("src/c") != "new\n" || p.read("src/b") != "" {
		t.Error("redo did not work")
	}
	if p.read("node_modules/m") != "M\n" {
		t.Error("touched node_modules")
	}

	// The agent can neither see nor change what is saved.
	dirs, _ := filepath.Glob(p.data + "/projects/*/undo")
	if len(dirs) != 1 {
		t.Fatal(dirs)
	}
	if o := p.outside(`cd "` + dirs[0] + `" && cat history.json`); !strings.Contains(o, "sessions") {
		t.Fatal("control failed:", o)
	}
	out = p.agent(`cd "` + dirs[0] + `"; d="` + dirs[0] + `"; ls "$d"; cat "$d/history.json"; echo x > "$d/x"; rm -rf "$d"; mv "$d" "$d.old"; echo tried`)
	if want(t, out, "tried", "not permitted"); strings.Contains(out, "sessions") {
		t.Error("the agent can read the history:", out)
	}
	if _, err := os.Stat(dirs[0] + "/x"); err == nil {
		t.Error("the agent can write in the history")
	}
	want(t, p.run("history"), "   1 ")
	if b, _ := exec.Command("grep", "-rl", "SECRET-1", p.data).Output(); len(b) > 0 {
		t.Errorf("a copy of .env was kept: %s", b)
	}

	want(t, p.run("undo", "../x"), "not a file in this project")
	want(t, p.run("undo", "99"), "no saved session 99")
	if strings.Contains(p.agent("true"), "NOTE") || strings.Contains(p.agent("true"), "changed") {
		t.Error("spoke although nothing changed")
	}
}

func TestUndoRefusesWhileAnAgentRuns(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	p.agent(`echo 1 > a`)
	want(t, p.run("undo", "-y"), "1 file put back")
	c := p.cmd(`echo 2 > a; touch ready; while [ ! -e stop ]; do sleep 0.05; done`)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	for p.outside("ls ready 2>/dev/null") == "" {
	}
	want(t, p.run("undo", "-y"), "still running")
	want(t, p.run("changes"), `"a"`)
	p.outside("touch stop")
	c.Wait()
	want(t, p.run("undo", "-y"), "put back")
	if _, err := os.Stat(p.work + "/a"); err == nil {
		t.Error("not undone")
	}
}

func TestUndoSettings(t *testing.T) {
	t.Parallel()
	p := newProject(t, "[undo]\nenabled = false\n")
	if out := p.agent("echo 1 > a; echo done"); strings.Contains(out, "contain undo") || !strings.Contains(out, "done") {
		t.Error(out)
	}
	want(t, p.run("undo"), "switched off")
	os.Remove(p.work + "/contain.toml")
	p.outside(`printf '[undo]\nenabled = true\nskip = ["logs"]\nmax_file = "1KB"\nkeep = 2\n' > contain.toml`)
	p.agent(`mkdir logs; echo l > logs/l; head -c 2000 /dev/zero > big; echo s > small`)
	out := p.run("changes")
	want(t, out, `"small"`)
	if strings.Contains(out, "logs") || strings.Contains(out, "big") {
		t.Error("saved what it should skip:", out)
	}
	p.outside(`printf '[undo]\nmax_file = "lots"\n' > contain.toml`)
	want(t, p.run("status"), "max_file must be a size")
}

func TestInstructionFilesAreNoted(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	p.outside("echo a > CLAUDE.md")
	out := p.agent(`echo b >> CLAUDE.md; mkdir -p docs node_modules/x; echo c > docs/AGENTS.md; echo c > node_modules/x/CLAUDE.md; echo d > README.md`)
	want(t, out, "NOTE: CLAUDE.md, docs/AGENTS.md changed during the session")
	if strings.Contains(p.agent("cat CLAUDE.md"), "NOTE") {
		t.Error("noted without a change")
	}
}

func TestVeryLargeFolder(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	p.outside(`mkdir -p media/raw; for i in 1 2 3 4 5 6 7 8 9 10 11 12 13; do /usr/sbin/mkfile -n 40m media/raw/$i; done; echo n > media/notes`)
	want(t, p.agent(`rm media/raw/1 media/notes; echo done`), `"media/raw" is very large`, "done", "1 file changed")
	if out := p.run("changes"); strings.Contains(out, "raw") {
		t.Error("lists what it did not save:", out)
	}
	p.outside(`/usr/sbin/mkfile -n 40m media/raw/1`)
	want(t, p.answer("n\n", "echo done"), `"media/raw" is very large. Save it too`, "done")
	if out := p.answer("n\n", "echo done"); strings.Contains(out, "very large") {
		t.Error("asked twice:", out)
	}
	os.Remove(p.data + "/approvals.json")
	want(t, p.answer("y\n", "rm media/raw/2; echo done"), "Save it too", "done", "1 file changed")
	want(t, p.run("undo", "-y"), `bring back   "media/raw/2"`, "1 file put back")
	if st, err := os.Stat(p.work + "/media/raw/2"); err != nil || st.Size() != 40<<20 {
		t.Error("not brought back:", err)
	}
}
