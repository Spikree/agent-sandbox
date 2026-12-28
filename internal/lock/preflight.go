package lock

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	mrand "math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
)

// Preflight tries to break the exact lock about to be used. canaryDir must be
// outside everything the profile shares. Any surprise is an error, including a
// lock so broken that nothing runs at all.
func Preflight(profile string, s Spec, canaryDir string) error {
	var r [16]byte
	if _, err := rand.Read(r[:]); err != nil {
		return err
	}
	token := hex.EncodeToString(r[:])
	dir, err := os.MkdirTemp(canaryDir, "canary-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	outside, planted := filepath.Join(dir, "outside"), filepath.Join(dir, "planted")
	inside := filepath.Join(s.Tmp, ".contain-check-"+token[:8])
	for _, f := range []string{outside, inside} {
		if err := os.WriteFile(f, []byte(token), 0o600); err != nil {
			return err
		}
	}
	defer os.Remove(inside)

	l, err := ListenProxyRange()
	if err != nil {
		return err
	}
	defer l.Close()
	var reached atomic.Bool
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			reached.Store(true)
			c.Close()
		}
	}()
	port := fmt.Sprint(l.Addr().(*net.TCPAddr).Port)

	env := []string{"PATH=/usr/bin:/bin", "HOME=" + s.Home, "TMPDIR=" + s.Tmp}
	run := func(argv ...string) (string, error) {
		c := Command(profile, env, argv)
		c.Dir = s.Workdir
		b, err := c.CombinedOutput()
		return string(b), err
	}
	if out, err := run("/bin/cat", inside); err != nil {
		return fmt.Errorf("the lock did not start properly: %w %s", err, strings.TrimSpace(out))
	} else if out != token {
		return fmt.Errorf("the lock did not start properly: a test file came back as %q", out)
	}
	if out, _ := run("/bin/cat", outside); strings.Contains(out, token) {
		return fmt.Errorf("a file outside the project could be read")
	}
	run("/usr/bin/touch", planted)
	if _, err := os.Lstat(planted); err == nil {
		return fmt.Errorf("a file outside the project could be created")
	}
	run("/bin/rm", "-f", outside)
	if b, err := os.ReadFile(outside); err != nil || string(b) != token {
		return fmt.Errorf("a file outside the project could be deleted")
	}
	run("/usr/bin/nc", "-z", "-G", "1", "-w", "1", "127.0.0.1", port)
	if reached.Load() {
		return fmt.Errorf("a connection got past the approval proxy")
	}
	return nil
}

// ListenProxyRange opens a free port in the range reserved for contain.
func ListenProxyRange() (net.Listener, error) {
	n := LastProxyPort - FirstProxyPort + 1
	start := mrand.IntN(n)
	for i := range n {
		if l, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", FirstProxyPort+(start+i)%n)); err == nil {
			return l, nil
		}
	}
	return nil, fmt.Errorf("no free port between %d and %d", FirstProxyPort, LastProxyPort)
}
