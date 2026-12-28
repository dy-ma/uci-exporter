package main

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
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
	paths := []string{"direct", "forward-only", "proxy", "healthy", "collector", "absent", "stalled"}
	if os.Getenv("UCI_BENCH_REVERSE") == "1" {
		slices.Reverse(paths)
	}
	for _, path := range paths {
		b.Run(path, func(b *testing.B) { roundTrip(b, path, want, args...) })
	}
}

func roundTrip(b *testing.B, path string, want []byte, args ...string) {
	cmd := command(b, path != "direct", args...)
	var server *runningCollector
	var socket string
	var c *net.UnixConn
	var received <-chan int
	switch path {
	case "forward-only":
		cmd.Args[1] = path
	case "healthy", "collector", "absent", "stalled":
		socket = socketPath(b)
		cmd.Args = slices.Insert(cmd.Args, 2, "--socket="+socket)
		if path == "collector" {
			server = startCollector(b, socket)
		} else if path != "absent" {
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
	reportUsage(b, "child", s.cmd.ProcessState)
	if server != nil {
		n := receivedSearches(b, server, socket)
		server.stop(b)
		reportUsage(b, "collector", server.cmd.ProcessState)
		if n < 0 || n > b.N+1001 {
			b.Fatalf("unexpected search count %d", n)
		}
		b.ReportMetric(float64(b.N+1001-n), "lost/run")
	} else if path == "absent" {
		b.ReportMetric(float64(b.N+1001), "lost/run")
	} else if c != nil {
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

// Use the operating system's wait status for each process we reap. CPU
// and peak memory cover its whole lifetime, including startup and warm-up.
func reportUsage(b *testing.B, name string, state *os.ProcessState) {
	cpu := (state.UserTime() + state.SystemTime()).Seconds()
	rss := float64(state.SysUsage().(*syscall.Rusage).Maxrss)
	if runtime.GOOS == "darwin" {
		rss /= 1024
	}
	b.ReportMetric(cpu, name+"-cpu-s")
	b.ReportMetric(rss, name+"-peak-KiB")
}

// A marker sent after the proxy exits fences the datagrams in the receiver
// queue. Count actual accepted searches independently of reported drops.
func receivedSearches(b *testing.B, server *runningCollector, socket string) int {
	c, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: socket, Net: "unixgram"})
	if err != nil {
		b.Fatal(err)
	}
	defer c.Close()
	deadline := time.Now().Add(3 * time.Second)
	if err := c.SetWriteDeadline(deadline); err != nil {
		b.Fatal(err)
	}
	// Minimal schema 3 packet with zero elapsed time and drops. Write it
	// directly so a full socket cannot silently drop the benchmark marker.
	const marker = "UCI\x03\x00\x00\x06\x03\x01\x01" + "\x00\x00\x00\x00\x00\x00\x00\x00" +
		"\x00\x00\x00\x00\x00\x00\x00\x00" + "markerendab"
	if _, err := c.Write([]byte(marker)); err != nil {
		b.Fatal(err)
	}
	for time.Now().Before(deadline) {
		body := server.scrape(b)
		if strings.Contains(body, `uci_searches_total{engine="marker"`) {
			// Scrape again after observing the marker. A collection in
			// progress could have read the target series before the marker.
			const prefix = `uci_searches_total{engine="unknown",game_type="unknown",mode="normal",outcome="completed",time_control="unknown",version="unknown"} `
			for line := range strings.Lines(server.scrape(b)) {
				if n, ok := strings.CutPrefix(line, prefix); ok {
					v, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
					if err != nil {
						b.Fatal(err)
					}
					return int(v)
				}
			}
			return 0
		}
		time.Sleep(time.Millisecond)
	}
	b.Fatal("collector did not process marker")
	return 0
}
