package ipc

import (
	"errors"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

var errSocketPath = errors.New("--socket requires a nonempty filesystem path within the OS length limit and cannot start with @")

// A leading @ selects Linux's abstract namespace, outside filesystem
// permissions. Reserve a byte for the pathname terminator on both platforms.
func validPath(path string) bool {
	return len(path) > 0 && len(path) < len(unix.RawSockaddrUnix{}.Path) && path[0] != '@' && !strings.ContainsRune(path, 0)
}

// A single worker owns the unconnected socket. Each send resolves the
// pathname again so a replacement listener can receive the next event.
type destination struct {
	fd   int
	addr unix.SockaddrUnix
}

func newDestination(path string) *destination {
	return &destination{fd: -1, addr: unix.SockaddrUnix{Name: path}}
}

func (d *destination) send(data []byte) error {
	if d.fd < 0 {
		// Darwin lacks SOCK_CLOEXEC. Serialize the two operations with
		// fork so the descriptor cannot leak into a child.
		syscall.ForkLock.RLock()
		fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
		if err == nil {
			unix.CloseOnExec(fd)
		}
		syscall.ForkLock.RUnlock()
		if err != nil {
			return err
		}
		d.fd = fd
	}
	// net.UnixConn can wait for writability. Make exactly one syscall
	// without waiting for space in the receiver's kernel queue.
	return unix.Sendto(d.fd, data, unix.MSG_DONTWAIT, &d.addr)
}

func (d *destination) close() {
	if d.fd >= 0 {
		unix.Close(d.fd)
	}
}
