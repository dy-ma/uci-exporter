package ipc

import (
	"encoding/hex"
	"errors"
	"math"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"uci-exporter/internal/uci"
)

func socketPath(t *testing.T) string {
	t.Helper()
	// The test runner's temporary paths can exceed sockaddr_un on macOS.
	dir, err := os.MkdirTemp("/tmp", "uci-ipc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "events")
}

func listen(t *testing.T, path string) *net.UnixConn {
	t.Helper()
	c, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func receive(t *testing.T, c *net.UnixConn) []byte {
	t.Helper()
	if err := c.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, MaxDatagram+1)
	n, err := c.Read(b)
	if err != nil || n > MaxDatagram {
		t.Fatalf("read %d bytes: %v", n, err)
	}
	return b[:n]
}

func TestDeliveryAfterRebind(t *testing.T) {
	path := socketPath(t)
	s := &Sender{queue: make(chan uci.Summary, queueSize)}
	// Signal each actual syscall result so listener changes are ordered
	// relative to sends, without sleeps or production acknowledgements.
	result := make(chan error, 1)
	ctx := t.Context()
	go func() {
		d := newDestination(path)
		defer d.close()
		s.run(ctx, Labels{"example", "dev", "rapid", "10+5"}, func(data []byte) error {
			err := d.send(data)
			result <- err
			return err
		})
	}()
	send := func(id time.Duration) error {
		t.Helper()
		s.Offer(uci.Summary{Elapsed: id})
		select {
		case err := <-result:
			return err
		case <-time.After(3 * time.Second):
			t.Fatal("no send attempt")
			return nil
		}
	}
	for round := range 2 {
		for range round + 1 {
			if err := send(1); !errors.Is(err, unix.ENOENT) {
				t.Fatalf("missing path: %v", err)
			}
		}
		c := listen(t, path)
		for _, lost := range []uint64{uint64(round + 1), 0} {
			if err := send(2); err != nil {
				t.Fatal(err)
			}
			e, ok := Decode(receive(t, c))
			if !ok || e.Elapsed.Nanoseconds() != 2 || e.Dropped != lost {
				t.Fatalf("expected fresh summary with %d losses, got %+v", lost, e)
			}
		}
		c.Close()
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNonblockingSendToFullSocket(t *testing.T) {
	path := socketPath(t)
	c := listen(t, path)
	if err := c.SetReadBuffer(4096); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		d := newDestination(path)
		defer d.close()
		packet := make([]byte, MaxDatagram)
		if err := d.send(packet); err != nil {
			result <- errors.New("initial datagram failed: " + err.Error())
			return
		}
		for range 10000 {
			if err := d.send(packet); err != nil {
				result <- err
				return
			}
		}
		result <- nil
	}()
	select {
	case err := <-result:
		if !errors.Is(err, unix.EAGAIN) && !errors.Is(err, unix.ENOBUFS) {
			t.Fatalf("expected full socket, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("send waited for a reader")
	}
}

func TestWireFormat(t *testing.T) {
	path := socketPath(t)
	c := listen(t, path)
	s, err := Start(t.Context(), path, Labels{"miso", "51ee677", "a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	if cap(s.queue) != 64 {
		t.Fatalf("capacity %d", cap(s.queue))
	}
	s.Offer(uci.Summary{Elapsed: 12 * time.Millisecond, Ponder: true, Aborted: true,
		Depth: uci.Value{Present: true}, Nodes: uci.Value{Number: math.MaxUint64, Present: true}, TimeMS: uci.Value{Number: 20, Present: true}})
	got := receive(t, c)
	// These independent wire vectors also check that the next packet
	// overwrites flags and omits all optional values from the previous one.
	want := "554349031f0004070101" + "001bb70000000000" + "0000000000000000" +
		"0000000000000000" + "ffffffffffffffff" + "1400000000000000" + "6d69736f353165653637376162"
	if hex.EncodeToString(got) != want {
		t.Fatalf("got %x, want %s", got, want)
	}
	s.Offer(uci.Summary{})
	got = receive(t, c)
	want = "55434903000004070101" + "0000000000000000" + "0000000000000000" + "6d69736f353165653637376162"
	if hex.EncodeToString(got) != want {
		t.Fatalf("got %x, want %s", got, want)
	}
}

func TestEventSizeBound(t *testing.T) {
	path := socketPath(t)
	for _, label := range []string{"", strings.Repeat("x", 65), "\xff"} {
		if _, err := Start(t.Context(), path, Labels{label, "ok", "blitz", "3+2"}); err == nil {
			t.Error("accepted invalid label")
		}
	}
	c := listen(t, path)
	label := strings.Repeat("\x01", 64)
	s, err := Start(t.Context(), path, Labels{label, label, label, label})
	if err != nil {
		t.Fatal(err)
	}
	s.dropped.Store(math.MaxUint64)
	v := uci.Value{Number: math.MaxUint64, Present: true}
	s.Offer(uci.Summary{Elapsed: math.MaxInt64, Depth: v, Nodes: v, TimeMS: v, Limits: fullLimits(v)})
	packet := receive(t, c)
	e, ok := Decode(packet)
	if len(packet) != MaxDatagram || !ok || e.Engine != label || e.Version != label || e.Dropped != math.MaxUint64 {
		t.Fatalf("largest event failed to round-trip: %+v", e)
	}
}

func TestPathSyntax(t *testing.T) {
	size := len(unix.RawSockaddrUnix{}.Path)
	for _, path := range []string{"", "@abstract", "a\x00b", strings.Repeat("a", size)} {
		if _, err := Start(t.Context(), path, Labels{"engine", "dev", "unknown", "unknown"}); err == nil {
			t.Errorf("accepted invalid socket path %q", path)
		}
	}
	if !validPath(strings.Repeat("a", size-1)) {
		t.Fatal("rejected longest supported filesystem path")
	}
}
