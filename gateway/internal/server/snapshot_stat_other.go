//go:build !darwin && !linux

package server

import "os"

// statTimes is unavailable on this system, so the snapshot cache is not used (every file is hashed).
func statTimes(info os.FileInfo) (ctime int64, ino uint64, ok bool) {
	return 0, 0, false
}
