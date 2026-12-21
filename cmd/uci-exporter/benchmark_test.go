package main

import (
	"bytes"
	"io"
	"os"
	"slices"
	"testing"
	"time"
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
	for _, path := range []string{"direct", "forward-only", "proxy"} {
		b.Run(path, func(b *testing.B) { roundTrip(b, path, want, args...) })
	}
}

func roundTrip(b *testing.B, path string, want []byte, args ...string) {
	startup := time.Now()
	cmd := command(b, path != "direct", args...)
	if path == "forward-only" {
		cmd.Args[1] = path
	}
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
	slices.Sort(samples)
	b.ReportMetric(float64(first.Microseconds()), "us/first")
	b.ReportMetric(float64(samples[(b.N-1)/2].Nanoseconds()), "ns/p50")
	b.ReportMetric(float64(samples[b.N-1-b.N/100].Nanoseconds()), "ns/p99")
	b.ReportMetric(float64(samples[b.N-1-b.N/1000].Nanoseconds()), "ns/p99.9")
	b.ReportMetric(float64(samples[b.N-1].Nanoseconds()), "ns/max")
}
