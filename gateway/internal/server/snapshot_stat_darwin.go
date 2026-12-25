//go:build darwin

package server

import (
	"os"
	"syscall"
)

// statTimes returns the inode change time (ns) and the inode number of a file, for the snapshot
// cache. ok is false when the system does not give them.
func statTimes(info os.FileInfo) (ctime int64, ino uint64, ok bool) {
	st, isStat := info.Sys().(*syscall.Stat_t)
	if !isStat {
		return 0, 0, false
	}
	return st.Ctimespec.Nano(), uint64(st.Ino), true
}
