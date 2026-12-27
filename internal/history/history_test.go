package history

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"contain/internal/lock"
)

type world struct {
	*testing.T
	dir, work, out string
	max            int64
	leave          []string
}

func setup(t *testing.T) *world {
	t.Parallel()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	w := &world{T: t, dir: root + "/data", work: root + "/work", out: root + "/outside", max: 1000}
	os.Mkdir(w.work, 0o755)
	os.Mkdir(w.out, 0o755)
	return w
}

func (w *world) sh(script string) {
	w.Helper()
	c := exec.Command("/bin/bash", "-ec", script)
	c.Dir, c.Env = w.work, []string{"PATH=/usr/bin:/bin", "OUT=" + w.out, "HOME=" + w.out,
		"GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@a", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@a"}
	if b, err := c.CombinedOutput(); err != nil {
		w.Fatalf("%s: %v: %s", script, err, b)
	}
}

func (w *world) look() (Scan, error) {
	skip, err := lock.Matcher(w.work, []string{"node_modules"})
	if err != nil {
		w.Fatal(err)
	}
	return Look(w.work, Rules{Skip: skip, MaxFile: w.max, Leave: w.leave})
}

func (w *world) with(f func(*History, Scan) error) error {
	s, err := w.look()
	if err != nil {
		w.Fatal(err)
	}
	return With(w.dir, w.work, true, func(h *History) error { return f(h, s) })
}

func (w *world) session(script string) int {
	w.Helper()
	n, changes := 0, 0
	err := w.with(func(h *History, s Scan) (err error) { n, err = h.Begin(s, true); return })
	w.sh(script)
	if err == nil {
		err = w.with(func(h *History, s Scan) (err error) { changes, err = h.End(n, s, 5); return })
	}
	if err != nil {
		w.Fatal(err)
	}
	return changes
}

func (w *world) apply(plan func(*History, Scan) (Plan, error)) (Plan, map[string]string) {
	w.Helper()
	var p Plan
	var failed map[string]string
	if err := w.with(func(h *History, s Scan) (err error) {
		if p, err = plan(h, s); err == nil {
			failed, err = h.Apply(p, w.look)
		}
		return
	}); err != nil {
		w.Fatal(err)
	}
	return p, failed
}

func (w *world) undo(n int, path string) (Plan, map[string]string) {
	w.Helper()
	return w.apply(func(h *History, s Scan) (Plan, error) { return h.Undo(n, path, s) })
}

func (w *world) redo() (Plan, map[string]string) {
	w.Helper()
	return w.apply(func(h *History, s Scan) (Plan, error) { return h.Redo(s) })
}

// tree describes everything in dir: names, kinds, modes and contents.
func tree(dir string) string {
	var b strings.Builder
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		st, err := os.Lstat(p)
		if err != nil {
			return nil
		}
		c, _ := os.Readlink(p)
		if st.Mode().IsRegular() {
			x, _ := os.ReadFile(p)
			c = string(x)
		}
		fmt.Fprintf(&b, "%q %v %q\n", strings.TrimPrefix(p, dir), st.Mode(), c)
		return nil
	})
	return b.String()
}

func (w *world) same(what, want string) {
	w.Helper()
	if got := tree(w.work); got != want {
		w.Errorf("%s: wanted\n%s\ngot\n%s", what, want, got)
	}
}

func (w *world) none(failed map[string]string) {
	w.Helper()
	if len(failed) > 0 {
		w.Error("failed:", failed)
	}
}

const start = `mkdir -p src/deep other; echo one > src/a; echo two > src/deep/b; echo three > other/c; echo run > go.sh; chmod 755 go.sh
ln -s src/a link; : > nothing; printf 'x' > "$(printf 'odd\n\t"name')"; printf 'x' > "$(printf 'u\xcc\x88mlaut')"; echo d > -dash; echo star > '*'; echo colon > ':(top)x'`

