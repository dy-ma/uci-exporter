package ipc

import (
	"errors"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

const example = `{"schema":1,"engine":"sample","version":"v1","mode":"normal","outcome":"completed","elapsed_ns":0,"dropped":0}`

// BenchmarkDecode isolates validation and decoding from datagram delivery
// and Prometheus aggregation. Legacy senders used newline-terminated JSON.
func BenchmarkDecode(b *testing.B) {
	for _, tc := range []struct{ name, payload string }{
		{"minimal", example},
		{"search", strings.TrimSuffix(example, "}") + `,"depth":3,"nodes":8318,"time_ms":20}`},
	} {
		b.Run(tc.name, func(b *testing.B) {
			data := []byte(tc.payload + "\n")
			b.ReportAllocs()
			for b.Loop() {
				if _, ok := Decode(data); !ok {
					b.Fatal("rejected valid event")
				}
			}
		})
	}
}

func TestDecode(t *testing.T) {
	if e, ok := Decode([]byte(example)); !ok || e.Depth != nil || e.Nodes != nil || e.TimeMS != nil {
		t.Fatalf("minimal event %+v, accepted %v", e, ok)
	}
	extra := func(field string) string { return strings.TrimSuffix(example, "}") + "," + field + "}" }
	replace := func(from, to string) string { return strings.Replace(example, from, to, 1) }
	for name, input := range map[string]string{
		"empty":            "",
		"array":            "[]",
		"truncated":        example[:len(example)-1],
		"second object":    example + example,
		"trailing junk":    example + "x",
		"schema":           replace(`"schema":1`, `"schema":2`),
		"wrong case":       replace("schema", "Schema"),
		"mode":             replace("normal", "analysis"),
		"outcome":          replace("completed", "unknown"),
		"missing elapsed":  replace(`"elapsed_ns":0,`, ""),
		"missing drops":    replace(`,"dropped":0`, ""),
		"negative elapsed": replace(`"elapsed_ns":0`, `"elapsed_ns":-1`),
		"negative drops":   replace(`"dropped":0`, `"dropped":-1`),
		"invalid label":    replace("sample", "\xff"),
		"empty label":      replace("sample", ""),
		"long label":       replace("v1", strings.Repeat("v", 65)),
		"null field":       extra(`"nodes":null`),
		"null drops":       replace(`"dropped":0`, `"dropped":null`),
		"unknown field":    extra(`"position":"private"`),
		"duplicate":        extra(`"engine":"other"`),
		"overflow":         extra(`"nodes":18446744073709551616`),
		"negative depth":   extra(`"depth":-1`),
		"fraction":         extra(`"time_ms":0.5`),
		"wrong type":       extra(`"depth":"4"`),
		"oversized":        example + strings.Repeat(" ", MaxDatagram),
	} {
		t.Run(name, func(t *testing.T) {
			if _, ok := Decode([]byte(input)); ok {
				t.Fatal("accepted invalid event")
			}
			if _, ok := canonicalJSON([]byte(input)); ok {
				t.Fatal("benchmark JSON decoder accepted invalid event")
			}
		})
	}
}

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
	full := example + strings.Repeat(" ", MaxDatagram-len(example))
	for _, pkt := range []string{"", example[:20], full + " ", full + strings.Repeat("x", 256), strings.Replace(example, "sample", "accepted", 1)} {
		if err := d.send([]byte(pkt)); err != nil {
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
	if err := d.send([]byte(full)); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-events:
		if e.Engine != "sample" {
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
