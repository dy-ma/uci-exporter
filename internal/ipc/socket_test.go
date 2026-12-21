package ipc

import (
	"bytes"
	"encoding/json"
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
		s.run(ctx, "example", "dev", func(data []byte) error {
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
			var e Event
			if err := json.Unmarshal(receive(t, c), &e); err != nil || e.ElapsedNS != 2 || e.Dropped != lost {
				t.Fatalf("expected fresh summary with %d losses, got %+v: %v", lost, e, err)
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
	s, err := Start(t.Context(), path, "miso", "51ee677")
	if err != nil {
		t.Fatal(err)
	}
	if cap(s.queue) != 64 {
		t.Fatalf("capacity %d", cap(s.queue))
	}
	s.Offer(uci.Summary{Elapsed: 12 * time.Millisecond, Ponder: true, Aborted: true,
		Depth: uci.Value{Present: true}, Nodes: uci.Value{Number: math.MaxUint64, Present: true}, TimeMS: uci.Value{Number: 20, Present: true}})
	got := receive(t, c)
	want := `{"schema":1,"engine":"miso","version":"51ee677","mode":"ponder","outcome":"aborted","elapsed_ns":12000000,"depth":0,"nodes":18446744073709551615,"time_ms":20,"dropped":0}`
	if string(bytes.TrimSpace(got)) != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	s.Offer(uci.Summary{})
	got = receive(t, c)
	want = `{"schema":1,"engine":"miso","version":"51ee677","mode":"normal","outcome":"completed","elapsed_ns":0,"dropped":0}`
	if string(bytes.TrimSpace(got)) != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestEventSizeBound(t *testing.T) {
	path := socketPath(t)
	for _, label := range []string{"", strings.Repeat("x", 65), "\xff"} {
		if _, err := Start(t.Context(), path, label, "ok"); err == nil {
			t.Error("accepted invalid label")
		}
	}
	c := listen(t, path)
	label := strings.Repeat("\x01", 64)
	s, err := Start(t.Context(), path, label, label)
	if err != nil {
		t.Fatal(err)
	}
	s.dropped.Store(math.MaxUint64)
	v := uci.Value{Number: math.MaxUint64, Present: true}
	s.Offer(uci.Summary{Elapsed: math.MaxInt64, Depth: v, Nodes: v, TimeMS: v})
	var e Event
	if err := json.Unmarshal(receive(t, c), &e); err != nil || e.Engine != label || e.Version != label || e.Dropped != math.MaxUint64 {
		t.Fatalf("largest event failed to round-trip: %+v %v", e, err)
	}
}

func TestPathSyntax(t *testing.T) {
	size := len(unix.RawSockaddrUnix{}.Path)
	for _, path := range []string{"", "@abstract", "a\x00b", strings.Repeat("a", size)} {
		if _, err := Start(t.Context(), path, "engine", "dev"); err == nil {
			t.Errorf("accepted invalid socket path %q", path)
		}
	}
	if !validPath(strings.Repeat("a", size-1)) {
		t.Fatal("rejected longest supported filesystem path")
	}
}
