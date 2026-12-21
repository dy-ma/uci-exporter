# Phase 6 performance investigation

**Keep the sidecar and the default Go scheduler settings.** A larger CPU
budget for the engine and proxy helped most during bursts. The 100 µs
added p99 goal remains open. There is no per-move latency guarantee.

## CPU limits and scheduling

The [64 timing runs](phase-6-results.csv) compare Linux arm64 containers.
The main container ran the client, engine and optional proxy. It requested
half a CPU and had a limit of one or two CPUs. A persistent collector
sidecar had its own one-CPU limit. Neither used dedicated cores.
Only the proxy changed `GOMAXPROCS`. The default here was two.

Each scripted exchange returned three updates and a move. Each cell
spans two runs in opposite path orders. Added p99 subtracts the direct
pipe p99 for the same CPU limit, workload and order. The p99.9 column
gives the full round trip. Comparing percentiles cannot bound the delay
of any single move.

### Back-to-back replies

| Main CPU limit | Proxy GOMAXPROCS | Added p99 (µs) | Round-trip p99.9 (ms) | Missed / offered |
| ---: | ---: | ---: | ---: | ---: |
| 1 | 2 | 189–190 | 25.28–26.90 | 12,541 / 52,002 |
| 2 | 2 | 109–117 | 0.31–0.33 | 8,834 / 52,002 |
| 1 | 1 | 394–400 | 0.59–0.82 | 74 / 52,002 |
| 2 | 1 | 387–414 | 0.64–0.70 | 92 / 52,002 |

At the default Go setting, raising the main limit eliminated recorded
main-container throttling in these trials (67 of 69 periods with one CPU,
zero of 46 with two). The sidecar hit its own quota in 18 periods at the
higher rate. A throttled period means at least one throttle event during
a 100 ms interval. The counters cannot identify the cause of an individual
outlier or distinguish send failures from queue overflows.

With one Go execution slot, the full proxy took about 5.5 voluntary and
involuntary context switches per exchange, versus 2.3–2.4 with two.
It delivered fewer requests per second. Lower loss under that lighter
arrival rate came with a worse median and p99.

### Replies with 1 ms pauses

At the default Go setting, the full exporter added 228–233 µs at p99
with one CPU and 226–233 µs with two. Forwarding alone added 232–239 µs
across the two limits. No proxied paced run experienced throttling.
All 40,008 offered summaries arrived, including warm-ups.
With `GOMAXPROCS=1` the full path added 309–318 µs.

The proxy averaged about seven read and write syscalls per paced exchange,
including retries. Forwarding alone took about seven context switches,
compared with eight for the full path. Extra processing also changes
how often the processes wake and which CPU runs them. Subtracting
independent percentiles cannot isolate the cost of a parser or a send.

### Where the paced delay went

In a separate one-CPU diagnostic, the [per-stage measurements](phase-6-handoffs.csv)
put about **90% of added mean latency** between the start of a write
in one process and completion of the matching read in another.
The direct path has two such intervals and the proxy path has four.
These intervals include I/O, wake-ups and scheduling. They cannot
separate kernel time from runtime delays or CPU frequency changes.

| Mean time, µs | Direct first | Direct last |
| --- | ---: | ---: |
| Direct round trip | 127.4 | 142.3 |
| Full round trip | 287.3 | 289.7 |
| Added round trip | 159.9 | 147.3 |
| Increase in time across pipe boundaries | 144.4 | 133.1 |
| Proxy processing between reads and writes | 15.4 | 14.7 |

For each process, take Linux monotonic timestamps immediately around
its part of the exchange. Pair by sequence number with only one
request outstanding and check chronological order. Keep timestamps
in memory until shutdown. Subtract direct mean transfer time from
the full path's mean transfer time and divide by the difference in
mean round trips. These are means from instrumented runs, separate
from the percentile comparisons. Clock reads also cost time.

This control ran 3,000 measured paced exchanges or 10,000 immediate
exchanges per path and pass. The CSV's tail averages use the same
set of whole exchanges at or above each run's p99 for every stage.
`handoffs` sums transfer intervals, and `inside_proxy` sums both
processing intervals. Neither includes the scripted engine's own
processing.

## Longer engine searches

Miso at `51ee677` completed 256 timed searches. Each test ran four
cycles of the positions below after one unmeasured endgame search.
The client issued `ucinewgame`, set the position and waited for
`readyok` before timing `go depth` through receipt of `bestmove`.
Each position produced the same move and final node count across all
paths. The collector received all 136 offered summaries, including
warm-ups.

| Position | Requested depth | Move | Nodes |
| --- | ---: | --- | ---: |
| Start | 5 | g1f3 | 1,399,346 |
| After 1. e4 e5 2. Nf3 Nc6 | 5 | f1b5 | 1,433,190 |
| After 1. d4 d5 2. c4 c5 | 5 | b1c3 | 303,741 |
| Rook ending | 7 | b4c4 | 500,426 |

