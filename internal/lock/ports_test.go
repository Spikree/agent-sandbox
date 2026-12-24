package lock

import (
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Ports of other programs, on each kind of address.
func TestBusyPortsSeesOtherPrograms(t *testing.T) {
	want := map[int]string{39851: "-l 127.0.0.1 39851", 39852: "-l 39852", 39853: "-6 -l ::1 39853", 39854: "-6 -l 39854"}
	for _, a := range want {
		c := exec.Command("/usr/bin/nc", strings.Fields(a)...)
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { c.Process.Kill(); c.Wait() }()
	}
	time.Sleep(200 * time.Millisecond)
	start := time.Now()
	got, err := BusyPorts()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("took %v, %d ports in use", time.Since(start), len(got))
	for p, a := range want {
		if !slices.Contains(got, p) {
			t.Errorf("missed %s (nc %s)", strconv.Itoa(p), a)
		}
	}
	if len(got) > 5000 {
		t.Errorf("%d ports in use is not believable", len(got))
	}
}
