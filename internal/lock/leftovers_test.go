package lock

import (
	"os/exec"
	"sync"
	"testing"
	"time"
)

// Another program that goes into its own lock just now, such as the agent of
// another project or a browser, must never be taken for one of ours: it would
// be killed.
func TestMembersLeavesOtherLocksAlone(t *testing.T) {
	const profile = `(version 1)(allow default)(deny mach-lookup (global-name-prefix "contain.marker."))(allow mach-lookup (global-name "contain.marker.theirs"))`
	stop := time.Now().Add(4 * time.Second)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for time.Now().Before(stop) {
				if b, err := exec.Command(sandboxExec, "-p", profile, "/usr/bin/true").CombinedOutput(); err != nil {
					t.Errorf("%v %s", err, b)
					return
				}
			}
		})
	}
	looks, wrong := 0, 0
	for ; time.Now().Before(stop); looks++ {
		pids, err := Members("ours")
		if err != nil {
			t.Fatal(err)
		}
		wrong += len(pids)
	}
	wg.Wait()
	if wrong > 0 {
		t.Errorf("%d times in %d looks a process of another lock was taken for ours", wrong, looks)
	}

	c := exec.Command(sandboxExec, "-p", profile, "/bin/sleep", "20")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer c.Wait()
	defer c.Process.Kill()
	time.Sleep(300 * time.Millisecond)
	if pids, _ := Members("theirs"); len(pids) != 1 || pids[0] != c.Process.Pid {
		t.Errorf("the process in this lock was not found: %v", pids)
	}
}
