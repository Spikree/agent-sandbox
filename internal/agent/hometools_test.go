package agent

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"contain/internal/folder"
)

func TestHomeToolsAndPath(t *testing.T) {
	home, _ := folder.Canonical(t.TempDir())
	for _, d := range []string{".nvm/versions/node/v22.1.0/bin", ".cargo/bin", ".ssh", "bin"} {
		os.MkdirAll(filepath.Join(home, d), 0o755)
	}
	put(t, home+"/.cargo/credentials.toml", "token")
	os.MkdirAll(home+"/.bun", 0o755)
	os.Symlink(home+"/.ssh", home+"/.bun/bin") // must not lead into .ssh
	got := HomeTools(home)
	if want := []string{home + "/.nvm/versions", home + "/.cargo/bin"}; !slices.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
	node := home + "/.nvm/versions/node/v22.1.0/bin"
	p := filepath.SplitList(Path(home+"/bin:"+node+":"+home+"/.ssh:/usr/bin:"+home+"/.cargo/bin", "/first", append(got, "/usr/bin")))
	if !slices.Equal(p[:4], []string{"/first", node, "/usr/bin", home + "/.cargo/bin"}) || slices.Contains(p, home+"/bin") || slices.Contains(p, home+"/.ssh") {
		t.Fatal(p)
	}
}
