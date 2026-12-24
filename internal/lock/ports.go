package lock

import (
	"errors"
	"net"
	"os/exec"
	"slices"
	"strconv"
	"strings"
)

// BusyPorts lists the TCP ports that programs on this Mac are listening on.
//
// It joins two sources. lsof asks each of the user's programs. netstat also
// knows ports held by macOS services, but depending on who started it, it leaves
// out other programs' ports without saying so; it is therefore only an extra.
// Known macOS service ports are closed through SensitivePorts in any case.
func BusyPorts() ([]int, error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	defer l.Close()
	own := l.Addr().(*net.TCPAddr).Port

	// lsof reports trouble with single programs through its exit code, so the
	// proof that it works is that it, a separate program, finds our port.
	b, _ := exec.Command("/usr/sbin/lsof", "-nP", "-iTCP", "-sTCP:LISTEN", "-Fn").Output()
	ports, err := parseLsof(string(b))
	if err != nil {
		return nil, err
	}
	if !slices.Contains(ports, own) {
		return nil, errors.New("macOS did not give a usable list of the ports in use")
	}
	b, _ = exec.Command("/usr/sbin/netstat", "-an", "-p", "tcp").Output()
	ports = append(ports, parseNetstat(string(b))...)
	slices.Sort(ports)
	ports = slices.Compact(ports)
	return slices.DeleteFunc(ports, func(p int) bool { return p == own }), nil
}

func parseLsof(s string) ([]int, error) {
	var out []int
	for _, l := range strings.Split(s, "\n") {
		if !strings.HasPrefix(l, "n") { // p and f lines name the program and file
			continue
		}
		n, err := strconv.Atoi(l[strings.LastIndex(l, ":")+1:])
		if err != nil || n < 1 || n > 65535 {
			return nil, errors.New("could not understand the list of ports in use: " + strconv.Quote(l))
		}
		out = append(out, n)
	}
	return out, nil
}

func parseNetstat(s string) []int {
	var out []int
	for _, l := range strings.Split(s, "\n") {
		f := strings.Fields(l)
		if len(f) < 6 || !strings.HasPrefix(f[0], "tcp") || f[5] != "LISTEN" {
			continue
		}
		if n, err := strconv.Atoi(f[3][strings.LastIndex(f[3], ".")+1:]); err == nil && n > 0 && n < 65536 {
			out = append(out, n)
		}
	}
	return out
}
