// Package lock builds and starts the operating system lock around an agent.
//
// The profile starts from "deny everything" and adds back what a program needs.
// macOS applies it to the agent and to every process it starts, and a process
// cannot remove it. Nothing here depends on the agent's cooperation.
package lock

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// TempSuffix matches what Claude Code adds to the name of a temporary file.
const TempSuffix = `\.tmp\.[0-9]+\.[0-9a-f]+`

const sandboxExec = "/usr/bin/sandbox-exec"

type Spec struct {
	Workdir    string   // the project: read and write
	Home       string   // the agent's private home: read and write
	Tmp        string   // the agent's private temp folder: read and write
	Programs   []string // where the agent's program lives: read and run
	ReadOnly   []string // extra folders the user shared: read
	Hide       []string // patterns inside the writable folders that cannot be read
	Show       []string // exceptions to Hide
	Protect    []string // patterns inside Workdir that cannot be changed
	ProxyPort  int      // the only network destination
	LocalPorts []int    // ports of other programs on this Mac that the user opened
	Servers    bool     // the agent may run servers on this Mac and connect to them
	BusyPorts  []int    // ports other programs were using when the session started
	TTY        string   // the agent's own terminal, if it has one
	Marker     string   // identifies processes in this lock, see Members
	Sockets    []string // the user's Docker, if they opened it to the agent
	Shared     []string // folders shared with other programs: read and write
	Writable   []string // single files that may be changed although Protect covers them
	Names      Names    // other names of the files that Hide and Protect cover
}

// Programs and libraries that come with macOS or Homebrew. Deliberately not
// all of /System (it contains a second route to every user file) and not all
// of Homebrew (its var folder holds databases, its etc folder holds passwords).
var systemRead = []string{
	"/bin", "/sbin", "/usr/bin", "/usr/sbin", "/usr/lib", "/usr/libexec", "/usr/share",
	"/System/Library", "/System/Cryptexes", "/System/iOSSupport", "/System/Volumes/Preboot/Cryptexes",
	"/Library/Apple", "/Library/Frameworks", "/Library/Developer/CommandLineTools",
	"/private/var/db/dyld", "/private/var/db/timezone",
	"/opt/homebrew/bin", "/opt/homebrew/sbin", "/opt/homebrew/lib", "/opt/homebrew/libexec",
	"/opt/homebrew/opt", "/opt/homebrew/Cellar", "/opt/homebrew/Frameworks",
	"/opt/homebrew/include", "/opt/homebrew/share", "/opt/homebrew/Library",
	"/opt/homebrew/etc/ca-certificates", "/opt/homebrew/etc/openssl@3",
	"/usr/local/bin", "/usr/local/lib", "/usr/local/libexec", "/usr/local/opt", "/usr/local/Cellar",
	"/usr/local/Frameworks", "/usr/local/include", "/usr/local/share", "/usr/local/go",
}

var systemFiles = []string{
	"/private/etc/hosts", // makes the name "localhost" work without real name lookups
	"/private/etc/ssl/cert.pem", "/private/etc/ssl/openssl.cnf", "/private/etc/localtime",
	"/private/etc/paths", "/private/etc/profile", "/private/etc/bashrc",
	"/private/etc/zshenv", "/private/etc/zprofile", "/private/etc/zshrc",
	"/private/etc/passwd", "/private/etc/group", "/private/etc/shells",
	"/private/etc/protocols", "/private/etc/services",
	"/private/var/db/xcode_select_link", "/private/var/select/sh", "/private/var/select/developer_dir",
}

// Facts about the machine that programs need. Reading other processes'
// arguments and environment (kern.procargs2) is not on the list.
// Neither are hw.uuid and hw.serialnumber, which identify this Mac.
var sysctls = []string{
	"hw.activecpu", "hw.busfrequency_compat", "hw.byteorder", "hw.cacheconfig", "hw.cachelinesize",
	"hw.cachelinesize_compat", "hw.cpufamily", "hw.cpufrequency", "hw.cpufrequency_compat", "hw.cpusubfamily",
	"hw.cpusubtype", "hw.cputype", "hw.cpu64bit_capable", "hw.l1dcachesize", "hw.l1dcachesize_compat",
	"hw.l1icachesize", "hw.l1icachesize_compat", "hw.l2cachesize", "hw.l2cachesize_compat", "hw.l3cachesize_compat",
	"hw.logicalcpu", "hw.logicalcpu_max", "hw.machine", "hw.memsize", "hw.model", "hw.ncpu", "hw.nperflevels",
	"hw.packages", "hw.pagesize", "hw.pagesize32", "hw.pagesize_compat", "hw.physicalcpu", "hw.physicalcpu_max",
	"hw.physmem", "hw.tbfrequency", "hw.tbfrequency_compat", "hw.usermem", "hw.vectorunit",
	"kern.argmax", "kern.bootargs", "kern.hostname", "kern.iossupportversion", "kern.maxfilesperproc",
	"kern.maxproc", "kern.maxprocperuid", "kern.ngroups", "kern.osproductversion", "kern.osproductversioncompat",
	"kern.osrelease", "kern.ostype", "kern.osvariant_status", "kern.osversion", "kern.secure_kernel",
	"kern.tcsm_available", "kern.tcsm_enable", "kern.usrstack64", "kern.version", "kern.willshutdown",
	"machdep.ptrauth_enabled", "security.mac.lockdown_mode_state", "sysctl.proc_cputype", "sysctl.proc_translated",
	"vm.loadavg", "vm.pagesize", "vm.swapusage",
}

