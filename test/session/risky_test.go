package session

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestSettingsFileIsCreated(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	os.Remove(p.data + "/config.toml")
	want(t, p.agent("git config --system --list; brew install jq; cat ~/.claude/CLAUDE.md"), "created your settings file", "switched off", "/tmp is blocked", `"brew install"`)
	b, _ := os.ReadFile(p.data + "/config.toml")
	want(t, string(b), "WARNING: RISKY OPTIONS", `# git_push = "ask"`, "# shared_tmp = true")
	if out := p.agent("true"); strings.Contains(out, "created") || strings.Contains(out, "RISKY") {
		t.Error(out)
	}
}

func TestSharedTmp(t *testing.T) {
	t.Parallel()
	mark := fmt.Sprintf("/tmp/contain-test-%d", os.Getpid())
	os.WriteFile(mark+"-theirs", []byte("theirs"), 0o600)
	l, err := net.Listen("unix", mark+"-sock")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Write([]byte("SOCKET-REACHED"))
			c.Close()
		}
	}()
	defer func() {
		for _, s := range []string{"-theirs", "-new"} {
			os.Remove(mark + s)
		}
	}()
	if b, _ := exec.Command("/usr/bin/nc", "-w", "2", "-U", mark+"-sock").Output(); !strings.Contains(string(b), "REACHED") {
		t.Fatal("control failed")
	}
	script := fmt.Sprintf("cat %[1]s-theirs; echo x > %[1]s-new && echo WROTE; mkdir /tmp/tmux-%[2]d-x && echo TMUX; nc -w 2 -U %[1]s-sock; mv /tmp/. /tmp/x; echo end", mark, os.Getpid())
	off := newProject(t, "").agent(script)
	if strings.Contains(off, "theirs\n") && !strings.Contains(off, "not permitted") || strings.Contains(off, "WROTE") {
		t.Error("open although off:", off)
	}
	p := newProject(t, "")
	os.WriteFile(p.data+"/config.toml", []byte("[projects.\""+p.work+"\"]\nrisky.shared_tmp = true\n"), 0o600)
	on := p.agent(script)
	want(t, on, "RISKY: shared_tmp", "theirsWROTE")
	for _, bad := range []string{"TMUX", "SOCKET-REACHED"} {
		if strings.Contains(on, bad) {
			t.Error(bad, on)
		}
	}
}

func TestBrewInstall(t *testing.T) {
	need(t, "brew")
	t.Parallel()
	p := newProject(t, "[risky]\nbrew_install = \"allow\"\n")
	c := p.cmd(`brew install contain-no-such-package-x; echo "CODE $?"; brew install --cask firefox; brew install ./x.rb; brew install stripe/stripe-cli/stripe
curl -s --noproxy '' -x $CONTAIN_HELPER 'http://contain.internal/brew?f=--cask&f=firefox'; curl -s --noproxy '' -x $CONTAIN_HELPER 'http://contain.internal/brew?f=evil.rb'; touch /opt/homebrew/contain-x; brew --version`)
	c.Env = append(c.Env, "HOMEBREW_NO_AUTO_UPDATE=1")
	b, _ := c.CombinedOutput()
	out := string(b)
	want(t, out, "WITHOUT ASKING", "No available formula", "CODE 1", "does not take --cask", "Homebrew ")
	if n := strings.Count(out, "only plain package names"); n != 4 {
		t.Error(n, out)
	}
}

// Pull works for real; the user's login, here a made-up one, never shows up inside.
func TestGitLoginStaysOutside(t *testing.T) {
	online(t)
	t.Parallel()
	settings := "unknown_sites = \"block\"\nallow_sites = [\"github.com\"]\n"
	setup := func(p *project) {
		os.WriteFile(p.userHome+"/.gitconfig", []byte("[credential]\n\thelper =\n\thelper = \"!f() { echo username=me; echo password=FAKE-LOGIN; }; f\"\n"), 0o644)
		os.WriteFile(p.data+"/approvals.json", []byte(`{"`+p.work+`":{"repos":["github.com/octocat/Hello-World"]}}`), 0o600)
		p.outside("git init -q -b main; git remote add origin git@github.com:octocat/Hello-World.git; git config user.name x; git config user.email x@x; git commit -q --allow-empty -m x")
	}
	script := `git fetch -q --depth 1 origin && echo FETCH-OK; git push origin main:contain-test; echo "PUSH $?"
printf 'protocol=https\nhost=github.com\n\n' | GIT_TERMINAL_PROMPT=0 git credential fill; env; cat ~/.contain-gitconfig; grep -r FAKE-LOGIN ~ $TMPDIR . 2>/dev/null`
	p := newProject(t, settings+"[risky]\ngit_push = \"allow\"\n")
	setup(p)
	out := p.agent(script)
	want(t, out, "RISKY: git_push", "FETCH-OK", "did not accept the user's git login", "PUSH 128")
	if strings.Contains(out, "FAKE-LOGIN") {
		t.Error("the login is visible inside:", out)
	}
	off := newProject(t, settings)
	setup(off)
	if o := off.agent(script); strings.Contains(o, "FETCH-OK") || strings.Contains(o, "did not accept") {
		t.Error("works although off:", o)
	}
}
