package history

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLockedFiles(t *testing.T) {
	w := setup(t)
	w.sh(`echo one > a; chflags uchg a; echo two > b; chmod 400 b; echo three > c; xattr -w note hello c`)
	before := tree(w.work)
	w.session(`chflags nouchg a; rm -f a b c`)
	_, failed := w.undo(0, "")
	w.none(failed)
	w.same("undo", before)
	w.sh(`test "$(xattr -p note c)" = hello`)
}

// If a kept copy is lost or damaged, contain must say so and not claim success.
func TestDamagedCopies(t *testing.T) {
	w := setup(t)
	w.sh(`echo one > a; echo two > b; echo three > c`)
	w.session(`echo x > a; echo x > b; echo x > c`)
	kept, _ := filepath.Glob(w.dir + "/store/files/*/*")
	for _, f := range kept {
		switch b, _ := os.ReadFile(f); string(b) {
		case "one\n":
			os.Remove(f)
		case "two\n":
			os.WriteFile(f, []byte("bad\n"), 0o600)
		}
	}
	_, failed := w.undo(0, "")
	if failed["a"] == "" || failed["b"] == "" || failed["c"] != "" {
		t.Error(failed)
	}
	for _, f := range []string{"/a", "/b"} {
		if b, _ := os.ReadFile(w.work + f); string(b) != "x\n" {
			t.Errorf("%s was lost: %q", f, b)
		}
	}
	if left, _ := filepath.Glob(w.work + "/.contain-*"); len(left) > 0 {
		t.Error("left", strings.Join(left, " "))
	}
}