// Contain's own proxies listen in this range, so that one session can always be
// kept away from the proxy, and the approved sites, of another.
const FirstProxyPort, LastProxyPort = 18900, 18999

// SensitivePorts stay closed even when nothing listens there yet: remote login,
// name lookup, file and screen sharing, Docker, proxies, browser control and
// databases. local_ports opens them one by one.
var SensitivePorts = []int{22, 53, 88, 445, 548, 631, 1080, 1433, 2375, 2376, 3128, 3306, 5353, 5432, 5900, 6379, 7890, 8118, 9050, 9200, 9222, 27017}

func q(s string) string { return `"` + s + `"` } // inputs are validated in check()

func check(s Spec) error {
	paths := append([]string{s.Workdir, s.Home, s.Tmp}, s.Programs...)
	paths = slices.Concat(paths, s.ReadOnly, s.Shared, s.Writable, s.Sockets, s.Names.Protected, s.Names.Hidden)
	if s.TTY != "" {
		paths = append(paths, s.TTY)
	}
	for _, p := range paths {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p || p == "/" {
			return fmt.Errorf("lock: %q is not a clean absolute path", p)
		}
		for _, r := range p {
			if r < 0x20 || r == 0x7f || r == '"' || r == '\\' {
				return fmt.Errorf("lock: unsupported character in %q", p)
			}
		}
	}
	if len(s.Programs) == 0 {
		return fmt.Errorf("lock: no program given")
	}
	if strings.Trim(s.Marker, "0123456789abcdefghijklmnopqrstuvwxyz") != "" {
		return fmt.Errorf("lock: bad marker %q", s.Marker)
	}
	if s.ProxyPort < 1 || s.ProxyPort > 65535 {
		return fmt.Errorf("lock: bad proxy port %d", s.ProxyPort)
	}
	return nil
}

func ancestors(p string) []string {
	var out []string
	for d := filepath.Dir(p); d != "/"; d = filepath.Dir(d) {
		out = append(out, d)
	}
	return out
}

