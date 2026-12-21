package main

import (
	"bytes"
	"io"
	"slices"
	"testing"
	"time"
)

// BenchmarkRoundTrip uses a persistent engine. Use -benchtime=100000x
// for tail measurements. No search work or startup is timed.
func BenchmarkRoundTrip(b *testing.B) {
	b.Run("direct", func(b *testing.B) { roundTrip(b, false) })
	b.Run("proxy", func(b *testing.B) { roundTrip(b, true) })
}

func roundTrip(b *testing.B, proxied bool) {
	startup := time.Now()
	s := start(b, proxied, "search")
	request := []byte("go\n")
	want := []byte("bestmove e2e4\n")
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
