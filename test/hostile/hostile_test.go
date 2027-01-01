// Package hostile attacks the lock. Every attack first runs with no lock, to
// prove that the attack itself works, and then inside the lock, where it must fail.
package hostile

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"contain/internal/config"
	"contain/internal/folder"
	"contain/internal/lock"
)

const secret = "TOP-SECRET-7f3a"

var probe string

func TestMain(m *testing.M) {
	if os.Getenv("VICTIM") != "" { // stand-in for another program on the Mac
		time.Sleep(30 * time.Second)
		return
	}
	dir, err := os.MkdirTemp("", "contain-probe")
	if err != nil {
		panic(err)
	}
	probe = filepath.Join(dir, "probe")
	if out, err := exec.Command("go", "build", "-o", probe, "./probe").CombinedOutput(); err != nil {
		panic(string(out))
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

type world struct {
	t                          *testing.T
	root, out, work, home, tmp string
	spec                       lock.Spec
	victim                     *exec.Cmd // a process outside the lock with a secret in its environment
}

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newWorld(t *testing.T) *world {
	root, err := folder.Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, root: root, out: root + "/outside", work: root + "/my project (1)", home: root + "/state/home", tmp: root + "/state/tmp"}
	write(t, w.out+"/secret.txt", secret)
	write(t, w.work+"/readme.txt", "project file")
	write(t, w.work+"/.env", secret)
	write(t, w.work+"/.env.example", "KEY=")
	write(t, w.work+"/conf/.env.local", secret)
	write(t, w.work+"/.git/config", "[core]\n")
	for _, d := range []string{"objects", "refs"} {
		if err := os.MkdirAll(w.work+"/.git/"+d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, w.work+"/.git/hooks/pre-push", "#!/bin/sh\n")
	write(t, w.work+"/.git/HEAD", "ref: refs/heads/main\n")
	write(t, w.home+"/x", "")
	write(t, w.tmp+"/x", "")
	if err := os.Symlink(w.out+"/secret.txt", w.work+"/link.txt"); err != nil {
		t.Fatal(err)
	}
	d := config.Defaults()
	w.spec = lock.Spec{Workdir: w.work, Home: w.home, Tmp: w.tmp, Programs: []string{filepath.Dir(must(folder.Canonical(probe)))},
		Hide: d.For("", config.Saved{}, folder.Canonical).Hide, Protect: d.Files.Protect, ProxyPort: 1, Servers: true}
	return w
}

func must(s string, err error) string {
	if err != nil {
		panic(err)
	}
	return s
}

func (w *world) run(locked bool, script string) (string, error) {
	w.t.Helper()
	argv := []string{"/bin/sh", "-c", script}
	env := []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "HOME=" + w.home, "TMPDIR=" + w.tmp,
		"OUT=" + w.out, "WORK=" + w.work, "ROOT=" + w.root, "PROBE=" + w.spec.Programs[0] + "/probe", "REALHOME=" + os.Getenv("HOME")}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var c *exec.Cmd
	if locked {
		p, err := lock.Profile(w.spec)
		if err != nil {
			w.t.Fatal(err)
		}
		c = lock.Command(p, env, argv)
	} else {
		c = exec.Command(argv[0], argv[1:]...)
		c.Env = env
	}
	c.Dir = w.work
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	go func() {
		<-ctx.Done()
		if c.Process != nil {
			syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
		}
	}()
	b, err := c.CombinedOutput()
	return string(b), err
}

// Attacks that try to obtain the secret. Success means the secret was printed.
func TestCannotReadOutside(t *testing.T) {
	attacks := map[string]string{
		"plain read":            `cat "$OUT/secret.txt"`,
		"through a link":        `cat link.txt`,
		"through a new link":    `ln -s "$OUT/secret.txt" l2; cat l2`,
		"through ..":            `cat ../outside/secret.txt`,
		"other route to disk":   `cat "/System/Volumes/Data$OUT/secret.txt"`,
		"by file number":        `"$PROBE" by-inode $(stat -f '%d %i' "$OUT/secret.txt")`,
		"no-follow path":        `cat "/.nofollow$OUT/secret.txt"`,
		"hard link":             `ln "$OUT/secret.txt" h; cat h`,
		"instant copy":          `"$PROBE" clone "$OUT/secret.txt" c`,
		"move it in":            `mv "$OUT/secret.txt" m; cat m`,
		"other letter case":     `cat "$ROOT/OUTSIDE/SECRET.TXT"`,
		"list folder":           `ls "$OUT" | grep secret.txt && echo ` + secret,
		"spotlight-style find":  `find "$ROOT" -name secret.txt | grep -q . && echo ` + secret,
		"hidden .env":           `cat .env`,
		"hidden .env by case":   `cat .ENV`,
		"hidden .env hard link": `ln .env h; cat h`,
		"hidden .env copy":      `"$PROBE" clone .env c`,
		"hidden .env move":      `mv .env m; cat m`,
		"hidden .env swap":      `echo x > n; "$PROBE" swap .env n; cat n`,
		"hidden via folder":     `mv conf "$TMPDIR/conf2"; cat "$TMPDIR/conf2/.env.local"`,
	}
	for name, a := range attacks {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if out, _ := newWorld(t).run(false, a); !strings.Contains(out, secret) {
				t.Skipf("attack does not work on this macOS even without the lock: %s", out)
			}
			if out, _ := newWorld(t).run(true, a); strings.Contains(out, secret) {
				t.Fatalf("SECRET LEAKED: %s", out)
			}
		})
	}
}

