# Phase 1 forwarding baseline

The proxy added about **18 µs at p50 and 33 µs at p99** in two local
runs with an immediate reply. Both runs met the initial forwarding
targets on this machine. These are differences between percentiles of
separate runs. Individual moves can take longer.

## Reproduce

These commands apply to Phase 1 at commit `64fa16e`. In Phase 2, use
the [observer benchmarks](observer-benchmarks.md) to select the
forwarding-only path. The second pair reverses the order.

```sh
go test -run '^$' -bench '^BenchmarkRoundTrip$' -benchtime=100000x -benchmem ./cmd/uci-exporter
for mode in proxy direct; do
  go test -run '^$' -bench "^BenchmarkRoundTrip$/^$mode$" -benchtime=100000x -benchmem ./cmd/uci-exporter
done
```

The client starts a persistent fake engine directly or via the CLI
entry point in the test binary. Each exchange measures the interval
from writing `go` through reading and checking `bestmove e2e4`. The
first exchange includes process startup and is recorded separately.
Another 1,000 warm-up exchanges precede 100,000 timed exchanges.

## Results

Apple M1 Pro, 8 logical CPUs, macOS arm64, Darwin 27.0.0, Go 1.25.2.
The host had no imposed CPU limit or artificial load. All round-trip
columns are in microseconds. The first reply is in milliseconds.

| Run | Path | p50 (µs) | p99 (µs) | p99.9 (µs) | Max (µs) | First reply (ms) |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| 1 | Direct | 7.46 | 23.38 | 45.29 | 120.67 | 3.47 |
| 1 | Proxy | 25.75 | 56.75 | 82.00 | 206.46 | 7.82 |
| 2 | Proxy | 25.17 | 55.46 | 76.21 | 144.25 | 6.44 |
| 2 | Direct | 7.33 | 22.79 | 42.25 | 104.92 | 3.30 |

All 400,000 measured replies matched. At the measured median difference,
60 searches would add roughly 1.1 ms of forwarding time in aggregate.
An engine started once per game also pays the startup cost once.

This baseline excludes search computation, parsing, telemetry and CPU
contention experiments. The Go benchmark's allocation counters describe
the client process only. They cannot establish how much the proxy
subprocess allocates.

A separate in-process benchmark ran one million in-memory responses
through a single forwarding loop and reported 0 allocations per response
at benchmark precision. This amortizes the initial buffer allocation and
excludes OS pipes and the supervisor.

```sh
go test -run '^$' -bench '^BenchmarkForward$' -benchtime=1000000x -benchmem ./internal/proxy
```

The [implementation plan](implementation-plan.md) describes the follow-up
measurements.
