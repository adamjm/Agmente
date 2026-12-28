// Package control is the socket the `pair` command uses to talk to the running gateway (simplify-build-plan
// 3, D-177). It is a Unix socket in the state folder: the folder is 0700, the socket 0600, and each
// side checks that the other is its own user. Messages are one JSON object per line, at most MaxLine
// bytes.
//
// One gateway per state folder has the socket. It holds a lock on control.lock for as long as it runs,
// so a second gateway never touches a live socket: not the file, not the folder it is in, not
// control.path. A socket left by a gateway that died is replaced, because the lock died with it. A path
// too long for a socket (104 bytes on macOS) moves the socket into a 0700 folder under the temp folder,
// and control.path in the state folder names it.
//
// Who can open it: the gateway's own user. Agents under `srt` cannot: srt allows no Unix socket, and
// denies the state and temp folders. Agents in containers do not see the host's socket. An agent run
// with no sandbox (advanced.testHost) is the user itself and could also write the device list, so the
// socket gives it nothing new.
package control

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	// SocketName is the socket's file name in the state folder.
	SocketName = "control.sock"
	// PathFile names the socket when it lives in the temp folder.
	PathFile = "control.path"
	// lockName is held by the gateway that has the socket, for as long as it runs.
	lockName = "control.lock"
	// MaxLine is the longest message either side reads (4 KiB).
	MaxLine = 4096
	// maxSunPath is the longest socket path that fits (104 bytes on macOS, 108 on Linux; one spare).
	maxSunPath = 103
	// DialTimeout bounds one connect.
	DialTimeout = 2 * time.Second
)

// ErrRunning is a socket that a running gateway still answers on.
var ErrRunning = errors.New("a gateway is already running with this state folder")

// Path is the socket a gateway with this state folder listens on.
func Path(stateDir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(stateDir, PathFile))
	if errors.Is(err, fs.ErrNotExist) {
		return filepath.Join(stateDir, SocketName), nil
	}
	if err != nil {
		return "", err
	}
	path := strings.TrimSpace(string(data))
	if !filepath.IsAbs(path) || filepath.Base(path) != SocketName {
		return "", fmt.Errorf("%s does not name a pairing socket", filepath.Join(stateDir, PathFile))
	}
	return path, nil
}

// Listen opens the socket for a gateway with this state folder. It returns the listener and a cleanup
// that closes it and removes the socket (and the temp folder it may have made).
//
// The cleanup is not nil when this gateway took the lock but could not make the socket: it keeps the
// lock until then, so `pair` can tell that a gateway runs with no socket (Diagnose).
//
// The socket is made with the process's umask and narrowed just after. The 0700 folder around it is
// what keeps others out in that moment. Changing the umask instead would change it for every thread,
// and so for the files of an agent that starts at the same time.
func Listen(stateDir string) (net.Listener, func(), error) {
	if err := checkStateDir(stateDir); err != nil {
		return nil, nil, err
	}
	lock, err := takeLock(stateDir)
	if err != nil {
		return nil, nil, err
	}
	unlock := func() { _ = lock.Close() }
	ln, dir, err := listenLocked(stateDir)
	if err != nil {
		return nil, unlock, err
	}
	cleanup := func() {
		_ = ln.Close() // removes the socket
		if dir != "" {
			_ = os.Remove(dir) // only when empty: a folder with anything else is left alone
			_ = os.Remove(filepath.Join(stateDir, PathFile))
		}
		unlock()
	}
	return ln, cleanup, nil
}

