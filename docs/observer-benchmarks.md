# Phase 2 search observation

For a search with three `info` updates, the proxy added **32 µs at p99**
relative to direct pipes in both runs. The full proxy stayed within the
initial 100 µs target on this host. Results varied enough between runs
that the pipe timings alone cannot isolate the cost of parsing.

An in-process benchmark of one million searches measured **541 ns per
search** and reported **0 allocations per search** at benchmark precision.
It includes parsing, timing and a callback checking the final node count.
It excludes pipe I/O, engine work, IPC and Prometheus.

## Method

Use a persistent fake engine and the same client for all three paths.
The test binary provides a forwarding-only mode. The normal proxy runs
the observer and discards summaries. One workload replies immediately
with `bestmove e2e4`. The other writes the [design example](../testdata/search.uci)
in a single burst. The client checks the complete response on each
exchange. All 1.2 million measured exchanges matched.

The table gives round-trip times in microseconds from writing `go` to
checking the full response. Each cell shows the first and second runs,
with the path order reversed for the second. Each run excludes the
first exchange and 1,000 warm-ups, then measures 100,000 exchanges per
path and workload.

| Reply | Path | p50 (µs) | p99 (µs) | p99.9 (µs) | Max (µs) |
| --- | --- | ---: | ---: | ---: | ---: |
| Move only | Direct | 7.46 / 7.00 | 21.46 / 18.54 | 34.33 / 25.08 | 85.54 / 87.54 |
| Move only | Forwarding only | 28.08 / 24.04 | 59.75 / 50.08 | 85.00 / 70.08 | 379.33 / 136.25 |
| Move only | Proxy | 23.83 / 24.79 | 50.17 / 51.71 | 66.46 / 66.42 | 502.08 / 214.42 |
| Three updates and move | Direct | 7.29 / 7.00 | 19.63 / 18.50 | 27.25 / 25.46 | 62.29 / 56.25 |
| Three updates and move | Forwarding only | 24.71 / 26.71 | 51.29 / 54.96 | 68.75 / 73.25 | 618.42 / 191.54 |
| Three updates and move | Proxy | 25.25 / 23.83 | 51.92 / 50.50 | 67.67 / 64.92 | 155.08 / 107.75 |

Host hardware was an Apple M1 Pro with 8 logical CPUs running macOS
arm64 and Go 1.25.2. No artificial CPU load or quota was imposed.
The differences between percentiles apply to these samples. A slow
individual move can exceed them. Contended hosts, real engines and
telemetry delivery remain to be measured.

## Reproduce

These commands apply to Phase 2 at commit `4b61456`. Later revisions
also include the [delivery benchmarks](delivery-benchmarks.md).

```sh
go test -run '^$' -bench 'RoundTrip$' -benchtime=100000x -benchmem ./cmd/uci-exporter
for mode in proxy forward-only direct; do
  go test -run '^$' -bench "RoundTrip$/^$mode$" -benchtime=100000x -benchmem ./cmd/uci-exporter
done
go test -run '^$' -bench '^BenchmarkSearch$' -benchtime=1000000x -benchmem ./internal/uci
```

Only the last command measures allocations inside the observer. The
subprocess benchmarks report allocations in the client.
