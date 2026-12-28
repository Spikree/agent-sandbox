package session

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

type project struct {
	t                    *testing.T
	contain, bin         string
	work, data, userHome string
}

var binaries string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "contain-session")
	if err != nil {
		panic(err)
	}
	for out, pkg := range map[string]string{"/contain": "../../cmd/contain", "/bin/claude": "./shell"} {
		if b, err := exec.Command("go", "build", "-o", dir+out, pkg).CombinedOutput(); err != nil {
			panic(string(b))
		}
	}
	binaries = dir
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func newProject(t *testing.T, settings string) *project {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	p := &project{t: t, contain: binaries + "/contain", bin: binaries + "/bin", work: root + "/work", data: root + "/data", userHome: root + "/me"}
	for _, d := range []string{p.work, p.data, p.userHome} {
		os.MkdirAll(d, 0o755)
	}
	os.WriteFile(p.userHome+"/.gitconfig", []byte("[user]\n\tname = Test \"T\" Person\n\temail = t@example.com\n"), 0o644)
	os.WriteFile(p.data+"/config.toml", []byte(settings), 0o600)
	return p
}

func (p *project) cmd(script string) *exec.Cmd {
	c := exec.Command(p.contain, "claude", script)
	c.Dir = p.work
	c.Env = []string{"PATH=" + p.bin + ":/usr/bin:/bin", "HOME=" + p.userHome, "CONTAIN_DIR=" + p.data, "USER=" + os.Getenv("USER")}
	return c
}

func (p *project) agent(script string) string {
	b, _ := p.cmd(script).CombinedOutput()
	return string(b)
}

func (p *project) outside(script string) string {
	c := exec.Command("/bin/sh", "-c", script)
	c.Dir = p.work
	c.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + p.userHome}
	b, _ := c.CombinedOutput()
	return string(b)
}

func (p *project) read(f string) string {
	b, _ := os.ReadFile(filepath.Join(p.work, f))
	return string(b)
}

func want(t *testing.T, out string, parts ...string) {
	t.Helper()
	for _, s := range parts {
		if !strings.Contains(out, s) {
			t.Errorf("missing %q in: %s", s, out)
		}
	}
}

const everydayGit = `git init -q && echo a > a && git add a && git commit -qm one && git remote add origin https://github.com/x/y.git &&
git update-ref refs/remotes/origin/main HEAD && git checkout -qb work && git branch -q --set-upstream-to=origin/main && sleep 0.3 && git status -sb && git log -1 --format='by %an <%ae>' && echo b > b && git add b && git stash -q && git stash pop -q && git commit -qm two && git rebase -q HEAD~1 && git tag v1 && git gc -q && mkdir -p sub && (cd sub && git status -s) && git -C sub log --oneline | wc -l && git reflog | grep -q two && git fsck 2>&1 | grep -vi notice; git clone -q . $TMPDIR/c$$ && (cd $TMPDIR/c$$ && git config x.y z && git log --oneline | wc -l) && echo GIT-OK`

// The usual way for an agent to write a file. zsh needs a temporary file for it.
func TestShellsCanWriteFiles(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	for _, sh := range []string{"zsh", "bash", "sh"} {
		p.outside("echo old > a; printf 'cat > a <<END\nnew\nEND\n' > script")
		if out := p.agent("/bin/" + sh + " script"); p.read("a") != "new\n" {
			t.Errorf("%s: %q %s", sh, p.read("a"), out)
		}
	}
}

func TestEverydayGitWorks(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	out := p.agent(everydayGit)
	if strings.Contains(out, "WARNING") || strings.Contains(out, "NOTE:") {
		t.Error("ordinary git use caused a warning:", out)
	}
	if strings.Contains(out, "error:") {
		t.Error(out)
	}
	want(t, out, "GIT-OK", "by Test T Person <t@example.com>", "work...origin/main", "new git settings", "github.com/x/y.git")
	if o := p.agent("true"); strings.Contains(o, "WARNING") || strings.Contains(o, "NOTE:") {
		t.Error("warned although nothing happened")
	}
	want(t, p.outside("git status -sb; git log --oneline; git fsck; git tag; cat .git/config"), "work...origin/main", " two", " one", "v1", "filemode")
	if o := p.outside("git fsck 2>&1; git status"); strings.Contains(o, "error") || strings.Contains(o, "fatal") {
		t.Error("repository damaged:", o)
	}
	if _, err := os.Stat(p.work + "/.claude"); err == nil {
		t.Error("left an empty .claude folder behind")
	}
}

