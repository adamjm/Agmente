package main

import (
	"os"
	"syscall"
	"unsafe"
)

// flushInput throws away what was typed on the terminal and not yet read.
func flushInput(tty *os.File) {
	which := 1 // FREAD: the input side only
	_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, tty.Fd(), syscall.TIOCFLUSH, uintptr(unsafe.Pointer(&which)))
}