func TestUndoAndRedo(t *testing.T) {
	for name, change := range map[string]string{
		"ordinary":       `echo ONE > src/a; rm -r src/deep; mkdir -p new/dir; echo n > new/dir/f; chmod 644 go.sh; echo more >> nothing`,
		"everything":     `find . -mindepth 1 -delete`,
		"odd names":      `rm -- -dash '*' ':(top)x' *mlaut; echo y > "$(printf 'odd\n\t"name')"; echo z > '**'`,
		"links":          `ln -sf other/c link; rm src/a; ln -s ../other src/a`,
		"file to folder": `rm src/a; mkdir src/a; echo in > src/a/x; rm -r other; echo file > other`,
		"case":           `mv src/a src/tmp; mv src/tmp src/A; mv other OTHER2; mv OTHER2 Other`,
		"rename folder":  `mv src lib; echo more >> lib/a`,
		"folder to link": `mv src src2; ln -s src2 src; ln -s "$OUT" away; rm -r other; ln -s "$OUT" other`,
		"same size":      `echo eno > src/a; touch -t 200001010000 src/a`,
	} {
		t.Run(name, func(t *testing.T) {
			w := setup(t)
			w.sh(start + `; echo secret > "$OUT/c"`)
			outside := tree(w.out)
			before := tree(w.work)
			if w.session(change) == 0 {
				t.Error("noticed no change")
			}
			after := tree(w.work)
			_, failed := w.undo(0, "")
			w.none(failed)
			w.same("undo", before)
			_, failed = w.redo()
			w.none(failed)
			w.same("redo", after)
			_, failed = w.undo(0, "")
			w.none(failed)
			w.same("undo again", before)
			if tree(w.out) != outside {
				t.Error("something outside the project changed:", tree(w.out))
			}
		})
	}
}

// A folder that has become a link must not lead contain out of the project.
func TestLinksAreNotFollowed(t *testing.T) {
	w := setup(t)
	w.sh(`mkdir src; echo mine > src/keys; echo old > "$OUT/keys"; ln "$OUT/keys" hard`)
	w.session(`echo agent > src/keys; rm hard; echo x > hard`)
	w.sh(`rm -r src; ln -s "$OUT" src; rm hard; ln "$OUT/keys" hard`)
	p, failed := w.undo(0, "")
	if len(failed) == 0 || !p.Items[0].Edited {
		t.Error("should have refused:", p, failed)
	}
	if b, _ := os.ReadFile(w.out + "/keys"); string(b) != "old\n" {
		t.Errorf("wrote outside the project: %q", b)
	}
}

func TestContentsAreKeptExactly(t *testing.T) {
	w := setup(t)
	w.sh(`printf '* text=auto eol=lf ident filter=evil\n*.u working-tree-encoding=UTF-16\n' > .gitattributes; printf 'a\r\nb\n$Id: 1$\r\n' > f; printf 'plain' > x.u; printf '*\n' > .gitignore
git config --global filter.evil.clean 'touch "$OUT/ran"; cat'; git config --global filter.evil.smudge 'touch "$OUT/ran"; cat'`)
	before := tree(w.work)
	w.session(`rm -f f x.u .gitignore .gitattributes`)
	_, failed := w.undo(0, "")
	w.none(failed)
	w.same("undo", before)
	if _, err := os.Stat(w.out + "/ran"); err == nil {
		t.Error("ran a program from the user's git settings")
	}
}

func TestTheProjectsGitIsLeftAlone(t *testing.T) {
	w := setup(t)
	w.sh(`git init -q; echo a > a; echo s > staged; git add a; git commit -qm one; git add staged; mkdir lib; cd lib; git init -q; echo l > l; git add l; git commit -qm lib`)
	git := tree(w.work+"/.git") + tree(w.work+"/lib/.git")
	before := tree(w.work)
	w.session(`echo b >> a; rm lib/l; echo n > lib/n`)
	_, failed := w.undo(0, "")
	w.none(failed)
	w.same("undo", before)
	if tree(w.work+"/.git")+tree(w.work+"/lib/.git") != git {
		t.Error("changed .git")
	}
}

func TestOnlyTheSessionIsTakenBack(t *testing.T) {
	w := setup(t)
	w.sh(`echo 0 > a; echo 0 > b; echo 0 > c`)
	w.session(`echo 1 > a; echo 1 > b; echo 1 > new`)
	w.sh(`echo me > b; echo me > c; echo me > mine`)
	p, failed := w.undo(0, "")
	w.none(failed)
	want := map[string]string{"a": "0\n", "b": "0\n", "c": "me\n", "mine": "me\n", "new": ""}
	for f, v := range want {
		if b, _ := os.ReadFile(w.work + "/" + f); string(b) != v {
			t.Errorf("%s is %q, not %q", f, b, v)
		}
	}
	for _, i := range p.Items {
		if i.Edited != (i.Path == "b") {
			t.Errorf("%s: edited=%v", i.Path, i.Edited)
		}
	}
	_, failed = w.redo()
	w.none(failed)
	if b, _ := os.ReadFile(w.work + "/b"); string(b) != "me\n" {
		t.Errorf("redo lost the user's edit: %q", b)
	}
}

