package folder

import (
	"os"
	"testing"
)

func TestCheck(t *testing.T) {
	root, err := Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, data := root+"/Home", root+"/Home/.contain"
	for _, d := range []string{"/Home/code/app", "/Home/.ssh/x", "/Home/Library/Mail", "/Home/.contain/logs", "/Home/.t3/worktrees/a", "/other"} {
		os.MkdirAll(root+d, 0o755)
	}
	os.Symlink(home, home+"/code/link")
	os.Mkdir(home+"/code/a\"b", 0o755)
	for p, ok := range map[string]bool{
		home + "/code/app": true, home + "/.t3/worktrees/a": true, root + "/other": true,
		home: false, root: false, "/": false, "/Users": false, "/tmp": false, "/usr/bin": false, "/Library": false,
		home + "/.ssh": false, home + "/.ssh/x": false, home + "/Library/Mail": false, home + "/.contain": false, home + "/.contain/logs": false,
		home + "/code/link": false, home + "/code/a\"b": false, root + "/HOME/.SSH": false, home + "/missing": false,
	} {
		if got, err := Check(p, home, data); (err == nil) != ok {
			t.Errorf("%s: got %q, %v; want allowed=%v", p, got, err, ok)
		}
	}
	if got, _ := Check(root+"/HOME/CODE/app", home, data); got != home+"/code/app" {
		t.Errorf("letter case not corrected: %s", got)
	}
}

func TestEnsureRealDirRefusesLinks(t *testing.T) {
	root, _ := Canonical(t.TempDir())
	os.Mkdir(root+"/private", 0o700)
	os.Symlink(root+"/private", root+"/home")
	if EnsureRealDir(root+"/home") == nil {
		t.Fatal("followed a planted link")
	}
}
