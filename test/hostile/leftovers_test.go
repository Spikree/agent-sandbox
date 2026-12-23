package hostile

import (
	"os/exec"
	"strconv"
	"testing"
	"time"

	"contain/internal/lock"
)

// Agents that detach themselves must still be found and stopped, and nothing else may be.
func TestStopsDetachedProcesses(t *testing.T) {
	other, w := newWorld(t), newWorld(t)
	other.spec.Marker, w.spec.Marker = "other", "mine"
	detach := `perl -MPOSIX -e 'for (1..5) { if (!fork) { setsid(); if (!fork) { %ENV=(); $0="x"; close STDOUT; close STDERR; sleep 60; } exit } } ' </dev/null`
	for _, x := range []*world{other, w} {
		if out, err := x.run(true, detach); err != nil {
			t.Fatal(out)
		}
	}
	plain := exec.Command("/bin/sleep", "60")
	plain.Start()
	defer func() { plain.Process.Kill(); plain.Wait() }()
	time.Sleep(100 * time.Millisecond)
	count := func(m string) int {
		p, err := lock.Members(m)
		if err != nil {
			t.Fatal(err)
		}
		return len(p)
	}
	if count("mine") != 5 || count("other") != 5 {
		t.Fatalf("found %d and %d, want 5 and 5", count("mine"), count("other"))
	}
	start := time.Now()
	if err := lock.KillAll("mine"); err != nil {
		t.Fatal(err)
	}
	t.Logf("stopped in %v", time.Since(start))
	if count("mine") != 0 || count("other") != 5 {
		t.Fatalf("left %d, other lock has %d", count("mine"), count("other"))
	}
	if out, _ := exec.Command("ps", "-p", strconv.Itoa(plain.Process.Pid), "-o", "stat=").Output(); len(out) == 0 {
		t.Fatal("stopped a process outside the lock")
	}
	lock.KillAll("other")
	// Something that keeps multiplying.
	c := lock.Command(must(lock.Profile(w.spec)), []string{"PATH=/usr/bin:/bin"}, []string{"/usr/bin/perl", "-e", `$SIG{TERM}='IGNORE'; my $n=0; while ($n++<300) { if (fork) { exit if $n>1 } select undef,undef,undef,0.002 } sleep 60`})
	c.Dir = w.work
	c.Start()
	go c.Wait()
	time.Sleep(100 * time.Millisecond)
	if err := lock.KillAll("mine"); err != nil || count("mine") != 0 {
		t.Fatal(err, count("mine"))
	}
}
