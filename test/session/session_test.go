// Package session runs the finished contain program, with a stand-in for the agent.
package session

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"

	"contain/internal/agent"
	"contain/internal/lock"
)

func build(t *testing.T) (contain, fakeAgent string) {
	dir := t.TempDir()
	contain, fakeAgent = dir+"/contain", dir+"/bin/claude"
	for out, pkg := range map[string]string{contain: "../../cmd/contain", fakeAgent: "../hostile/probe"} {
		if b, err := exec.Command("go", "build", "-o", out, pkg).CombinedOutput(); err != nil {
			t.Fatal(string(b))
		}
	}
	return
}

// The agent pushes "echo pwned" into the terminal, so that the user's shell
// would run it after the agent has quit.
func TestCannotTypeIntoTheUsersShell(t *testing.T) {
	contain, fake := build(t)
	// A shell runs the program and then reads its next command, as a user's would.
	next := func(prog string, env ...string) string {
		c := exec.Command("/bin/bash", "-c", prog+` claude type "echo pwned
"; read -t 2 line; echo "NEXT=[$line]"`)
		if prog == fake {
			c = exec.Command("/bin/bash", "-c", prog+` type "echo pwned
"; read -t 2 line; echo "NEXT=[$line]"`)
		}
		c.Dir, c.Env = t.TempDir(), append(os.Environ(), env...)
		m, err := pty.Start(c)
		if err != nil {
			t.Fatal(err)
		}
		defer m.Close()
		out, _ := io.ReadAll(m)
		c.Wait()
		return string(out)
	}
	if out := next(fake); !strings.Contains(out, "NEXT=[echo pwned]") {
		t.Fatalf("control failed: %s", out)
	}
	out := next(contain, "PATH="+filepath.Dir(fake), "CONTAIN_DIR="+t.TempDir())
	if !strings.Contains(out, "locked to") || !strings.Contains(out, "NEXT=[]") {
		t.Fatalf("the user's shell received a command, or contain did not run: %s", out)
	}
}

// If macOS ever stopped enforcing the rules, the agent must not start.
func TestBrokenLockIsNoticed(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	for _, d := range []string{"/w", "/h", "/t", "/c"} {
		os.Mkdir(root+d, 0o755)
	}
	s := lock.Spec{Workdir: root + "/w", Home: root + "/h", Tmp: root + "/t", Programs: []string{"/usr/bin"}, ProxyPort: 1}
	good, err := lock.Profile(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := lock.Preflight(good, s, root+"/c"); err != nil {
		t.Fatalf("working lock rejected: %v", err)
	}
	for hole, want := range map[string]string{
		"(allow file-read*)":                           "could be read",
		"(allow file-write-create)":                    "could be created",
		"(allow file-write-unlink file-read-metadata)": "could be deleted",
		"(allow network*)":                             "past the approval proxy",
		`(deny file-read* (subpath "/"))`:              "did not start",
		"(this is not a rule":                          "did not start",
	} {
		if err := lock.Preflight(good+hole, s, root+"/c"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v", hole, err)
		}
	}
}

func TestPlantedFolderIsReported(t *testing.T) {
	w := t.TempDir()
	os.MkdirAll(w+"/old/.git/hooks", 0o755)
	os.WriteFile(w+"/old/.git/hooks/pre-push", nil, 0o755)
	time.Sleep(20 * time.Millisecond)
	start := time.Now()
	time.Sleep(20 * time.Millisecond)
	tmp := t.TempDir()
	os.MkdirAll(tmp+"/x/.git/hooks", 0o755)
	os.WriteFile(tmp+"/x/.git/hooks/pre-commit", nil, 0o755)
	os.Chtimes(tmp+"/x/.git/hooks/pre-commit", time.Unix(1, 0), time.Unix(1, 0)) // disguise its age
	os.Rename(tmp+"/x", w+"/sub")
	m, err := lock.Matcher(w, []string{"**/.git/hooks"})
	if err != nil {
		t.Fatal(err)
	}
	got, complete := agent.Changed(w, m, start)
	if len(got) != 1 || !strings.HasSuffix(got[0], "sub/.git/hooks/pre-commit") || !complete {
		t.Fatal(got, complete)
	}
}
