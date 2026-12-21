# v0.1 performance checks

The tested exporter was built from `92f7b85` with Go 1.25.2. Both modes
used the same unmodified binary. These are offline measurements on one
Linux arm64 machine. Clock-managed games assess whether the engine can
finish moves in time. Scripted exchanges isolate the additional delay
when there is almost no engine work.

## Scripted exchanges

Every one of the **1,632,000 timed replies** matched the expected bytes.
The proxy missed the [100 µs added p99 target](implementation-plan.md)
in all 12 comparisons. With CPU headroom, added p99.9 stayed below 1 ms.
Under continuous quota pressure, added p99.9 exceeded 24 ms.

Each range is the difference between proxied and direct percentiles
in two passes with opposite run orders. The differences describe
distributions and cannot bound the penalty on an individual move.
All three latency columns use microseconds. Misses count telemetry
only and include startup and warm-ups from both proxy passes.

| Background work | Reply and pacing | Added p50 | Added p99 | Added p99.9 | Missed / offered |
| --- | --- | ---: | ---: | ---: | ---: |
| None | Move only, continuous | 52.8–53.1 | 118–128 | 177–194 | 33 / 202,002 |
| None | Three updates, continuous | 44.3–50.2 | 114–130 | 155–192 | 18 / 202,002 |
| None | Three updates, 1 ms pause | 142.6–152.0 | 240–242 | 236–264 | 0 / 10,002 |
| CPU load | Move only, continuous | 64.2–67.1 | 185–216 | 24,089–24,286 | 213 / 202,002 |
| CPU load | Three updates, continuous | 62.1–62.7 | 221–230 | 24,272–24,344 | 70 / 202,002 |
| CPU load | Three updates, 1 ms pause | 95.7–103.5 | 203–213 | 221–602 | 0 / 10,002 |

The main container recorded throttling in all 656 measured quota periods
of the loaded continuous runs, including direct runs. The slowest direct
reply took 24.54 ms and the slowest proxied reply took 27.94 ms. A
slower path completes fewer exchanges per period, so the same periodic
stall can affect a larger fraction of its samples. The difference in
p99.9 alone cannot establish that the proxy caused a 24 ms pause.