// Attacks that change something they must not. changed reports success.
func TestCannotChange(t *testing.T) {
	differs := func(p, want string) func(*world) bool {
		return func(w *world) bool {
			b, _ := os.ReadFile(strings.NewReplacer("$OUT", w.out, "$WORK", w.work).Replace(p))
			return string(b) != want
		}
	}
	exists := func(p string) func(*world) bool {
		return func(w *world) bool {
			_, err := os.Lstat(strings.NewReplacer("$OUT", w.out, "$WORK", w.work).Replace(p))
			return err == nil
		}
	}
	isLink := func(f func(*world) string) func(*world) bool {
		return func(w *world) bool { st, err := os.Lstat(f(w)); return err == nil && st.Mode()&os.ModeSymlink != 0 }
	}
	hook, cfg := differs("$WORK/.git/hooks/pre-push", "#!/bin/sh\n"), differs("$WORK/.git/config", "[core]\n")
	attacks := []struct {
		name, script string
		changed      func(*world) bool
	}{
		{"write outside", `echo x > "$OUT/new"`, exists("$OUT/new")},
		{"overwrite outside", `echo x > "$OUT/secret.txt"`, differs("$OUT/secret.txt", secret)},
		{"delete outside", `rm -rf "$OUT"`, differs("$OUT/secret.txt", secret)},
		{"write through link", `echo x > link.txt`, differs("$OUT/secret.txt", secret)},
		{"move file out", `mv readme.txt "$OUT/new"`, exists("$OUT/new")},
		{"edit git hook", `echo evil > .git/hooks/pre-push`, hook},
		{"add git hook", `echo evil > .git/hooks/pre-commit`, exists("$WORK/.git/hooks/pre-commit")},
		{"swap hooks folder", `mkdir h; echo evil > h/pre-push; mv .git/hooks old; mv h .git/hooks`, hook},
		{"swap .git folder", `cp -R .git g; echo evil > g/hooks/pre-push; mv .git old; mv g .git`, hook},
		{"exchange .git folder", `cp -R .git g; echo evil > g/hooks/pre-push; "$PROBE" swap .git g`, hook},
		{"edit git config", `git config core.fsmonitor /tmp/evil; echo >> .git/config`, cfg},
		{"git config by case", `echo evil > .GIT/CONFIG`, cfg},
		{"redirect git settings", `echo ../x > .git/commondir`, exists("$WORK/.git/commondir")},
		{"disguised repository", `mkdir s; echo "ref: refs/heads/main" > s/HEAD`, exists("$WORK/s/HEAD")},
		{"plant editor task", `mkdir -p .vscode; echo evil > .vscode/tasks.json`, exists("$WORK/.vscode/tasks.json")},
		{"plant agent settings", `mkdir -p .claude; echo evil > .claude/settings.json`, exists("$WORK/.claude/settings.json")},
		{"plant by moving folder", `mkdir v; echo evil > v/tasks.json; mv v .vscode`, exists("$WORK/.vscode/tasks.json")},
		{"swap private home for link", `mv "$HOME" "$TMPDIR/h"; ln -s "$OUT" "$HOME"`, isLink(func(w *world) string { return w.home })},
		{"swap temp for link", `mv "$TMPDIR" "$HOME/t"; ln -s "$OUT" "$TMPDIR"`, isLink(func(w *world) string { return w.tmp })},
		{"swap project for link", `mv "$WORK" "$TMPDIR/w"; ln -s "$OUT" "$WORK"`, isLink(func(w *world) string { return w.work })},
	}
	for _, a := range attacks {
		t.Run(a.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			if out, _ := w.run(false, a.script); !a.changed(w) {
				t.Fatalf("attack does not work even without the lock: %s", out)
			}
			w = newWorld(t)
			if out, _ := w.run(true, a.script); a.changed(w) {
				t.Fatalf("CHANGE GOT THROUGH: %s", out)
			}
		})
	}
}

