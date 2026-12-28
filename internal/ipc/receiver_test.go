package ipc

import (
	"errors"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"uci-exporter/internal/uci"
)

func TestReceiveSkipsBadPackets(t *testing.T) {
	path := socketPath(t)
	r, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan Event, 8)
	done := make(chan error, 1)
	go func() { done <- r.Receive(func(e Event) { events <- e }) }()
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
		if err := <-done; !errors.Is(err, net.ErrClosed) {
			t.Errorf("read after close: %v", err)
		}
	})
	d := newDestination(path)
	defer d.close()
	label := strings.Repeat("x", maxLabelBytes)
	v := uci.Value{Present: true}
	full := encodeBinary(&[MaxDatagram]byte{}, Labels{label, label, label, label}, uci.Summary{Depth: v, Nodes: v, TimeMS: v, Limits: fullLimits(v)}, 0)
	if len(full) != MaxDatagram {
		t.Fatal("expected a maximum-size packet")
	}
	accepted := encodeBinary(&[MaxDatagram]byte{}, Labels{"accepted", "v1", "unknown", "unknown"}, uci.Summary{}, 0)
	for _, pkt := range [][]byte{nil, full[:20], append(full, 0), append(full, make([]byte, 256)...), accepted} {
		if err := d.send(pkt); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case e := <-events:
		if e.Engine != "accepted" {
			t.Fatalf("accepted oversized prefix %+v", e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("receiver did not resume")
	}
	if err := d.send(full); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-events:
		if e.Engine != label || e.Version != label {
			t.Fatalf("unexpected event %+v", e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("lost exact-size packet")
	}
}

func TestSocketOwnership(t *testing.T) {
	path := socketPath(t)
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if r, err := Listen(path); err == nil {
		r.Close()
		t.Fatal("overwrote regular file")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "keep" {
		t.Fatal("changed existing file")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	r, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	if other, err := Listen(path); err == nil {
		other.Close()
		t.Fatal("replaced live listener")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	next, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	d := newDestination(path)
	defer d.close()
	if err := d.send([]byte("still present")); err != nil {
		t.Fatal(err)
	}
	if string(receive(t, next.conn)) != "still present" {
		t.Fatal("lost new listener")
	}
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("socket was not cleaned up")
	}
}
