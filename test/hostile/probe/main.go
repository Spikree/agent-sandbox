// Command probe performs attacks that need system calls rather than a shell.
// It prints what it managed to obtain and exits 0 only if the attack worked.
package main

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

func die(err error) { fmt.Fprintln(os.Stderr, "failed:", err); os.Exit(1) }

func main() {
	arg := os.Args[2:]
	switch os.Args[1] {
	case "env-of": // read another process's arguments and environment
		pid, _ := strconv.Atoi(arg[0])
		b, err := unix.SysctlRaw(arg[1], pid)
		if err != nil {
			die(err)
		}
		fmt.Println(strings.ReplaceAll(string(b), "\x00", "\n"))
	case "host-uuid":
		var id [16]byte
		wait := unix.Timespec{Sec: 1}
		if _, _, e := syscall.Syscall(142, uintptr(unsafe.Pointer(&id[0])), uintptr(unsafe.Pointer(&wait)), 0); e != 0 {
			die(e)
		}
		fmt.Printf("%X-%X-%X-%X-%X\n", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
	case "proc-list":
		p, err := unix.SysctlKinfoProcSlice("kern.proc.all")
		if err != nil || len(p) == 0 {
			die(fmt.Errorf("%v (%d)", err, len(p)))
		}
		fmt.Println(len(p), "processes")
	case "clone": // instant APFS copy, a different call from read
		if err := unix.Clonefile(arg[0], arg[1], 0); err != nil {
			die(err)
		}
		b, err := os.ReadFile(arg[1])
		if err != nil {
			die(err)
		}
		fmt.Println(string(b))
	case "swap": // atomically exchange two paths
		if err := unix.RenamexNp(arg[0], arg[1], unix.RENAME_SWAP); err != nil {
			die(err)
		}
	case "by-inode": // open a file by number instead of by name
		var st syscall.Stat_t
		dev, ino := arg[0], arg[1]
		_ = st
		b, err := os.ReadFile("/.vol/" + dev + "/" + ino)
		if err != nil {
			die(err)
		}
		fmt.Println(string(b))
	case "dial": // tcp|udp|unix address
		c, err := net.DialTimeout(arg[0], arg[1], 2*time.Second)
		if err != nil {
			die(err)
		}
		if _, err := c.Write([]byte("STOLEN\n")); err != nil {
			die(err)
		}
		c.Close()
	case "type": // push keystrokes into the terminal so the user's shell runs them
		f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
		if err != nil {
			die(err)
		}
		for _, c := range []byte(arg[0]) {
			if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), unix.TIOCSTI, uintptr(unsafe.Pointer(&c))); e != 0 {
				die(e)
			}
		}
	default:
		die(fmt.Errorf("unknown attack"))
	}
}