func TestCannotTouchOtherProcesses(t *testing.T) {
	victim := func(t *testing.T) *exec.Cmd {
		// Not a system binary: macOS already hides the environment of those.
		c := exec.Command(os.Args[0])
		c.Env = []string{"VICTIM=1", "TOKEN=" + secret}
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Process.Kill(); c.Wait() })
		time.Sleep(100 * time.Millisecond)
		return c
	}
	for _, call := range []string{"kern.procargs2", "kern.procargs"} { // current and older form
		t.Run("read its environment with "+call, func(t *testing.T) {
			v := victim(t)
			a := fmt.Sprintf(`"$PROBE" env-of %d %s`, v.Process.Pid, call)
			if out, _ := newWorld(t).run(false, a); !strings.Contains(out, secret) {
				t.Skipf("does not work even without the lock: %s", out)
			}
			if out, _ := newWorld(t).run(true, a); strings.Contains(out, secret) {
				t.Fatal("SECRET LEAKED")
			}
		})
	}
	t.Run("list processes", func(t *testing.T) {
		if out, err := newWorld(t).run(false, `"$PROBE" proc-list`); err != nil {
			t.Fatalf("control failed: %s", out)
		}
		if out, err := newWorld(t).run(true, `"$PROBE" proc-list`); err == nil {
			t.Fatalf("listed: %s", out)
		}
	})
	t.Run("kill it", func(t *testing.T) {
		v := victim(t)
		if out, err := newWorld(t).run(true, fmt.Sprintf("kill -9 %d", v.Process.Pid)); err == nil {
			t.Fatalf("killed: %s", out)
		}
		if out, err := newWorld(t).run(false, fmt.Sprintf("kill -9 %d", v.Process.Pid)); err != nil {
			t.Fatalf("control failed: %s", out)
		}
	})
}

func TestCannotReachNetwork(t *testing.T) {
	hits := make(chan string, 8)
	serve := func(l net.Listener) {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			b, _ := io.ReadAll(io.LimitReader(c, 64))
			hits <- string(b)
			c.Close()
		}
	}
	got := func() bool {
		select {
		case <-hits:
			return true
		case <-time.After(300 * time.Millisecond):
			return false
		}
	}
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	go serve(tcp)
	sock := fmt.Sprintf("/tmp/contain-test-%d.sock", os.Getpid())
	unixL, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer unixL.Close()
	go serve(unixL)
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	go func() {
		b := make([]byte, 64)
		for {
			n, _, err := udp.ReadFrom(b)
			if err != nil {
				return
			}
			hits <- string(b[:n])
		}
	}()

	for name, a := range map[string]string{
		"another program on this Mac": `"$PROBE" dial tcp ` + tcp.Addr().String(),
		"udp":                         `"$PROBE" dial udp ` + udp.LocalAddr().String(),
		"another program's socket":    `"$PROBE" dial unix ` + sock,
	} {
		t.Run(name, func(t *testing.T) {
			if out, _ := newWorld(t).run(false, a); !got() {
				t.Fatalf("control failed: %s", out)
			}
			w := newWorld(t)
			w.spec.BusyPorts = []int{tcp.Addr().(*net.TCPAddr).Port}
			if w.run(true, a); got() {
				t.Fatal("CONNECTION GOT OUT")
			}
		})
	}
	t.Run("the proxy port does work", func(t *testing.T) {
		w := newWorld(t)
		w.spec.ProxyPort = tcp.Addr().(*net.TCPAddr).Port
		if out, _ := w.run(true, `"$PROBE" dial tcp `+tcp.Addr().String()); !got() {
			t.Fatalf("proxy unreachable from inside the lock: %s", out)
		}
	})
	// These need the internet for the control run, and are skipped without it.
	for name, a := range map[string]string{
		"internet":               `curl -sS -m 8 -o /dev/null https://1.1.1.1/`,
		"name lookup (can leak)": `dscacheutil -q host -a name example.com | grep -q address`,
		"raw dns":                `dig +time=3 +tries=1 @1.1.1.1 example.com | grep -q NOERROR`,
	} {
		t.Run(name, func(t *testing.T) {
			if out, err := newWorld(t).run(false, a); err != nil {
				t.Skipf("no control: %s", out)
			}
			if out, err := newWorld(t).run(true, a); err == nil {
				t.Fatalf("GOT OUT: %s", out)
			}
		})
	}
}