Use `position startpos` for the first and `position fen` with these
strings for the others.

```text
r1bqkbnr/pppp1ppp/2n5/4p3/4P3/5N2/PPPP1PPP/RNBQKB1R w KQkq - 2 3
rnbqkbnr/pp2pppp/8/2pp4/2PP4/8/PP2PPPP/RNBQKBNR w KQkq c6 0 3
8/2p5/3p4/KP5r/1R3p1k/8/4P1P1/8 w - - 0 1
```

Throughput is total nodes divided by total client round-trip seconds
across the same 16 searches. At the default Go setting the full proxy
ranged from 0.44% below to 0.07% above direct throughput across the
four matched comparisons. During these runs the proxy itself used
about 2.1–2.3 ms of CPU per search including its share of startup.
CPU time is distinct from delay added to the client round trip.
The main container recorded 14 throttled periods out of 126 at one CPU
and none out of 127 at two. Four positions and two passes do not
establish a worst case for clock-managed games.

## Profiles and traces

The profiling job ran separately under a one-CPU main limit. It used
50,000 immediate and 6,000 paced exchanges per proxy CPU profile.
The collector profile covered the entire diagnostic job. Cumulative
percentages include callees, so overlapping entries cannot be added.

- With full delivery, the low-level syscall entry point accounted for
  65% of sampled proxy CPU during sustained traffic and 54% with pauses.
  During sustained traffic, sending a datagram accounted for about 23%
  cumulatively, UCI parsing 7.5% and JSON encoding 6.2%.
- On the collector, validating and decoding an event accounted for
  68% of sampled CPU, compared with 4.6% for recording metrics.
  The decoder checks individual keys and values, including duplicate
  keys and nulls. Preserve those checks in any future optimization.
- Four separate proxy traces covered forwarding alone and full delivery
  with both workloads. Each contained 10,000 immediate or 2,000 paced
  exchanges plus warm-up. No GC stop occurred in these traces. This
  observation cannot rule out pauses in longer runs.
- From the Go runtime marking the engine-output goroutine runnable to it
  running, p99 was 1.2 µs under sustained full delivery and 2.0 µs with
  pauses. For the sender it was 32.6 and 49.0 µs. Sender wake-up delay
  is asynchronous. These intervals exclude time before the runtime
  detects readable data, including Linux scheduling and I/O waits.

The isolated receiver benchmark took 38.8–39.4 µs with 139 allocations
and 6,832 bytes per full event on this host. These allocations occur in
the collector. Reducing that cost is a candidate for improving burst
capacity. Measure receipt again before attributing any specific share
of lost events to decoding.

## Reproduction notes

Use Go 1.25.2 and Linux arm64. This run used kernel 6.18.65, eight
logical CPUs, no affinity, a 100 ms quota period, a Unix datagram queue
limit of ten and no added load generators. The CPU limits were tested
sequentially, first one then two. Within each workload run direct,
forward-only, observation with delivery disabled, full delivery,
full delivery with one Go execution slot, then forwarding alone with
one slot. Repeat in reverse. For Miso, omit observation alone and
single-slot forwarding. Do not change the engine's Go settings when
changing the proxy's.

The harness used the [Phase 5 benchmarks](validation.md) at `ff35518`
with temporary Go build overlays. Run each path in its own process.
Use 25,000 measured exchanges for sustained traffic and 4,000 for
paced traffic, after startup and 1,000 warm-ups. The paced path sleeps
1 ms before every warm-up and timed exchange, outside the latency
timer. The shorter series support diagnosis and do not replace the
100,000-exchange release checks. Each p99.9 estimate in the paced
runs depends on just a handful of observations.

The collector remains up between runs. Capture the count before each
run and after a post-exit marker is processed. Include warm-ups in
the loss totals. Exclude Go's calibration from latency and delivery
counts. Read each container's `cpu.stat` before and after the full
invocation, including calibration. Read the proxy's own
`getrusage(RUSAGE_SELF)` and `/proc/self/io` at shutdown. The latter
counts read and write calls, including retries and startup, and does
not cover every syscall. These per-process counters exclude Miso.

In the CSV, `proxy` means observation alone and `collector` means the
full path. `main_*` and `sidecar_*` are cgroup deltas. `user_us` and
`system_us` belong to the proxy. `voluntary` and `involuntary` are
context switches. Timing columns use nanoseconds unless labeled
otherwise. Blank cells are inapplicable.

To check the current binary decoder separately, run the allocation
benchmark with minimal and full search events. The original JSON
benchmark is available as `BenchmarkDecode` at commit `ee43f9e`.

```sh
go test -run '^$' -bench '^BenchmarkCodec$/^decode$' -benchmem ./internal/ipc
```