func TestSeveralSessions(t *testing.T) {
	w := setup(t)
	w.sh(`echo 0 > a; echo 0 > b`)
	states := []string{tree(w.work)}
	for i := 1; i <= 3; i++ {
		w.session(fmt.Sprintf(`echo %d > a; echo %d > f%d; mkdir d%d; echo x > d%d/x`, i, i, i, i, i))
		states = append(states, tree(w.work))
	}
	w.undo(0, "") // one step at a time
	w.same("undo 3", states[2])
	w.undo(0, "")
	w.same("undo 2", states[1])
	w.redo()
	w.same("redo 2", states[2])
	w.redo()
	w.same("redo 3", states[3])
	w.undo(2, "") // several at once
	w.same("undo from 2", states[1])
	w.redo()
	w.same("redo from 2", states[3])

	w.undo(0, "a") // one file
	if b, _ := os.ReadFile(w.work + "/a"); string(b) != "2\n" {
		t.Errorf("a is %q", b)
	}
	if _, err := os.Stat(w.work + "/f3"); err != nil {
		t.Error("undid more than one file")
	}
	w.undo(0, "")
	w.same("undo the rest", states[2])

	w.session(`echo 4 > a`)
	if err := w.with(func(h *History, s Scan) error { _, err := h.Redo(s); return err }); err == nil {
		t.Error("redo should end with the next session")
	}
}

func TestOldSessionsAreForgotten(t *testing.T) {
	w := setup(t)
	w.sh(`echo 0 > a`)
	var states []string
	for i := 1; i <= 12; i++ {
		states = append(states, tree(w.work))
		w.session(fmt.Sprintf(`head -c 700 /dev/urandom | base64 > a; head -c 700 /dev/urandom | base64 > f%d`, i))
	}
	w.with(func(h *History, _ Scan) error {
		if n := len(h.Sessions()); n != 5 || h.Sessions()[0].N != 8 {
			t.Error("kept", h.Sessions())
		}
		return nil
	})
	w.undo(8, "")
	w.same("oldest", states[7])
	var size int64
	filepath.WalkDir(w.dir+"/store", func(p string, d fs.DirEntry, _ error) error {
		if st, err := d.Info(); err == nil && st.Mode().IsRegular() {
			size += st.Size()
		}
		return nil
	})
	if size > 60000 {
		t.Error("the store does not shrink:", size)
	}
}

func TestWhatCannotBeSaved(t *testing.T) {
	w := setup(t)
	w.sh(`head -c 900 /dev/zero > grows; head -c 1100 /dev/zero > shrinks; head -c 1100 /dev/zero > gone; echo s > shut; chmod 0 shut
mkdir -p data node_modules/m; echo d > data/d; echo m > node_modules/m/m; mkfifo pipe`)
	w.session(`head -c 1100 /dev/zero > grows; echo small > shrinks; rm gone; chmod 644 shut; echo M > node_modules/m/m`)
	p, failed := w.undo(0, "")
	w.none(failed)
	if len(p.Items) != 1 || p.Items[0].Path != "grows" || !p.Items[0].Final {
		t.Errorf("%+v", p.Items)
	}
	if !slices.Contains([]string{"too big"}, p.Cannot["shrinks"]) || p.Cannot["shut"] == "" {
		t.Error(p.Cannot)
	}
	if b, _ := os.ReadFile(w.work + "/shrinks"); string(b) != "small\n" {
		t.Error("lost a file that was not saved")
	}
	if st, _ := os.Stat(w.work + "/grows"); st.Size() != 900 {
		t.Error("not put back")
	}
	w.redo()
	if st, err := os.Stat(w.work + "/grows"); err != nil || st.Size() != 900 {
		t.Error("redo removed a file that it could not bring back")
	}
	// A folder that becomes very large during a session is not a deleted one.
	n := 0
	w.with(func(h *History, s Scan) (err error) { n, err = h.Begin(s, true); return })
	w.leave = []string{"data"}
	w.with(func(h *History, s Scan) error {
		if c, err := h.End(n, s, 5); c != 0 || err != nil {
			t.Error("counted", c, err)
		}
		return nil
	})
}

func TestCutOffSession(t *testing.T) {
	w := setup(t)
	w.sh(`echo 0 > a`)
	before := tree(w.work)
	w.with(func(h *History, s Scan) (err error) { _, err = h.Begin(s, true); return })
	w.sh(`echo 1 > a`)
	_, failed := w.undo(0, "")
	w.none(failed)
	w.same("undo without an end", before)
	w.redo()
	w.with(func(h *History, s Scan) (err error) { _, err = h.Begin(s, true); return })
	w.undo(1, "")
	w.same("after the next start", before)
}

