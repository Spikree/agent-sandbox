package lock

/*
#include <stdlib.h>
#include <sys/types.h>

// Part of libSystem, and used by Apple's own services, but not in the public headers.
extern int sandbox_check(pid_t pid, const char *operation, int type, ...);
extern const int SANDBOX_CHECK_NO_REPORT;

static int may_look_up(pid_t pid, const char *service) {
	return sandbox_check(pid, "mach-lookup", 2 | SANDBOX_CHECK_NO_REPORT, service) == 0;
}
*/
import "C"

import (
	"fmt"
	"os"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Each lock allows one made-up service name that no other lock allows. Asking
// macOS whether a process may use it shows if the process is inside this lock,
// no matter how it was started, renamed or detached.
func markerName(marker string) string { return "contain.marker." + marker }

// Members lists the processes inside the lock with this marker.
func Members(marker string) ([]int, error) {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Getuid())
	if err != nil {
		return nil, err
	}
	mine, other := C.CString(markerName(marker)), C.CString(markerName("none"))
	defer C.free(unsafe.Pointer(mine))
	defer C.free(unsafe.Pointer(other))
	var out []int
	for _, p := range procs {
		pid := C.pid_t(p.Proc.P_pid)
		// Programs without any lock may use both. Ask about the other one first: a
		// program that goes into some other lock between the two questions would
		// answer yes and then no, and be taken for one of ours.
		if pid > 1 && p.Proc.P_stat != 5 /* zombie */ && C.may_look_up(pid, other) == 0 && C.may_look_up(pid, mine) != 0 {
			out = append(out, int(pid))
		}
	}
	return out, nil
}

// KillAll stops every process inside the lock. Freezing them first keeps them
// from starting replacements faster than they are stopped.
func KillAll(marker string) error {
	deadline := time.Now().Add(3 * time.Second)
	for quiet := 0; quiet < 2; {
		pids, err := Members(marker)
		if err != nil {
			return err
		}
		if len(pids) == 0 {
			quiet++
			time.Sleep(5 * time.Millisecond)
			continue
		}
		quiet = 0
		if time.Now().After(deadline) {
			return fmt.Errorf("%d agent processes could not be stopped", len(pids))
		}
		for _, p := range pids {
			syscall.Kill(p, syscall.SIGSTOP)
		}
		for _, p := range pids {
			syscall.Kill(p, syscall.SIGKILL)
		}
		time.Sleep(2 * time.Millisecond)
	}
	return nil
}
