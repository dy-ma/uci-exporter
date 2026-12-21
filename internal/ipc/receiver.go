package ipc

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"unicode/utf8"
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

// Decode accepts binary summaries and JSON from older proxies.
func Decode(data []byte) (Event, bool) {
	if len(data) > 0 && data[0] == magic[0] {
		return decodeBinary(data)
	}
	return decodeJSON(data)
}

// Decode only the flat v1 schema. Require every non-optional field even
// when its zero value would otherwise be a valid measurement.
func decodeJSON(data []byte) (Event, bool) {
	if len(data) > MaxDatagram || !utf8.Valid(data) {
		return Event{}, false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return Event{}, false
	}
	var e Event
	fields := map[string]any{
		"schema": &e.Schema, "engine": &e.Engine, "version": &e.Version,
		"mode": &e.Mode, "outcome": &e.Outcome, "elapsed_ns": &e.ElapsedNS,
		"depth": &e.Depth, "nodes": &e.Nodes, "time_ms": &e.TimeMS, "dropped": &e.Dropped,
	}
	var raw json.RawMessage
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok || fields[name] == nil {
			return Event{}, false
		}
		if d.Decode(&raw) != nil || bytes.Equal(raw, []byte("null")) || json.Unmarshal(raw, fields[name]) != nil {
			return Event{}, false
		}
		delete(fields, name) // reject duplicate keys
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') {
		return Event{}, false
	}
	if _, err := d.Token(); err != io.EOF {
		return Event{}, false
	}
	delete(fields, "depth")
	delete(fields, "nodes")
	delete(fields, "time_ms")
	if len(fields) != 0 || e.Schema != SchemaJSON || !validLabel(e.Engine) || !validLabel(e.Version) ||
		(e.Mode != "normal" && e.Mode != "ponder") ||
		(e.Outcome != "completed" && e.Outcome != "aborted") || e.ElapsedNS < 0 {
		return Event{}, false
	}
	return e, true
}