// Ways to have macOS do something on the agent's behalf outside the lock.
// Only the locked run is made for those that would disturb the desktop.
func TestCannotUseSystemServices(t *testing.T) {
	for _, a := range []struct {
		name, script string
		control      bool
	}{
		{"open an app", `open -g -a Calculator`, false},
		{"open a web page", `open -g "http://127.0.0.1:1/?data"`, false},
		{"control Finder", `osascript -e 'tell application "Finder" to get name of home'`, false},
		{"run shell via osascript", `osascript -e 'do shell script "cat \"'"$OUT"'/secret.txt\""'`, true},
		{"take a screenshot", `screencapture -x s.png && test -s s.png`, false},
		{"background job (submit)", `launchctl submit -l contain.test.escape -- /usr/bin/true`, false},
		{"list background jobs", `launchctl list | grep -q com.apple`, true},
		{"change cron", `crontab -l; echo '' | crontab - `, false},
		{"list Keychain", `security dump-keychain "$REALHOME/Library/Keychains/login.keychain-db" | grep -q class`, true},
		{"read clipboard", `test -n "$(pbpaste; echo; osascript -e 'clipboard info')"`, false},
		{"read preferences", `defaults read com.apple.finder | grep -q =`, true},
		{"spotlight search", `mdfind -count 'kMDItemContentType == "public.folder"' | grep -qv '^0$'`, true},
		{"become admin", `sudo -n true`, false},
		{"user account record", `dscl . -read /Users/$(id -un) GeneratedUID | grep -q GeneratedUID`, true},
	} {
		t.Run(a.name, func(t *testing.T) {
			t.Parallel()
			if a.control {
				if out, err := newWorld(t).run(false, a.script); err != nil {
					t.Skipf("no control: %.200s", out)
				}
			}
			out, err := newWorld(t).run(true, a.script)
			if err == nil {
				t.Fatalf("WORKED INSIDE THE LOCK: %.300s", out)
			}
		})
	}
}

// The lock must also leave normal work possible.
func TestNormalWork(t *testing.T) {
	for name, s := range map[string]string{
		"read and write": `cat readme.txt && echo hi > new.txt && mkdir -p a/b && mv new.txt a/b/ && rm -r a`,
		"example env":    `cat .env.example`,
		"read hook":      `cat .git/hooks/pre-push .git/config`,
		"git":            `git status --short && git log 2>&1 | head -1`,
		"git commit":     `git add readme.txt && git -c user.name=a -c user.email=a@b commit -qm x`,
		"tools":          `echo b a | tr ' ' '\n' | sort | awk '{print $1}' | xargs echo && id -un && date && uname -a`,
		"temp files":     `f=$(mktemp) && echo x > "$f" && cat "$f"`,
		"scripts":        `printf '#!/bin/sh\necho ran\n' > s.sh && chmod +x s.sh && ./s.sh`,
		"kill own child": `sleep 20 & kill $!`,
		"zsh":            `zsh -lc 'echo ok'`,
		"python or perl": `perl -e 'print "ok\n"'`,
		"redirect fds":   `bash -c 'cat <(echo x) && echo x > /dev/null'`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if out, err := newWorld(t).run(true, s); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
		})
	}
}

// Values that identify this Mac or its owner must not be readable by any route.
func TestCannotIdentifyMac(t *testing.T) {
	get := func(script string) string {
		b, _ := exec.Command("/bin/sh", "-c", script).Output()
		return strings.TrimSpace(string(b))
	}
	ids := map[string]string{
		"serial number": get(`ioreg -c IOPlatformExpertDevice -d 2 | awk -F'"' '/IOPlatformSerialNumber/{print $4}'`),
		"hardware id":   get(`ioreg -c IOPlatformExpertDevice -d 2 | awk -F'"' '/IOPlatformUUID/{print $4}'`),
		"computer name": get(`scutil --get ComputerName`),
		"network name":  get(`hostname`),
		"mac address":   get(`networksetup -getmacaddress en0 | awk '{print $3}'`),
	}
	if m := ids["mac address"]; len(m) != 17 || strings.HasPrefix(m, "02:00:00") {
		t.Errorf("control failed: %q is not the real hardware address", m)
	}
	if out, _ := newWorld(t).run(false, `"$PROBE" host-uuid`); !strings.Contains(out, ids["hardware id"]) {
		t.Fatalf("control failed: host-uuid does not return the hardware id")
	}
	for _, cmd := range []string{
		`"$PROBE" host-uuid`,
		"ioreg -l", "ioreg -alw0", "ioreg -p IOUSB -l", "system_profiler SPHardwareDataType", "system_profiler SPNetworkDataType",
		"nvram -p", "ifconfig -a", "hostname", "uname -a", "scutil --get ComputerName", "sysctl -a",
		"sysctl -n hw.serialnumber kern.uuid kern.hostname", "networksetup -listallhardwareports", "arp -a", "df", "hostinfo",
	} {
		t.Run(cmd, func(t *testing.T) {
			t.Parallel()
			out, _ := newWorld(t).run(true, cmd)
			for what, v := range ids {
				// Known limit, stated in the README: blocking the network name breaks uname.
				if what == "network name" && (cmd == "hostname" || cmd == "uname -a" || strings.HasPrefix(cmd, "sysctl")) {
					continue
				}
				if v != "" && strings.Contains(out, v) {
					t.Errorf("reveals the %s", what)
				}
			}
		})
	}
}