// cutter is a store that stops contain for good after a few files.
type cutter struct {
	Store
	after int
}

func (c cutter) Write(id string, paths []string, temp string) error {
	n := min(c.after, len(paths))
	c.Store.Write(id, paths[:n], temp)
	if n < len(paths) { // half a file
		w := c.Store.(store).work
		os.WriteFile(filepath.Join(w, filepath.Dir(paths[n]), temp), []byte("hal"), 0o600)
	}
	panic("cut off")
}

func (w *world) cutOff(after int, plan func(*History, Scan) (Plan, error)) {
	defer func() {
		if recover() == nil {
			w.Error("was not cut off")
		}
	}()
	w.with(func(h *History, s Scan) error {
		p, err := plan(h, s)
		if err != nil {
			w.Fatal(err)
		}
		h.store = cutter{h.store, after}
		h.Apply(p, w.look)
		return nil
	})
}

func (w *world) finish(what string) (n int, failed map[string]string) {
	w.Helper()
	if err := w.with(func(h *History, _ Scan) (err error) {
		if h.Unfinished() != what {
			w.Fatalf("unfinished: %q", h.Unfinished())
		}
		n, failed, err = h.Finish(w.look)
		if h.Unfinished() != "" {
			w.Error("still unfinished")
		}
		return
	}); err != nil {
		w.Fatal(err)
	}
	return
}

func lastUndo(h *History, s Scan) (Plan, error) { return h.Undo(0, "", s) }
func lastRedo(h *History, s Scan) (Plan, error) { return h.Redo(s) }

func TestCutOffUndo(t *testing.T) {
	for after := range 8 {
		t.Run(fmt.Sprint(after), func(t *testing.T) {
			w := setup(t)
			w.sh(start)
			before := tree(w.work)
			w.session(`echo ONE > src/a; rm -r src/deep; mkdir -p new/dir; echo n > new/dir/f; ln -sf other/c link; echo 2 > nothing; rm go.sh; mv other Other`)
			w.sh(`echo mine >> src/a; echo mine > mine`) // the user goes on
			done := tree(w.work)

			w.cutOff(after, lastUndo)
			_, failed := w.finish("undo")
			w.none(failed)
			w.sh(`rm mine`)
			w.same("undo", before)
			w.sh(`echo mine > mine`)

			w.cutOff(after, lastRedo)
			w.cutOff2(after)
			_, failed = w.finish("redo")
			w.none(failed)
			w.same("redo", done)
			w.undo(0, "")
			w.sh(`rm mine`)
			w.same("undo again", before)
		})
	}
}

// cutOff2 cuts off the finishing as well.
func (w *world) cutOff2(after int) {
	defer func() { recover() }()
	w.with(func(h *History, _ Scan) error {
		h.store = cutter{h.store, after / 2}
		h.Finish(w.look)
		return nil
	})
}

// What someone did after the crash is not overwritten.
func TestEditedAfterACutOffUndo(t *testing.T) {
	w := setup(t)
	w.sh(`echo a > a; echo b > b; echo c > c; echo d > d`)
	w.session(`echo A > a; echo B > b; echo C > c; echo D > d; echo E > e; mkdir f; echo F > f/f`)
	w.cutOff(2, lastUndo) // a and b are back
	w.sh(`echo mine > a; echo mine > c; echo mine > e; mkdir f; echo mine > f/mine`)
	n, failed := w.finish("undo")
	if n != 3 || len(failed) != 3 || failed["a"] == "" || failed["c"] == "" || failed["e"] == "" {
		t.Error(n, failed)
	}
	w.sh(`test "$(cat a b c d e f/*)" = "$(printf 'mine\nb\nmine\nd\nmine\nmine')"`)
	w.redo()
	w.sh(`test "$(cat a b c d e f/*)" = "$(printf 'mine\nB\nmine\nD\nmine\nF\nmine')"`)
}

func TestNotWhileAnAgentRuns(t *testing.T) {
	w := setup(t)
	w.session(`echo 1 > a`)
	f, alone, err := Busy(w.dir)
	if err != nil || !alone {
		t.Fatal(alone, err)
	}
	g, alone, err := Busy(w.dir)
	if err != nil || alone {
		t.Fatal(alone, err)
	}
	f.Close()
	if err := w.with(func(*History, Scan) error { return nil }); err != ErrRunning {
		t.Error(err)
	}
	g.Close()
	if err := w.with(func(*History, Scan) error { return nil }); err != nil {
		t.Error(err)
	}
}
