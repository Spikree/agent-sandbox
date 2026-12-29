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