// Profile returns the Seatbelt rules. Among rules that name a path, the last
// match wins, so the "hide" and "protect" denials come after the allowances.
// A rule that names no path only sets the default and overrides nothing.
func Profile(s Spec) (string, error) {
	if err := check(s); err != nil {
		return "", err
	}
	var b strings.Builder
	w := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	list := func(kind string, items []string) string {
		var o []string
		for _, i := range items {
			o = append(o, "("+kind+" "+q(i)+")")
		}
		return strings.Join(o, "\n  ")
	}
	writable := []string{s.Workdir, s.Home, s.Tmp}

	w("(version 1)\n(deny default)")

	w("\n;; Processes: start children, and control only processes inside this lock.")
	w("(allow process-fork)")
	w("(allow signal (target same-sandbox))")
	// "deny default" does not cover process-info, and "same-sandbox" does not
	// narrow it: either would expose every program's environment variables.
	w("(deny process-info*)\n(allow process-info* (target self))")
	w("(allow system-sched (target self))")
	// This Mac's network addresses, which dev servers print at start. macOS hides
	// the hardware address from programs without a further permission.
	w("(allow sysctl-read (sysctl-name \"net.routetable.0.0.3.0\"))")
	w("(allow sysctl-read (sysctl-name-prefix \"hw.optional.\") (sysctl-name-prefix \"hw.perflevel\") (sysctl-name-prefix \"machdep.cpu.\")\n  %s)", list("sysctl-name", sysctls))

	w("\n;; Programs and libraries: read and run, never change.")
	programs := append(append([]string{}, systemRead...), s.Programs...)
	w("(allow file-read* process-exec* file-map-executable\n  %s)", list("subpath", programs))
	w("(allow file-read*\n  %s)", list("literal", systemFiles))
	w("(allow file-read* (literal \"/dev/null\") (literal \"/dev/zero\") (literal \"/dev/random\") (literal \"/dev/urandom\"))")
	w("(allow file-write-data file-ioctl (literal \"/dev/null\") (literal \"/dev/zero\"))")
	w("(allow file-read* file-write-data (subpath \"/dev/fd\"))")

	w("\n;; The project, and the agent's private home and temp folders.")
	w("(allow file-read* file-write* process-exec* file-map-executable\n  %s)", list("subpath", writable))
	if len(s.Shared) > 0 {
		w("\n;; Folders shared with other programs. Sockets in them stay closed (see the")
		w(";; network rules): tmux, databases and login helpers listen on those.")
		w("(allow file-read* file-write* process-exec* file-map-executable\n  %s)", list("subpath", s.Shared))
		for _, d := range s.Shared {
			w("(deny file-write* (regex #\"^%s/(tmux-|com\\.apple\\.|ssh-|\\.X)\"))", regexp.QuoteMeta(d))
		}
	}
	if len(s.ReadOnly) > 0 {
		w("\n;; Extra folders shared by the user, read only.")
		w("(allow file-read* process-exec* file-map-executable\n  %s)", list("subpath", s.ReadOnly))
		w("(deny file-write*\n  %s)", list("subpath", s.ReadOnly))
	}

	w("\n;; Folders on the way to the above: may be looked up, not listed.")
	seen, up := map[string]bool{}, []string{"/", "/tmp", "/var", "/etc"}
	for _, p := range append(append(append([]string{}, programs...), systemFiles...), slices.Concat(writable, s.ReadOnly, s.Shared, s.Sockets)...) {
		for _, a := range ancestors(p) {
			if !seen[a] {
				seen[a] = true
				up = append(up, a)
			}
		}
	}
	w("(allow file-read-metadata\n  %s)", list("literal", up))
	w("(allow file-read-data (literal \"/\"))") // names of top-level system folders; dyld needs it

	if s.TTY != "" {
		w("\n;; The agent's own terminal. Not the user's other terminal windows.")
		w("(allow file-read* file-write-data file-ioctl (literal \"/dev/tty\") (literal %s))", q(s.TTY))
	}

	w("\n;; Network: the approval proxy on this Mac and nothing else, not even DNS.")
	w("(allow network-outbound (remote ip \"localhost:%d\"))", s.ProxyPort)
	if s.Servers {
		w(";; Servers the agent starts itself. Seatbelt cannot tell whose server a port")
		w(";; belongs to, so ports of other programs are closed one by one, for connecting")
		w(";; and also for listening, which could intercept what is meant for them.")
		w("(allow network-bind (local tcp \"*:*\"))")
		w("(allow network-inbound (local tcp \"localhost:*\"))")
		w("(allow network-outbound (remote tcp \"localhost:*\"))")
		closed := map[int]bool{}
		for _, p := range slices.Concat(SensitivePorts, s.BusyPorts) {
			closed[p] = true
		}
		for p := FirstProxyPort; p <= LastProxyPort; p++ {
			closed[p] = true
		}
		delete(closed, s.ProxyPort)
		for _, p := range slices.Sorted(maps.Keys(closed)) {
			w("(deny network-outbound (remote tcp \"localhost:%d\"))", p)
			w("(deny network-bind (local tcp \"*:%d\"))", p)
		}
		w("(deny network-bind (local tcp \"*:%d\"))", s.ProxyPort)
	}
	for _, p := range s.LocalPorts {
		if p < 1 || p > 65535 || p >= FirstProxyPort && p <= LastProxyPort {
			return "", fmt.Errorf("lock: port %d cannot be opened", p)
		}
		w("(allow network-outbound (remote tcp \"localhost:%d\"))", p)
		w("(allow network-bind (local tcp \"*:%d\"))", p)
		w("(allow network-inbound (local tcp \"localhost:%d\"))", p)
	}
	w(";; Private sockets between the agent's own processes.")
	for _, d := range writable { // one rule each: macOS only looks at the first path in a rule
		w("(allow network-bind network-inbound (local unix-socket (subpath %s)))", q(d))
		w("(allow network-outbound (remote unix-socket (subpath %s)))", q(d))
	}
	if len(s.Sockets) > 0 {
		w("\n;; The user's own Docker. Whoever can use it can do anything on this Mac.")
		for _, f := range s.Sockets {
			w("(allow network-outbound (remote unix-socket (literal %s)))", q(f))
		}
		w(";; Docker's build tool needs this to check certificates.")
		w("(allow mach-lookup (global-name \"com.apple.trustd.agent\"))")
	}

	w("\n;; System services: user names only. The clipboard, Keychain, screen, app")
	w(";; launching, Apple Events, preferences and background jobs all stay blocked.")
	w("(allow mach-lookup (global-name \"com.apple.system.opendirectoryd.libinfo\"))")
	w(";; File watching. macOS itself only reports files this process may read.")
	w("(allow mach-lookup (global-name \"com.apple.FSEvents\"))")
	w(";; The parts of a test browser (Chromium) finding each other.")
	w("(allow mach-register mach-lookup (global-name-regex #\"^org\\.chromium\\.\"))")
	w("(allow ipc-posix-sem)")
	w(";; Serial number and hardware IDs. macOS allows this unless told otherwise.")
	w("(deny iokit-get-properties)")
	w("(deny syscall-unix (syscall-number SYS_gethostuuid))")
	w("(deny nvram*)")

	hidden := func(verb string, pats []string) error {
		for _, h := range pats {
			p, err := parsePattern(h)
			if err != nil {
				return err
			}
			w("(%s file-read-data file-read-xattr file-write* process-exec* (require-all (require-any %s) (regex #\"%s\")))",
				verb, list("subpath", slices.Concat(writable, s.Shared)), p.self(s.Workdir))
			if verb == "deny" {
				for _, up := range p.parents(s.Workdir) {
					w("(deny file-write-unlink (regex #\"%s\"))", up)
				}
			}
		}
		return nil
	}
	w("\n;; Hidden files: visible by name, but not readable, movable or replaceable.")
	if err := hidden("deny", s.Hide); err != nil {
		return "", err
	}
	if err := hidden("allow", s.Show); err != nil {
		return "", err
	}

	w("\n;; Protected files: programs outside the lock act on these later.")
	for _, h := range s.Protect {
		p, err := parsePattern(h)
		if err != nil {
			return "", err
		}
		w("(deny file-write* (require-all (subpath %s) (regex #\"%s\")))", q(s.Workdir), p.self(s.Workdir))
		for _, up := range p.parents(s.Workdir) {
			w("(deny file-write-create file-write-unlink (require-all (subpath %s) (regex #\"%s\")))", q(s.Workdir), up)
		}
	}

	if slices.Contains(s.Protect, "**/.git/config") {
		w(";; Any folder with a file called HEAD can pass for a git repository with settings of its own.")
		w("(deny file-write* (require-all (subpath %s) (regex #\"/[hH][eE][aA][dD]$\") (require-not (regex #\"/\\.[gG][iI][tT]/\"))))", q(s.Workdir))
	}

	if names := s.Names; len(names.Protected)+len(names.Hidden) > 0 {
		w("\n;; Other names of the files above.")
		for _, p := range names.Hidden {
			w("(deny file-read-data file-read-xattr file-write* process-exec* (literal %s))", q(p))
		}
		for _, p := range names.Protected {
			w("(deny file-write* (literal %s))", q(p))
		}
		for _, p := range slices.Concat(names.Hidden, names.Protected) {
			w("(deny file-write-unlink\n  %s)", list("literal", ancestors(p)))
		}
	}

	if len(s.Writable) > 0 {
		w("\n;; Exceptions. contain watches these files from outside while the agent runs.")
		w("(allow file-write-data file-write-create file-write-unlink file-write-mode file-write-times\n  %s)", list("literal", s.Writable))
		for _, f := range s.Writable { // programs replace a file by writing a temporary one beside it
			w("(allow file-write* (regex #\"^%s%s$\"))", regexp.QuoteMeta(f), TempSuffix)
		}
	}
	if s.Marker != "" {
		w("\n;; Not a real service: marks the processes inside this lock.")
		w("(allow mach-lookup (global-name %s))", q(markerName(s.Marker)))
	}

	w("\n;; The shared folders themselves cannot be swapped for links to elsewhere.")
	w("(deny file-write-create file-write-unlink\n  %s)", list("literal", slices.Concat(writable, s.Shared)))
	return b.String(), nil
}

// Command prepares argv to run inside the lock.
func Command(profile string, env, argv []string) *exec.Cmd {
	c := exec.Command(sandboxExec, append([]string{"-p", profile, "--"}, argv...)...)
	c.Env = env
	return c
}

func Available() error {
	if _, err := os.Stat(sandboxExec); err != nil {
		return fmt.Errorf("this Mac has no %s, so the standard lock cannot run", sandboxExec)
	}
	return nil
}

// SystemPrograms lists the shared program folders every agent can use.
func SystemPrograms() []string { return slices.Clone(systemRead) }