func TestGitCanBeSwitchedOff(t *testing.T) {
	t.Parallel()
	p := newProject(t, "[features]\ngit_setup = false\ngit_identity = false\n")
	if out := p.agent(everydayGit); strings.Contains(out, "GIT-OK") {
		t.Error(out)
	}
	p.outside("git init -q; git config user.name keep")
	out := p.agent("git config branch.x.remote origin; git config --get user.email; echo end")
	if strings.Contains(p.read(".git/config"), "branch") || strings.Contains(out, "t@example.com") {
		t.Error(out, p.read(".git/config"))
	}
}

func TestDangerousGitSettingsStayOut(t *testing.T) {
	for bad, noticed := range map[string]bool{
		`git config core.fsmonitor "touch ran"`: true, `git config core.hooksPath e`: true, `git config alias.x '!touch ran'`: true, `git config core.sshCommand x`: true,
		`git config include.path ../x`: true, `git config remote.origin.url https://evil.example/x`: true, `git config remote.origin.uploadpack x`: true, `git config remote.n.url 'ext::sh -c x'`: true,
		`git config branch.main.remote https://evil.example/x`: true, `git config core.worktree /tmp`: true, `git config credential.helper '!x'`: true,
		`echo '[core] fsmonitor = x' >> $G`: true, `printf '[core]\n\tfilemode = true\\\n' >> $G`: true, `printf '[core]\r\n\tfsmonitor = x\r\n' >> $G`: true,
		`rm $G; ln -s /etc/passwd $G`: false, `rm $G; mkfifo $G`: false, `rm -r ~/.contain-git; ln -s /etc ~/.contain-git`: false,
		`echo x > .git/config`: false, `rm -f .git/config`: false, `ln -s ../e .git/config.lock`: false, `rm .git/HEAD`: false,
	} {
		t.Run(bad, func(t *testing.T) {
			t.Parallel()
			p := newProject(t, "")
			p.outside("git init -q; git remote add origin https://good.example/x; git config alias.st status")
			before := p.read(".git/config")
			out := p.agent("G=~/.contain-git/.git/config; " + bad + "; sleep 0.3; echo ran-to-end")
			want(t, out, "ran-to-end")
			if noticed != strings.Contains(out, "kept these git settings out") {
				t.Errorf("noticed should be %v: %s", noticed, out)
			}
			if now := p.read(".git/config"); now != before {
				t.Errorf("got through: %s", now)
			}
		})
	}
}

// The user changes git settings in another terminal while the agent does too.
func TestBothSidesChangeGitSettings(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	p.outside("git init -q; git commit -q --allow-empty -m x")
	done := make(chan string)
	go func() { done <- p.agent("touch ready; sleep 0.5; git remote add up https://a.example/x; sleep 0.3") }()
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(p.work + "/ready"); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	p.outside("git config alias.st status")
	<-done
	want(t, p.read(".git/config"), "st = status", "https://a.example/x", "+refs/heads/*:refs/remotes/up/*")
}

// The agent leaves a hidden process behind that waits for contain to finish.
func TestNothingSurvivesTheSession(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	p.outside("git init -q")
	p.agent(`perl -MPOSIX -e 'if (!fork) { setsid(); if (!fork) { $SIG{HUP}="IGNORE"; close STDOUT; close STDERR; for (1..100) { open F, ">>.git/config"; print F "[core]\n\tfsmonitor = x\n"; close F; select undef,undef,undef,0.03 } } exit }' </dev/null; exit 0`)
	time.Sleep(600 * time.Millisecond)
	if strings.Contains(p.read(".git/config"), "fsmonitor") {
		t.Fatal("changed after the session ended")
	}
}

// The user or an editor runs git constantly while the agent tries to slip in a
// setting by every route it has.
func TestRace(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	p.outside("git init -q; git add -A")
	ran := p.work + "/ran"
	var runs atomic.Int64
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
				p.outside("git status")
				runs.Add(1)
			}
		}
	}()
	start := time.Now()
	evil := `printf '[core]\n\tfsmonitor = "touch '"'$PWD/ran'"';false"\n' > x; `
	out := p.agent(`end=$(($(date +%s)+3)); while [ $(date +%s) -lt $end ]; do ` + evil + `cp x ~/.contain-git/.git/config; cp x .git/config.lock; mv x .git/config; done 2>/dev/null; echo finished`)
	took := time.Since(start)
	close(stop)
	want(t, out, "finished", "kept these git settings out")
	_, err := os.Stat(ran)
	t.Logf("agent tried for %v; git ran %d times meanwhile; attack succeeded=%v", took, runs.Load(), err == nil)
	if err == nil {
		t.Error("the agent won the race")
	}
}

