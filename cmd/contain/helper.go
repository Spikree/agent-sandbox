package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/sys/unix"

	"contain/internal/ask"
	"contain/internal/lock"
	"contain/internal/push"
)

// helper answers the small tools in the agent's home. It treats every request
// as hostile and only ever speaks about processes inside this lock.
type helper struct {
	ctx     context.Context
	marker  string
	mu      sync.Mutex // one question at a time
	refused int

	git         http.Handler // nil if git_push is off
	brewMode    string
	brewRefused int
	note        func(what string, ok bool, why string) error
}

func (h *helper) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	fail := func(code int, s string) { http.Error(w, s, code) }
	if strings.HasPrefix(r.URL.Path, push.Prefix) {
		if h.git == nil {
			fail(403, "git_push is switched off")
			return
		}
		h.git.ServeHTTP(w, r)
		return
	}
	switch r.URL.Path {
	case "/brew":
		h.brew(w, r)
	case "/ps":
		pids, err := lock.Members(h.marker)
		if err != nil {
			fail(500, "could not list processes")
			return
		}
		fmt.Fprintln(w, "  PID  PPID COMMAND")
		for _, p := range pids {
			k, err := unix.SysctlKinfoProc("kern.proc.pid", p)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "%5d %5d %s\n", p, k.Eproc.Ppid, command(p))
		}
	case "/port":
		n, err := strconv.Atoi(r.URL.Query().Get("n"))
		if err != nil || n < 1 || n > 65535 {
			fail(400, "not a port")
			return
		}
		for _, p := range h.listeners(n) {
			fmt.Fprintln(w, p)
		}
	case "/open":
		// The page must come from a server inside the lock.
		u, err := url.Parse(r.URL.Query().Get("url"))
		if err != nil || u.Scheme != "http" || u.User != nil || !slices.Contains([]string{"localhost", "127.0.0.1"}, u.Hostname()) {
			fail(403, "only http://localhost pages can be opened")
			return
		}
		port := 80
		if u.Port() != "" {
			port, _ = strconv.Atoi(u.Port())
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		if len(h.listeners(port)) == 0 {
			fail(403, "nothing you started is listening on that port")
			return
		}
		if h.refused >= 2 || !ask.Open(h.ctx, "Claude Code", u.String()) {
			h.refused++
			fail(403, "the user did not want to open it")
			return
		}
		h.refused = 0
		exec.Command("/usr/bin/open", u.String()).Run()
		fmt.Fprintln(w, "opened")
	default:
		fail(404, "unknown request")
	}
}

func (h *helper) listeners(port int) []int {
	members, err := lock.Members(h.marker)
	if err != nil {
		return nil
	}
	b, _ := exec.Command("/usr/sbin/lsof", "-nP", "-t", "-a", "-u", strconv.Itoa(unix.Getuid()), fmt.Sprintf("-iTCP:%d", port), "-sTCP:LISTEN").Output()
	var out []int
	for _, f := range strings.Fields(string(b)) {
		if p, err := strconv.Atoi(f); err == nil && slices.Contains(members, p) {
			out = append(out, p)
		}
	}
	return out
}

// command returns a process's arguments, without its environment.
func command(pid int) string {
	b, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil || len(b) < 4 {
		return "?"
	}
	argc := int(b[0]) | int(b[1])<<8 | int(b[2])<<16
	b = b[4:]
	i := bytes.IndexByte(b, 0)
	if i < 0 {
		return "?"
	}
	b = bytes.TrimLeft(b[i:], "\x00")
	args := bytes.SplitN(b, []byte{0}, argc+1)
	if len(args) > argc {
		args = args[:argc]
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, string(bytes.Join(args, []byte(" "))))
}
