package main

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"slices"
	"testing"
	"time"

	"uci-exporter/internal/ipc"
)

// BenchmarkRoundTrip uses a persistent engine. Use -benchtime=100000x
// for tail measurements. No search work or startup is timed.
func BenchmarkRoundTrip(b *testing.B) {
	benchmarkPaths(b, []byte("bestmove e2e4\n"), "search")
}

func BenchmarkInfoRoundTrip(b *testing.B) {
	const fixture = "../../testdata/search.uci"
	want, err := os.ReadFile(fixture)
	if err != nil {
		b.Fatal(err)
	}
	benchmarkPaths(b, want, "search", fixture)
}

func benchmarkPaths(b *testing.B, want []byte, args ...string) {
	for _, path := range []string{"direct", "forward-only", "proxy", "healthy", "absent", "stalled"} {
		b.Run(path, func(b *testing.B) { roundTrip(b, path, want, args...) })
	}
}

func roundTrip(b *testing.B, path string, want []byte, args ...string) {
	cmd := command(b, path != "direct", args...)
	var c *net.UnixConn
	var received <-chan int
	switch path {
	case "forward-only":
		cmd.Args[1] = path
	case "healthy", "absent", "stalled":
		socket := socketPath(b)
		cmd.Args = slices.Insert(cmd.Args, 2, "--socket="+socket)
		if path != "absent" {
			c = listener(b, socket)
			if path == "healthy" {
				received = countDatagrams(c)
			} else if err := c.SetReadBuffer(4096); err != nil {
				b.Fatal(err)
			}
		}
	}
	startup := time.Now()
	s := startCommand(b, cmd)
	request := []byte("go\n")
	reply := make([]byte, len(want))
	exchange := func() {
		if _, err := s.in.Write(request); err != nil {
			b.Fatal(err)
		}
		if _, err := io.ReadFull(s.out, reply); err != nil || !bytes.Equal(reply, want) {
			b.Fatalf("reply %q, error %v", reply, err)
		}
	}
	exchange()
	first := time.Since(startup)
	for range 1000 {
		exchange()
	}

	samples := make([]time.Duration, b.N)
	b.ResetTimer()
	for i := range samples {
		t := time.Now()
		exchange()
		samples[i] = time.Since(t)
	}
	b.StopTimer()
	if _, err := io.WriteString(s.in, "quit\n"); err != nil {
		b.Fatal(err)
	}
	if err := s.cmd.Wait(); err != nil {
		b.Fatal(err)
	}
	if c != nil {
		// Drain a stalled listener only after the proxy has exited.
		if received == nil {
			received = countDatagrams(c)
		}
		if err := c.SetReadDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
			b.Fatal(err)
		}
		n := <-received
		if n <= 0 || n > b.N+1001 {
			b.Fatalf("unexpected datagram count %d", n)
		}
		b.ReportMetric(float64(b.N+1001-n), "lost/run")
	}
	slices.Sort(samples)
	b.ReportMetric(float64(first.Microseconds()), "us/first")
	b.ReportMetric(float64(samples[(b.N-1)/2].Nanoseconds()), "ns/p50")
	b.ReportMetric(float64(samples[b.N-1-b.N/100].Nanoseconds()), "ns/p99")
	b.ReportMetric(float64(samples[b.N-1-b.N/1000].Nanoseconds()), "ns/p99.9")
	b.ReportMetric(float64(samples[b.N-1].Nanoseconds()), "ns/max")
}

// Count actual datagrams independently of the sender's best-effort drop
// reports. Include the startup exchange and warm-ups in the loss count.
func countDatagrams(c *net.UnixConn) <-chan int {
	result := make(chan int, 1)
	go func() {
		var buf [ipc.MaxDatagram + 1]byte
		for count := 0; ; count++ {
			n, err := c.Read(buf[:])
			if errors.Is(err, os.ErrDeadlineExceeded) {
				result <- count
				return
			}
			if err != nil || n == 0 || n > ipc.MaxDatagram {
				result <- -1
				return
			}
		}
	}()
	return result
}
