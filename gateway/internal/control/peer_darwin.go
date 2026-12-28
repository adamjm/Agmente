package control

import (
	"errors"
	"net"
	"os"
	"syscall"
	"unsafe"
)

// xucred is struct xucred from sys/ucred.h: the peer's credentials on a Unix socket.
type xucred struct {
	Version uint32
	Uid     uint32
	Ngroups int16
	Groups  [16]uint32
}

const (
	solLocal      = 0 // SOL_LOCAL
	localPeerCred = 1 // LOCAL_PEERCRED
)

// CheckPeer refuses a connection whose other end is not this process's user. It works on both ends. The standard library has no
// wrapper for LOCAL_PEERCRED, so the option is read with getsockopt directly.
func CheckPeer(conn net.Conn) error {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return errors.New("not a Unix socket")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return err
	}
	var cred xucred
	var size uint32 = uint32(unsafe.Sizeof(cred))
	var sockErr error
	err = raw.Control(func(fd uintptr) {
		_, _, errno := syscall.Syscall6(syscall.SYS_GETSOCKOPT, fd, solLocal, localPeerCred,
			uintptr(unsafe.Pointer(&cred)), uintptr(unsafe.Pointer(&size)), 0)
		if errno != 0 {
			sockErr = errno
		}
	})
	if err != nil {
		return err
	}
	if sockErr != nil {
		return sockErr
	}
	if int(cred.Uid) != os.Geteuid() {
		return errors.New("the other end of the socket is another user")
	}
	return nil
}
