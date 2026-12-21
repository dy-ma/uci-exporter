# Phase 7 telemetry format comparison

The proxy now sends [binary schema 2](design.md#binary-schema-2) on
its existing Unix datagram socket. Upgrade `serve` first so it can
read both the old and new formats. The CLI, UCI stream, queue capacity,
nonblocking send policy and Prometheus contract are unchanged.

**The main benefit was fewer missed measurements under sustained
traffic.** With the binary format, the sidecar used 38% less CPU time
than with the original JSON over the same number of offered searches.
The end-to-end test showed no improvement in move latency.

## A single completed search

The same event used 25 ms of observed time, depth 3, 8,318 nodes and
20 ms of reported time. These are medians of three Linux arm64 runs of
50,000 operations each. The encoding benchmark reuses its output buffer.

| Format | Bytes sent | Decode time | Allocations per decode | Bytes allocated per decode |
| --- | ---: | ---: | ---: | ---: |
| Original JSON | 157 | 36.20 µs | 139 | 6,832 |
| Optimized JSON | 157 | 9.01 µs | 14 | 656 |
| Binary | 58 | 0.23 µs | 2 | 40 |

Encoding took 852 ns for JSON and 25 ns for binary, both with zero
allocations per operation. Binary decoding copies the two labels into
one owned string and stores any numeric observations together.

The optimized JSON alternative is benchmark-only. It decodes into
a struct, validates the values and re-encodes to check for an exact
match with the old sender's canonical output. Other spellings fall
back to the original strict reader. This retains duplicate-key,
required-field and null checks. Production uses the original reader
for legacy JSON and the binary decoder for new packets.

```sh
go test -run '^$' -bench '^BenchmarkCodec$' -benchtime=50000x -count=3 -benchmem ./internal/ipc
go test -run '^$' -fuzz '^FuzzBinary$' -fuzztime=15s ./internal/ipc
```

## End-to-end delivery

All 624,000 timed replies matched the scripted engine byte for byte.
Each sustained pass measured 100,000 searches per format. The table
combines the two passes for loss and sidecar CPU time. The p99 range
shows the two client round-trip percentiles, including direct pipe,
proxy and engine time.

| Format | Missed / offered | Sidecar CPU seconds | Round-trip p99 |
| --- | ---: | ---: | ---: |
| Original JSON | 39,525 / 202,002 | 15.25 | 186–191 µs |
| Optimized JSON | 73 / 202,002 | 11.31 | 173–177 µs |
| Binary | 6 / 202,002 | 9.40 | 203–212 µs |

The original JSON receiver hit its CPU limit in 67 of 161 periods.
Neither alternative hit it. The binary runs had slightly higher
burst p99 and lower request rates than either JSON variant. This
closed-loop workload issues the next request after each reply, so
arrival rates can affect observed loss. Two passes cannot establish
a causal latency difference or a loss guarantee.

For paced runs, a 1 ms pause preceded each warm-up and timed request.
Each pass measured 4,000 searches per format. All three paths received
all 10,002 offered summaries each. Binary p99 was 480–482 µs, compared
with 465–476 µs for the original JSON. This experiment has no direct
baseline. The [100 µs added p99 target](performance-investigation.md)
remains open.

## Test conditions

The [12 runs](phase-7-results.csv) used Go 1.25.2, Linux 6.18.65 arm64
and eight logical CPUs. The main container had a two-CPU limit and
the sidecar a one-CPU limit. The Unix datagram queue setting was ten.
The CLI test binary used the [three-update fixture](../testdata/search.uci)
and the Phase 6 marker and counter procedure. Run JSON, optimized JSON
and binary in order, then reverse the order. Do this for each workload.

A temporary Go build overlay selected the sender from `ee43f9e` for the
two JSON variants. One persistent receiver processed both original JSON
and binary. A second receiver in the same sidecar processed optimized
JSON. Only one was active per run. Both used loopback HTTP. The sidecar
CPU deltas include the idle receiver and setup. The counts include
startup and 1,000 warm-ups per pass, excluding Go's calibration.
A post-exit marker on the same socket established when to scrape the
received count. The Miso smoke test also passed with the binary sender.
