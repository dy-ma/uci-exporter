# Phase 3 delivery under collector failure

All **1,000,000 timed engine replies** matched the expected bytes.
The largest increase in p99 round-trip latency relative to direct pipes
was **55.8 µs**, with the listener reading normally. Both failure cases
remained below the initial 100 µs target on this machine.

## Measurements

Each cell shows run 1 / run 2 in microseconds. The second run reversed
the path order. Each path handled 100,000 timed exchanges per run.

| Path | p50 (µs) | p99 (µs) | p99.9 (µs) | Max (µs) |
| --- | ---: | ---: | ---: | ---: |
| Direct pipes | 7.04 / 7.17 | 18.83 / 19.67 | 26.33 / 28.54 | 74.04 / 57.21 |
| Proxy without delivery | 23.71 / 24.58 | 49.75 / 51.33 | 62.17 / 67.54 | 99.96 / 146.54 |
| Healthy listener | 37.79 / 37.71 | 72.63 / 75.46 | 90.88 / 93.25 | 236.79 / 127.83 |
| Absent listener | 33.92 / 33.67 | 59.50 / 59.29 | 81.38 / 77.54 | 227.67 / 124.04 |
| Stalled listener | 33.83 / 33.67 | 59.00 / 59.00 | 77.08 / 75.96 | 137.67 / 120.79 |

The harness counts datagrams independently, including the initial
exchange and 1,000 warm-ups. In each run the healthy listener received
all 101,001 datagrams. The stalled listener requested a 4 KiB receive
buffer and read nothing until the proxy exited. It retained 23 datagrams
and lost 100,978. With no listener, all telemetry was lost by design.

These results show measurable delivery overhead even with a nonblocking
queue. Differences between percentiles describe separate samples. They
cannot guarantee a maximum delay per move. The healthy receiver only
counts datagrams. Prometheus aggregation, CPU contention and real-engine
workloads remain unmeasured.

## Reproduce

Measurements used an Apple M1 Pro, 8 logical CPUs, macOS arm64 and
Go 1.25.2 without synthetic CPU load. Each persistent fake engine sends
[three info lines and a move](../testdata/search.uci) in a single burst.
Time starts at the client write and ends after checking the full reply.

```sh
go test -run '^$' -bench '^BenchmarkInfoRoundTrip$/(direct|proxy|healthy|absent|stalled)$' -benchtime=100000x ./cmd/uci-exporter
for mode in stalled absent healthy proxy direct; do
  go test -run '^$' -bench "^BenchmarkInfoRoundTrip$/^$mode$" -benchtime=100000x ./cmd/uci-exporter
done
```

For deterministic failure checks, run `go test -race ./internal/ipc`.
The barrier test holds a sender in flight with a one-entry queue while
the observer completes 100 searches. Other tests exercise full kernel
buffers, path removal, listener replacement and loss reporting.