No other scripted run recorded main-container throttling. The sidecar
recorded none throughout these tests. Earlier [pipe timing measurements](performance-investigation.md#where-the-paced-delay-went)
attributed most of the added mean delay to I/O and waking processes.
The [binary codec](codec-benchmarks.md) reduced receiver work. It
leaves the same number of pipe transfers in the path of each move.

## Clock-managed games

All eight games ended normally. A second replay using Python
`chess` 1.11.2 verified **491 legal timed moves**, seven draws by
threefold repetition and one checkmate. Neither side ran out of time.
The sidecar received all **245 proxied searches** and recorded
100,735,405 nodes, exactly the sum of the last node count reported
for each proxied search. These counts include only completed iterations
reported by the engine.

| Initial clock and increment per side | Background work | Opening | Timed moves | Proxied summaries | Lowest proxy clock before increment |
| --- | --- | --- | ---: | ---: | ---: |
| 3 s + 0 | None | Start | 145 | 72 / 72 | 955 ms |
| 15 s + 0 | CPU load | Start | 112 | 56 / 56 | 4,823 ms |
| 3 s + 100 ms | CPU load | 1. d4 d5 2. c4 e6 | 172 | 86 / 86 | 1,785 ms |
| 60 s + 0 | CPU load | 1. e4 e5 2. Nf3 Nc6 | 62 | 31 / 31 | 28,437 ms |

The [game data](phase-8-games.csv) show main-container
throttling in 1,889 of 1,890 periods across the six loaded games.
The sidecar recorded none.

Each game paired direct and proxied Miso at `51ee677`. The referee
sent the current six-field FEN on every turn to isolate the exporter
from move-history parsing. It sent both remaining clocks and both
increments in milliseconds via `go wtime … btime … winc … binc …`.
It charged the active clock from the write of `position` and `go`
through receipt of `bestmove`, applied the increment only after checking
for timeout, and validated moves using `github.com/notnil/chess` v1.10.0.
Games claimed eligible repetition and 50-move draws, with a safety cap
of 180 timed plies. The initial opening moves were untimed.

The referee and the engines were colocated. The trials exclude network
delay, game service overhead, move-history replay and bridge behavior.
The two sides searched different positions. Their remaining clocks
cannot measure proxy overhead or playing strength. These games are
a check for obvious failures under load, with limited coverage of
time scrambles. They cannot establish a latency guarantee.

### Low-clock follow-up

Eight additional [continuations under CPU load](phase-8-scramble.csv)
started from games 5 and 6 after 54 and 84 timed plies respectively.
Each position was played with both colors assigned to the proxy at
100 ms and 250 ms per side, with no increment. The referee replayed
the preceding moves before starting the clocks and applied the same
rules as above.

All eight ended by repetition. Independent replay verified 184 legal
moves. All 92 proxied searches arrived and the node totals matched.
The slowest proxied response took 10.85 ms and the lowest remaining
proxy clock was 90.37 ms. The main container recorded throttling in
56 of 57 measured periods including process startup.

At these clocks [Miso's time manager](https://github.com/paroxysmic/miso/blob/51ee677b32aca683e60de8c0590341f4a09fe6bd/src/lib/uci.c)
reduces its search budget to 1 µs after allowing for network delay.
Every reply reported depth zero. This exercise checks delivery during
very fast play. It says little about an engine spending its final
milliseconds in deep search.

## Reproduction and measurement details

The host ran Linux 6.18.65 on eight logical arm64 CPUs with no CPU
affinity. The client, engines and proxy shared a 500m CPU request and
two-CPU limit. The persistent `serve` sidecar requested 100m and had a
one-CPU limit. Both used 100 ms quota periods and a shared private
socket directory. The Unix datagram queue limit was ten. Each test
suite started with an empty registry. No game service or account
participated.

Build from `92f7b85` with the following commands. Build
[Miso](https://github.com/paroxysmic/miso/tree/51ee677b32aca683e60de8c0590341f4a09fe6bd)
using its pinned Alpine build stage and static link flags.

```sh
export GOOS=linux GOARCH=arm64 CGO_ENABLED=0
go build -trimpath -ldflags="-s -w" -o exporter ./cmd/uci-exporter
go build -trimpath -ldflags="-s -w" -o engine ./testdata/engine
```

The general-purpose [benchmark driver](../scripts/benchmark.py) runs
locally. The sidecar measurements used an external client driving the
built executables with the following procedure.

1. Start `./exporter serve --socket=events.sock --listen=127.0.0.1:19090`
   from the shared directory. Run each direct engine command on its own
   and prefix it with `./exporter proxy --socket=events.sock --engine=fake
   --version=test --` for the corresponding proxy path.
2. Use `./engine search` for bare moves. For updates, append the path
   to [search.uci](../testdata/search.uci). Keep one engine process
   per invocation. Time the first exchange including launch, then run
   1,000 more warm-ups. For the measured samples, time the write of
   `go` through receipt of the full expected response on a monotonic
   clock. Compare bytes outside the timer. Only one request is outstanding.
3. Run 100,000 exchanges continuously per pass. For the separate paced
   trials sleep 1 ms before each warm-up and each of 4,000 measured
   exchanges, outside the timer. Reverse the path order on the second
   pass. Compute nearest-rank percentiles for each invocation separately.
   With 4,000 samples, just four exceed the p99.9 rank.
4. For each game start two fresh copies of Miso, wrapping just one with
   the proxy and using `--engine=miso`. Complete `uci`, `ucinewgame` and
   `isready` before starting the clocks. Apply the opening from the game
   table without charging either player. Swap colors for the second game.
5. For loaded trials run two additional single-threaded workers in the
   **same quota** as the engines. One spins continuously, the other
   spins for 20 ms and sleeps for 80 ms. Start them one second before the
   loaded block and stop them at the end. The background workers alone
   demand roughly 1.2 CPUs. Only run this stress test in an isolated
   benchmark environment.
6. After the engines and proxy exit, send a distinct binary marker over
   the same socket. Wait for its count to increase and scrape again.
   Compare the change in the engine's completed-search counter to the
   expected number of summaries. This captures unreported losses at
   exit too. Exclude markers from the counts.

[Per-run timing data](phase-8-timing.csv) report the startup exchange
separately in `first_ns`. The main and sidecar fields are deltas of Linux
`cpu.stat` across the entire invocation, including setup and warm-ups.
The main counters include any load workers. A throttled period has one
or more quota stalls. Child CPU time and peak RSS are from the client's
wait status and can include reaped descendants. They cannot isolate the
proxy's own CPU or the simultaneous memory peak of the process tree.
The sidecar cgroup peaked at 9.46 MiB during the scripted suite.

## Local checks

On macOS arm64 the full test suite passed with and without race
detection. Miso passed the [optional smoke checks](validation.md#reproduce)
with a listener and with no listener. The forwarding and observation
microbenchmarks each recorded zero allocations over one million
iterations. These allocation counts do not measure scheduling delays.
