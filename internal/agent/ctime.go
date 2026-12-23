package agent

import (
	"os"
	"syscall"
	"time"
)

// ctime is the time of the last change of any kind. Unlike the modification
// time, a program cannot set it.
func ctime(st os.FileInfo) time.Time {
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		return time.Unix(s.Ctimespec.Unix())
	}
	return st.ModTime()
}
