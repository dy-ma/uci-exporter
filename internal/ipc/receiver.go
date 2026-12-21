package ipc

import (
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
)

// Receiver owns a datagram endpoint in a trusted, private directory.
type Receiver struct {
	conn  *net.UnixConn
	path  string
	bound os.FileInfo
}

// Listen never unlinks a pre-existing path, even if it looks stale.
func Listen(path string) (*Receiver, error) {
	if !validPath(path) {
		return nil, errSocketPath
	}
	c, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		c.Close()
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("socket replaced during bind: %s", path)
	}
	return &Receiver{conn: c, path: path, bound: info}, nil
}

// Close unlinks before releasing the socket. Do not remove a replacement
// that was installed while this process was running.
func (r *Receiver) Close() error {
	current, err := os.Lstat(r.path)
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	} else if err == nil && current.Mode()&os.ModeSocket != 0 && os.SameFile(current, r.bound) {
		err = os.Remove(r.path)
	}
	return errors.Join(err, r.conn.Close())
}

// Receive processes events serially until the socket is closed or fails.
// An extra byte distinguishes an oversized packet from a valid full buffer.
func (r *Receiver) Receive(record func(Event)) error {
	var buf [MaxDatagram + 1]byte
	for {
		n, _, err := r.conn.ReadFromUnix(buf[:])
		if errors.Is(err, syscall.EMSGSIZE) {
			continue
		}
		if err != nil {
			return err
		}
		if e, ok := Decode(buf[:n]); ok {
			record(e)
		}
	}
}
