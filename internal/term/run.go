package term

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/creack/pty"
	xterm "golang.org/x/term"
)

// Open creates the agent's terminal if contain itself runs in one. The agent
// never gets the user's real terminal: a program holding that can type commands
// into the shell that runs after it.
func Open() (master, slave *os.File, err error) {
	if !xterm.IsTerminal(int(os.Stdin.Fd())) || !xterm.IsTerminal(int(os.Stdout.Fd())) {
		return nil, nil, nil
	}
	return pty.Open()
}

// Run starts c, connects it to the user, waits, and returns its exit code.
func Run(c *exec.Cmd, master, slave *os.File) (int, error) {
	if master == nil {
		return runPlain(c)
	}
	defer master.Close()
	pty.InheritSize(os.Stdin, master)
	c.Stdin, c.Stdout, c.Stderr = slave, slave, slave
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	old, err := xterm.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		return 1, err
	}
	restore := func() {
		xterm.Restore(int(os.Stdin.Fd()), old)
		// Leave the alternate screen, mouse, paste, focus and keyboard modes.
		os.Stdout.WriteString("\x1b[?1049l\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?2004l\x1b[?1004l\x1b[<u\x1b[>4m\x1b[?25h\x1b[0m")
	}
	defer restore()
	sig := make(chan os.Signal, 4)
	signal.Notify(sig, syscall.SIGWINCH, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sig)
	if err := c.Start(); err != nil {
		return 1, err
	}
	slave.Close()
	go func() {
		for s := range sig {
			if s == syscall.SIGWINCH {
				pty.InheritSize(os.Stdin, master)
			} else {
				killAll(c)
			}
		}
	}()
	go func() {
		b := make([]byte, 32<<10)
		for {
			n, err := os.Stdin.Read(b)
			// Ctrl-Z would freeze the agent with no shell there to resume it.
			in := bytes.ReplaceAll(bytes.ReplaceAll(b[:n], []byte{0x1a}, nil), []byte("\x1b[122;5u"), nil)
			if _, werr := master.Write(in); err != nil || werr != nil {
				return
			}
		}
	}()
	drained := make(chan struct{})
	go func() { io.Copy(&Filter{W: os.Stdout}, master); close(drained) }()
	err = c.Wait()
	killAll(c)
	select {
	case <-drained:
	case <-time.After(500 * time.Millisecond):
	}
	return exitCode(err)
}

func runPlain(c *exec.Cmd) (int, error) {
	if xterm.IsTerminal(int(os.Stdin.Fd())) {
		c.Stdin = nil // only a pipe or file is passed on, never the real terminal
	} else {
		c.Stdin = os.Stdin
	}
	c.Stdout, c.Stderr = guard(os.Stdout), guard(os.Stderr)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	c.WaitDelay = time.Second
	if err := c.Start(); err != nil {
		return 1, err
	}
	sig := make(chan os.Signal, 4)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sig)
	go func() {
		for s := range sig {
			syscall.Kill(-c.Process.Pid, s.(syscall.Signal))
		}
	}()
	err := c.Wait()
	killAll(c)
	return exitCode(err)
}

// writer hides the *os.File, so the agent gets a pipe and not the file itself.
type writer struct{ io.Writer }

func guard(f *os.File) io.Writer {
	if xterm.IsTerminal(int(f.Fd())) {
		return &Filter{W: f}
	}
	return writer{f}
}

func killAll(c *exec.Cmd) { syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }

func exitCode(err error) (int, error) {
	var e *exec.ExitError
	if errors.As(err, &e) {
		if ws, ok := e.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal()), nil
		}
		return e.ExitCode(), nil
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		return 0, nil
	}
	if err != nil {
		return 1, err
	}
	return 0, nil
}
