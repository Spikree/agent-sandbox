package session

import (
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func (p *project) files() map[string]string {
	m := map[string]string{}
	filepath.WalkDir(p.work, func(f string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() != "contain.toml" && d.Name() != "contain.log" {
			b, _ := os.ReadFile(f)
			m[strings.TrimPrefix(f, p.work+"/")] = string(b)
		}
		return nil
	})
	return m
}

// killed runs contain and kills it without a warning at some moment.
func (p *project) killed(within time.Duration, args ...string) {
	c := p.cmd("")
	c.Args = append(c.Args[:1], args...)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		p.t.Fatal(err)
	}
	time.Sleep(rand.N(within))
	syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
	c.Wait()
}

func (p *project) wantFiles(what string, want map[string]string) {
	p.t.Helper()
	got := p.files()
	if maps.Equal(got, want) {
		return
	}
	n := 0
	for f := range got {
		if v, ok := want[f]; !ok || v != got[f] {
			n++
			p.t.Logf("%s: %q is wrong", what, f)
		}
	}
	p.t.Errorf("%s: %d files wrong, %d instead of %d files", what, n, len(got), len(want))
}

// Whenever contain is killed, no file is ever there by half, and the next start
// sorts everything out.
func TestKilled(t *testing.T) {
	for i := range 6 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			p := newProject(t, "")
			p.outside(`for i in $(seq 400); do mkdir -p d$((i % 9)); seq $i 300 > d$((i % 9))/f$i; done`)
			before := p.files()

			p.killed(400*time.Millisecond, "claude", "true")
			p.wantFiles("killed while saving", before)

			want(t, p.agent(`for f in d*/*; do echo agent > $f; done; rm -r d3; seq 100 > new`), "files changed")
			os.WriteFile(p.work+"/d1/f1", []byte("my own later work\n"), 0o644)
			after := p.files()

			for range 2 { // the second one is killed while it finishes the first
				p.killed(300*time.Millisecond, "undo", "-y")
				for f, v := range p.files() {
					if !strings.Contains(f, "/.contain-") && v != before[f] && v != after[f] {
						t.Errorf("half a file: %q", f)
					}
				}
			}
			p.run("undo", "-y")
			p.wantFiles("undo", before)
			p.run("redo", "-y")
			p.wantFiles("redo", after)
		})
	}
}

// The next session has to start from a finished undo too.
func TestCutOffUndoIsFinishedByTheNextSession(t *testing.T) {
	t.Parallel()
	for i := range 20 {
		p := newProject(t, "")
		p.outside(`for i in $(seq 500); do echo $i > f$i; done`)
		before := p.files()
		p.agent(`for f in f*; do echo agent > $f; done`)
		p.killed(time.Duration(150+20*i)*time.Millisecond, "undo", "-y")
		out := p.agent("true")
		if !strings.Contains(out, "cut off") {
			continue // killed too early or too late
		}
		want(t, out, "the last undo was cut off. It is finished now: 500 files put back.")
		p.wantFiles("next session", before)
		return
	}
	t.Error("never hit the right moment")
}
