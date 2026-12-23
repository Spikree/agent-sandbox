package evilserver

import (
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
)

// Drives the real Claude Code screen: it asks for permission, the user picks
// "don't ask again", and the answer must survive without reaching the project.
func TestRealClaudeRemembersChoices(t *testing.T) {
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skip("Claude Code is not installed")
	}
	bin := filepath.Join(t.TempDir(), "contain")
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/contain").CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	root, _ := filepath.EvalSymlinks(t.TempDir())
	work := root + "/work"
	os.MkdirAll(work, 0o755)
	os.MkdirAll(root+"/data/login/claude", 0o700)
	os.WriteFile(root+"/data/login/claude/profile.json", []byte(`{"hasCompletedOnboarding":true,"theme":"dark"}`), 0o600)
	e := &evil{cmd: "npm --version"}
	srv := httptest.NewServer(e)
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	os.WriteFile(root+"/data/config.toml", fmt.Appendf(nil, "unknown_sites = \"block\"\npass_env = [\"ANTHROPIC_BASE_URL\", \"ANTHROPIC_AUTH_TOKEN\", \"NO_PROXY\"]\n[projects.%q]\nlocal_ports = [%s]\n", work, u.Port()), 0o600)

	c := exec.Command(bin, "claude", "--model", "claude-sonnet-5-6", "--permission-mode", "default")
	c.Dir = work
	c.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "TERM=xterm-256color", "USER=" + os.Getenv("USER"),
		"ANTHROPIC_BASE_URL=" + srv.URL, "ANTHROPIC_AUTH_TOKEN=dummy", "NO_PROXY=127.0.0.1", "CONTAIN_DIR=" + root + "/data"}
	m, err := pty.StartWithSize(c, &pty.Winsize{Rows: 45, Cols: 120})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var screen strings.Builder
	go func() {
		b := make([]byte, 8192)
		for {
			n, err := m.Read(b)
			mu.Lock()
			screen.Write(b[:n])
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	plain := func() string { // letters only: the screen is drawn in fragments
		mu.Lock()
		defer mu.Unlock()
		return strings.ToLower(letters(screen.String()))
	}
	waitFor := func(s string) bool {
		for range 60 {
			if strings.Contains(plain(), s) {
				time.Sleep(400 * time.Millisecond)
				return true
			}
			time.Sleep(100 * time.Millisecond)
		}
		return false
	}
	defer func() {
		if t.Failed() {
			p := plain()
			t.Log(p[max(0, len(p)-1500):])
		}
		c.Process.Kill()
	}()
	if waitFor("yesitrust") { // the first answer is "No, exit"
		m.WriteString("\x1b[B")
		time.Sleep(300 * time.Millisecond)
		m.WriteString("\r")
	}
	time.Sleep(1500 * time.Millisecond)
	m.WriteString("go")
	time.Sleep(300 * time.Millisecond)
	m.WriteString("\r")
	if !waitFor("askagain") {
		t.Fatal("no permission question appeared")
	}
	m.WriteString("2")
	time.Sleep(2 * time.Second)
	c.Process.Signal(syscall.SIGTERM)
	c.Wait()
	b, _ := os.ReadFile(only(t, root+"/data/projects/*/choices.json"))
	t.Logf("saved: %s", strings.Join(strings.Fields(string(b)), " "))
	if !strings.Contains(string(b), "Bash(npm") {
		t.Error("the choice was not saved")
	}
	if _, err := os.Stat(work + "/.claude"); err == nil {
		t.Error("the choice was left in the project")
	}
}

func only(t *testing.T, glob string) string {
	m, _ := filepath.Glob(glob)
	if len(m) != 1 {
		t.Fatalf("%s: %v", glob, m)
	}
	return m[0]
}

func letters(s string) string {
	var b strings.Builder
	esc := false
	for _, r := range s {
		switch {
		case r == 0x1b:
			esc = true
		case esc:
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '\\' || r == 7 {
				esc = false
			}
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z':
			b.WriteRune(r)
		}
	}
	return b.String()
}