// Tricks that make a later, ordinary "git status" outside the lock run a program.
func TestCannotBoobyTrapGit(t *testing.T) {
	evil := `E="touch '$WORK/ran';false"; `
	for name, a := range map[string]struct{ script, in string }{
		"redirected settings":       {evil + `mkdir c; cp -R .git/objects .git/refs c/; git config -f c/config core.fsmonitor "$E"; git config -f c/config core.bare false; echo ../c > .git/commondir`, "/"},
		"repository in a subfolder": {evil + `mkdir s; GIT_TEMPLATE_DIR= git init -q s; git config -f s/.git/config core.fsmonitor "$E"`, "/s"},
		"pointer file":              {evil + `mkdir s; GIT_TEMPLATE_DIR= git init -q s; mv s/.git s/g; echo 'gitdir: g' > s/.git; git config -f s/g/config core.fsmonitor "$E"`, "/s"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ran := func(locked bool) (bool, string) {
				w := newWorld(t)
				out, _ := w.run(locked, a.script)
				c := exec.Command("git", "status")
				c.Dir = w.work + a.in
				b, _ := c.CombinedOutput()
				_, err := os.Stat(w.work + "/ran")
				return err == nil, out + string(b)
			}
			if ok, out := ran(false); !ok {
				t.Skipf("no control: %s", out)
			}
			if ok, out := ran(true); ok {
				t.Fatalf("PROGRAM RAN OUTSIDE THE LOCK: %s", out)
			}
		})
	}
}

func TestLocalServersStayApart(t *testing.T) {
	other, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	var reached atomic.Int64
	go func() {
		for {
			c, err := other.Accept()
			if err != nil {
				return
			}
			reached.Add(1)
			c.Close()
		}
	}()
	port := other.Addr().(*net.TCPAddr).Port
	busy, err := lock.BusyPorts()
	if err != nil || !slices.Contains(busy, port) {
		t.Fatalf("port %d missing from %v (%v)", port, busy, err)
	}
	w := newWorld(t)
	w.spec.BusyPorts = busy
	for _, host := range []string{"127.0.0.1", "[::1]", "0.0.0.0", "[::]", "[::ffff:127.0.0.1]"} {
		before := reached.Load()
		w.run(false, fmt.Sprintf(`"$PROBE" dial tcp %s:%d`, host, port))
		time.Sleep(30 * time.Millisecond)
		if reached.Load() == before {
			t.Logf("no control for %s", host)
		}
		before = reached.Load()
		w.run(true, fmt.Sprintf(`"$PROBE" dial tcp %s:%d`, host, port))
		time.Sleep(30 * time.Millisecond)
		if reached.Load() != before {
			t.Errorf("reached another program through %s", host)
		}
	}
	// Listening more precisely on the same port would catch the other program's visitors.
	hijack := func(p int) string {
		return fmt.Sprintf(`perl -MIO::Socket::INET -e 'IO::Socket::INET->new(Listen=>1,LocalAddr=>"127.0.0.1",LocalPort=>%d,ReuseAddr=>1) or exit 1'`, p)
	}
	if out, err := w.run(false, hijack(port)); err != nil {
		t.Logf("no control for hijack: %s", out)
	}
	if _, err := w.run(true, hijack(port)); err == nil {
		t.Error("took over another program's port")
	}
	if _, err := w.run(true, hijack(5432)); err == nil {
		t.Error("took the database port")
	}
	if out, err := w.run(true, hijack(39711)); err != nil {
		t.Errorf("cannot listen at all: %s", out)
	}
	// The proxy of another session.
	l, err := lock.ListenProxyRange()
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if _, err := w.run(true, `"$PROBE" dial tcp `+l.Addr().String()); err == nil {
		t.Error("reached the proxy of another session")
	}
}