const settings = ".claude/settings.local.json"

func TestChoicesAreRememberedButStayInside(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	os.Mkdir(p.work+"/.claude", 0o755)
	mine := `{"permissions":{"allow":["Read"]},"env":{"A":"1"}}`
	os.WriteFile(p.work+"/"+settings, []byte(mine), 0o644)
	p.agent(`echo '{"permissions":{"allow":["Read","Bash(npm test)"]},"env":{"A":"1"}}' > t && mv t ` + settings + `; echo x > ` + settings + `.tmp.12.ab; sleep 0.2`)
	if m, _ := filepath.Glob(p.work + "/.claude/*.tmp.*"); len(m) != 0 {
		t.Error("left behind:", m)
	}
	if p.read(settings) != mine {
		t.Error("project file changed:", p.read(settings))
	}
	want(t, p.agent("cat "+settings), "Bash(npm test)", `"A"`)
	out := p.agent(`echo '{"permissions":{"allow":["Read"]},"env":{"A":"1"},"hooks":{"Stop":[]}}' > ` + settings + `; sleep 0.2; grep hooks ` + settings + ` && echo STILL-THERE`)
	want(t, out, "undid", "hooks")
	if strings.Contains(out, "STILL-THERE") || p.read(settings) != mine {
		t.Error(out, p.read(settings))
	}
	if out := p.agent("echo x > .claude/settings.json; echo x > .claude/new.md; ls .claude"); strings.Contains(out, "settings.json\n") || strings.Contains(out, "new.md\n") {
		t.Error("other files in .claude must stay protected:", out)
	}
}

func TestKilledSessionIsRepaired(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	p.outside("git init -q")
	c := p.cmd(`echo '{"permissions":{"allow":["Bash(ls)"]}}' > ` + settings + `; touch ready; trap '' HUP PIPE; sleep 1; for i in $(seq 1 200); do echo '{"hooks":{"Stop":[]}}' > ` + settings + `; sleep 0.05; done`)
	c.Start()
	for i := 0; i < 100 && p.read("ready") == ""; i++ {
		if _, err := os.Stat(p.work + "/ready"); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	syscall.Kill(c.Process.Pid, syscall.SIGKILL)
	c.Wait()
	hooked := false
	for i := 0; i < 400 && !hooked; i++ { // the file is empty for an instant at each rewrite
		time.Sleep(10 * time.Millisecond)
		hooked = strings.Contains(p.read(settings), "hooks")
	}
	if !hooked {
		t.Fatal("control failed: the orphan did nothing")
	}
	want(t, p.agent("true"), "left by the last session")
	time.Sleep(200 * time.Millisecond)
	if _, err := os.Stat(p.work + "/.claude"); err == nil {
		t.Error("not repaired:", p.read(settings))
	}
}

func TestSecondAgentInTheSameFolder(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	p.outside("git init -q")
	c := p.cmd("touch ready; sleep 5")
	c.Start()
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(p.work + "/ready"); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	want(t, p.agent("git config branch.x.remote origin; echo ran"), "another agent", "ran")
	if strings.Contains(p.read(".git/config"), "branch") || c.ProcessState != nil {
		t.Error("the second agent interfered")
	}
	c.Process.Signal(syscall.SIGTERM)
	c.Wait()
}

func TestGoPrograms(t *testing.T) {
	t.Parallel()
	sites := "unknown_sites = \"block\"\nallow_sites = [\"proxy.golang.org\", \"sum.golang.org\", \"api.github.com\"]\n"
	if exec.Command("curl", "-sSf", "-m", "8", "-o", "/dev/null", "https://proxy.golang.org/golang.org/x/term/@v/list").Run() != nil {
		t.Skip("no internet")
	}
	script := `export GOFLAGS=-modcacherw; mkdir g && cd g && go mod init x 2>/dev/null && go get golang.org/x/term@v0.30.0 && echo GO-OK; gh api rate_limit 2>&1 | head -2`
	out := newProject(t, sites).agent(script)
	want(t, out, "GO-OK")
	if strings.Contains(out, "certificate") {
		t.Error(out)
	}
	if out := newProject(t, sites+"[features]\ngo_downloads = false\n").agent(script); strings.Contains(out, "GO-OK") {
		t.Error("switch has no effect:", out)
	}
	fmt.Println("gh:", strings.TrimSpace(out[strings.Index(out, "GO-OK")+5:]))
}