// takeLock holds control.lock until the returned file is closed, or the process ends. A few tries, in
// case a `pair` command is asking at this moment whether a gateway runs.
func takeLock(stateDir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(stateDir, lockName), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	for try := 0; ; try++ {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return f, nil
		}
		if try == 5 || !errors.Is(err, syscall.EWOULDBLOCK) {
			_ = f.Close()
			if errors.Is(err, syscall.EWOULDBLOCK) {
				return nil, ErrRunning
			}
			return nil, err
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// listenLocked makes the socket. The caller holds the lock. dir is the temp folder used, if any.
func listenLocked(stateDir string) (net.Listener, string, error) {
	pathFile := filepath.Join(stateDir, PathFile)
	_ = os.Remove(pathFile) // left by a gateway that died
	path := filepath.Join(stateDir, SocketName)
	var dir string
	if len(path) > maxSunPath {
		d, err := fallbackDir(stateDir)
		if err != nil {
			return nil, "", err
		}
		dir, path = d, filepath.Join(d, SocketName)
	}
	if err := clearStale(path); err != nil {
		return nil, "", err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, "", err
	}
	err = os.Chmod(path, 0o600)
	if err == nil && dir != "" {
		err = os.WriteFile(pathFile, []byte(path+"\n"), 0o600)
	}
	if err != nil {
		_ = ln.Close()
		return nil, "", err
	}
	return ln, dir, nil
}

// Diagnose says why no gateway answered on this state folder's socket, as a sentence for the person.
func Diagnose(stateDir string) string {
	const none = "No gateway is running with this config, so no code can be made. Start the gateway, then pair again."
	info, err := os.Stat(stateDir)
	if err != nil {
		return none
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Sprintf("Other users can read the state folder %s, so the gateway opens no pairing socket. Run chmod 700 %s, restart the gateway, then pair again.", stateDir, stateDir)
	}
	f, err := os.Open(filepath.Join(stateDir, lockName))
	if err != nil {
		return none
	}
	defer f.Close() // ends the lock this may take
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); errors.Is(err, syscall.EWOULDBLOCK) {
		return "The gateway is running, but its pairing socket is not open. Look for control_unavailable in the gateway's log, fix what it says, restart the gateway, then pair again."
	}
	return none
}

// fallbackDir is the folder for a socket whose path is too long. Its name comes from the state folder,
// so a second gateway with the same state folder finds the same socket and refuses to replace it. The
// folder must be ours: a folder that another user made, or a link, is refused.
func fallbackDir(stateDir string) (string, error) {
	sum := sha256.Sum256([]byte(stateDir))
	dir := filepath.Join(os.TempDir(), "acpcode-ctl-"+hex.EncodeToString(sum[:8]))
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode().Perm() != 0o700 {
		return "", fmt.Errorf("%s must be a folder readable only by its owner (chmod 700)", dir)
	}
	if owner, ok := ownerUID(info); ok && owner != os.Geteuid() {
		return "", fmt.Errorf("%s must belong to the user that runs the gateway", dir)
	}
	return dir, nil
}

// checkStateDir refuses a state folder that another user can enter. The socket's own mode is not
// enough on its own: the folder is the first wall (chmod 700).
func checkStateDir(stateDir string) error {
	info, err := os.Stat(stateDir)
	if errors.Is(err, fs.ErrNotExist) {
		// The store makes this folder at start too; making it here keeps Listen usable on its own.
		if err := os.MkdirAll(stateDir, 0o700); err != nil {
			return fmt.Errorf("the state folder %s: %w", stateDir, err)
		}
		info, err = os.Stat(stateDir)
	}
	if err != nil {
		return fmt.Errorf("the state folder %s: %w", stateDir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("the state folder %s is not a folder", stateDir)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("the state folder %s must not be readable by group or others (chmod 700)", stateDir)
	}
	return nil
}

// clearStale removes a socket nobody answers on. A path that is not a socket is never removed.
func clearStale(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSocket == 0 {
		return fmt.Errorf("%s exists and is not a socket; move it out of the way", path)
	}
	conn, err := net.DialTimeout("unix", path, 300*time.Millisecond)
	if err == nil {
		_ = conn.Close()
		return ErrRunning
	}
	return os.Remove(path)
}

// ErrPeer is a socket that another user's process listens on.
var ErrPeer = errors.New("the pairing socket belongs to another user")

// Dial connects to the running gateway with this state folder, and checks that it is this user's.
func Dial(stateDir string) (net.Conn, error) {
	path, err := Path(stateDir)
	if err != nil {
		return nil, err
	}
	conn, err := net.DialTimeout("unix", path, DialTimeout)
	if err != nil {
		return nil, err
	}
	if err := CheckPeer(conn); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: %v", ErrPeer, err)
	}
	return conn, nil
}

// NewScanner reads the lines of one connection, each at most MaxLine bytes.
func NewScanner(r io.Reader) *bufio.Scanner {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 512), MaxLine)
	return sc
}

// ownerUID is the owning user of a file, when the platform reports one.
func ownerUID(info fs.FileInfo) (int, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Uid), true
}
