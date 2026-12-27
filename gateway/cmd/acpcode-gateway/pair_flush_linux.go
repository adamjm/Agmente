package main

import (
	"os"
	"syscall"
)

// flushInput throws away what was typed on the terminal and not yet read (TCFLSH, TCIFLUSH).
func flushInput(tty *os.File) {
	const tcflsh, tciflush = 0x540B, 0
	_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, tty.Fd(), tcflsh, tciflush)
}
