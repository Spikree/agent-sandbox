package session

import (
	"os"
	"strings"
	"testing"
)

// git init with a folder must never make a repository in the project instead.
func TestGitInitWithAFolder(t *testing.T) {
	t.Parallel()
	for _, before := range []string{"", "git init -q -b main"} {
		for _, args := range []string{"demo", "-q demo", "-b main demo", "demo -b main", "--initial-branch=x demo", "old", "a/b", "'with space'"} {
			p := newProject(t, "")
			p.outside("mkdir old; " + before)
			out := p.agent("git init " + args + "; echo rc $?")
			want(t, out, "Operation not permitted")
			if strings.Contains(out, "rc 0") || strings.Contains(out, "Initialized") {
				t.Errorf("git init %s: %s", args, out)
			}
			if _, err := os.Stat(p.work + "/.git/HEAD"); (err == nil) != (before != "") {
				t.Errorf("git init %s made a repository of the project: %s", args, out)
			}
		}
	}
	// The project itself, in every way to say so, and folders outside it.
	for _, run := range []string{"git init", "git init .", `git init "$PWD"`, "git init -b trunk", "git init -b trunk .", "git init --initial-branch=trunk", "mkdir -p sub; git -C sub init ..", "mkdir -p sub; cd sub; git init .."} {
		p := newProject(t, "")
		out := p.agent(run + ` && cd "$CONTAIN_WORK" && echo a > a && git add . && git commit -qm x && git branch --show-current && echo DONE; git init -q "$HOME/other" && git -C "$HOME/other" status -s && echo OTHER`)
		branch := "main\n"
		if strings.Contains(run, "trunk") {
			branch = "trunk\n"
		}
		want(t, out, branch+"DONE", "OTHER")
		if got := p.outside("git log --format=%s; git status --short"); got != "x\n" {
			t.Errorf("%s: %q %s", run, got, out)
		}
	}
}

// The ways that the README gives for a repository in a subfolder.
func TestRepositoryInASubfolder(t *testing.T) {
	t.Parallel()
	const use = "cd demo && echo x > f && git add . && git commit -qm one && git checkout -qb work && git commit -qm two --allow-empty && echo COMMITTED; "
	p := newProject(t, "")
	p.outside("git init -q; git init -q demo")
	out := p.agent(use + "git remote add origin https://github.com/x/y.git; echo rc $?; cd \"$TMPDIR\" && git init -q demo && " + use)
	if want(t, out, "Operation not permitted"); strings.Count(out, "COMMITTED") != 2 || strings.Contains(out, "rc 0") {
		t.Error(out)
	}

	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, setting, _ := strings.Cut(string(readme), "```toml\n  unprotect = ")
	setting, _, ok := strings.Cut(setting, "\n")
	if !ok {
		t.Fatal("the README no longer has the setting")
	}
	p = newProject(t, "")
	os.WriteFile(p.work+"/contain.toml", []byte("unprotect = "+setting+"\n"), 0o644)
	want(t, p.agent("git init -q demo; echo END"), "these are left out", "Operation not permitted", "END") // nobody there to say yes
	p.outside("rm -rf demo")
	out = p.answer("y\n", "git init -q demo; git clone -q demo copy; "+use+"git remote add origin https://github.com/x/y.git && echo REMOTE")
	want(t, out, "Allow all of this?", "COMMITTED", "REMOTE", "new git repositories", `"demo"`, `"copy"`)
}
