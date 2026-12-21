# Phase 5 validation

**The functional checks passed. The latency target remains open.**
Miso and Stockfish completed searches with and without a collector.
All 4.8 million timed fake-engine replies matched the expected bytes.
The full collector met the 100 µs added p99 target in two of four
unloaded comparisons and none of the four contended comparisons.
Do not promise a latency bound for v0.1.

## Real engines

The [opt-in smoke tests](../cmd/uci-exporter/real_engine_test.go)
launched each engine through the proxy twice, once with a live collector
and once with no listener at the configured socket. Both engines passed
the UCI and readiness handshakes, returned legal opening moves and shut
down cleanly. The test requests one thread when the engine advertises
the option and runs `go depth 4` from the starting position.

| Engine | Reply | Reported depth | Nodes | Reported time |
| --- | --- | ---: | ---: | ---: |
| [Miso 51ee677](https://github.com/paroxysmic/miso/commit/51ee677b32aca683e60de8c0590341f4a09fe6bd) | g1f3 | 3 | 57,820 | 7 ms |
| Stockfish 19, Homebrew arm64 bottle | e2e4 | 4 | 1,262 | 4 ms |

These are individual observations. The test independently reads the last
primary `info` values for each search and checks the corresponding scrape
before quitting. It checks that observed wall time is positive and fits
within the client's round trip. Miso numbers its first iteration zero.
The exporter preserves that reported depth.

## Cost per exchange

The [48-run CSV](phase-5-results.csv) covers two workloads, two path
orders and two CPU conditions. Each cell below gives the minimum and
maximum increase in p99 across the four matched comparisons, in µs.
For each comparison subtract the direct-pipe percentile for the same
workload, order and CPU condition.

| Path | No added load | Eight CPU workers |
| --- | ---: | ---: |
| Forwarding only | 20.9–76.6 | 55.5–82.2 |
| Forwarding and observation | 28.5–44.5 | 81.6–130.8 |
| Full collector | 52.3–129.0 | 162.8–234.3 |
| Absent listener | 35.2–62.1 | 102.5–251.8 |
| Stalled listener | 38.3–66.6 | 107.9–164.7 |

For the full collector, added p50 was 33.8–37.4 µs without load and
20.4–66.5 µs under contention. Six of eight comparisons met the 50 µs
median target. All eight met the 1 ms added p99.9 target, with a largest
increase of 914 µs. Independent percentile differences can be negative.
They do not cap individual delays. The slowest full-collector round trip
was 26.8 ms. Across all paths the largest was 58.4 ms with an absent
listener.

Each delivery run offers 101,001 summaries including startup and warm-up.
The collector received all 404,004 without load and missed 4,133 of
404,004 (1.02%) under contention. The benchmark sends a marker after
proxy exit, waits to see it on `/metrics`, then reads the search count
again. It compares that count with expected searches independently of
the proxy's loss counter. This includes any final summaries lost on exit.
No listener means all measurements are lost by construction. The stalled
listener requested a 4 KiB receive buffer and retained only 23–29 events
per run when drained after proxy exit.

## Interpreting the results

The machine was an Apple M1 Pro with eight logical CPUs, 16 GiB RAM,
macOS arm64 (Darwin 27.0.0) and Go 1.25.2. No CPU quota or affinity
was set. Unloaded runs had no deliberate competing work. Contended
runs added eight independent busy Python processes at normal priority.
These are sustained immediate replies with no think time. The loss rates
and delays are specific to this workload and host.

The proxy and observer each reported 0 allocations per operation in
the isolated forwarding and search microbenchmarks. The forwarding test
amortizes one buffer over a million reads. This does not measure heap
allocations across the whole subprocess.

Two separate diagnostic runs used a temporary Go build overlay to trace
the proxy and CPU-profile the collector during 50,000 timed exchanges
with three updates. They are excluded from the CSV. Each proxy trace
showed one GC cycle. Its longest stop-the-world GC phase took about
79 µs unloaded and 725 µs contended. An occasional pause can affect an
individual reply. One cycle alone cannot explain a sustained increase
across the slowest 1% of exchanges.

The collector profiles attributed about 76% and 72% of sampled CPU
to receiving datagrams and polling the OS, and about 10% and 14% to
decoding. The proxy scheduler profiles mostly attributed runnable delay
to the worker woken by a nonblocking queue offer. This delay measures
how long the worker was runnable before it ran. The forwarding goroutine
returned from the offer without waiting for space.
The profiles suggest testing CPU headroom and wake-up costs first.
They do not identify the cause of any one outlier.

## Reproduce

Build Miso from the pinned revision in a separate checkout with
`make main`. Provide absolute executable paths. Absent environment
variables skip the corresponding engine. The tests need no account.

```sh
UCI_TEST_MISO=/path/to/miso/main UCI_TEST_STOCKFISH=/path/to/stockfish \
  go test -count=1 -v -run '^TestRealEngine$' ./cmd/uci-exporter
go test -run '^$' -bench 'Benchmark(Forward|Search)$' -benchtime=1000000x -benchmem ./internal/proxy ./internal/uci
python3 scripts/benchmark.py --workers 8 > results.csv
```

The driver uses Python 3 and Go. Omit `--workers` for unloaded runs only.
The full command deliberately occupies eight CPUs during the second
half. Use a host with at least eight logical CPUs. Keep timing runs out
of shared CI. Run from the repository root.

Each path starts a persistent scripted engine and times the client write
of `go` through validation of the full reply. The two workloads return
only a move or [three updates and a move](../testdata/search.uci).
Each uses the first reply for startup timing, 1,000 additional warm-ups
and 100,000 measured exchanges. The second pass reverses path order.
The CLI runs via the Go test entry point. The collector aggregates
throughout the timed interval and is scraped afterward. Concurrent
scrapes are covered by the [functional checks](collector-checks.md).

In the CSV, `proxy` means observation with delivery disabled.
`us/first` includes proxy and engine launch where applicable, with the
collector already started. Latency columns are nanoseconds. CPU seconds
and peak RSS in KiB come from the OS wait status over each process's
lifetime, including startup and warm-up. The child is the engine for
direct runs and the proxy otherwise. Its accounting can include reaped
descendants. These figures do not isolate proxy CPU or describe a
simultaneous process-tree memory peak. Empty fields are inapplicable.

Linux amd64 and arm64 static builds and test binaries cross-compiled.
The runtime and performance results here are macOS-only.
