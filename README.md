# uci-exporter

A Prometheus exporter for chess engines that speak the
[Universal Chess Interface (UCI)](https://backscattering.de/chess/uci/).

Measure search depth, nodes and elapsed time without modifying your
engine or chess client. One executable runs in two modes. `proxy` sits
between the client and engine. `serve` collects search summaries and
exposes Prometheus metrics across games.

## Install

Download the [v0.1.0 release](https://github.com/dy-ma/uci-exporter/releases/tag/v0.1.0)
for Linux (amd64 or arm64) or macOS (Apple silicon). Verify the file
against `SHA256SUMS`, rename it to `uci-exporter` and run
`chmod +x uci-exporter`. The binaries are unsigned.

To build from source with Go 1.25 or later, run the following command
from the repository root on Linux or macOS.

```sh
go build -o uci-exporter ./cmd/uci-exporter
```

## Timing considerations

The [validation runs](docs/release-validation.md) preserved every
scripted reply and completed eight offline Miso games and eight
low-clock continuations without a timeout. The proxy missed the
100 µs added p99 target. Under sustained CPU throttling the gap at
p99.9 reached 24 ms. Leave CPU headroom for the engine and proxy,
and test your own time controls before using the exporter in
competitive games.

## Run the proxy

Pass the engine executable and its arguments after `--`.

```sh
./uci-exporter proxy -- /path/to/engine
```

For a quick offline check, the bundled test engine replies to `go` with
`bestmove e2e4`.

```sh
go build -o ./uci-test-engine ./testdata/engine
printf 'go\nquit\n' | ./uci-exporter proxy -- ./uci-test-engine search
```

The proxy forwards stdin and stdout as raw bytes and passes stderr
through to the client. Closing stdin lets the engine finish responding.
If the engine is unresponsive, close both pipes or send the proxy SIGTERM.
The proxy manages the direct child only.

## Collect and scrape search metrics

Start one collector in a terminal and leave it running across games.
Choose a private directory trusted by the collector and its proxies.
The default HTTP address is `127.0.0.1:9090`. Override it with
`--listen` if that port is busy.

```sh
mkdir -p -m 700 .uci-run
./uci-exporter serve --socket="$PWD/.uci-run/events.sock"
```

From the same directory in another terminal, start the proxy with the
test engine built above. Enter `go` and leave it running for the scrape.

```sh
./uci-exporter proxy --socket="$PWD/.uci-run/events.sock" \
  --engine=fixture --version=dev -- ./uci-test-engine search testdata/search.uci
```

Open [the metrics endpoint](http://127.0.0.1:9090/metrics) or run
`curl -fsS http://127.0.0.1:9090/metrics`. It starts empty. One fixture
search should add 8,318 nodes, depth 3 and 0.020 reported seconds.
Enter `quit` in the proxy terminal. The counters remain until the
collector restarts.

For a real client, replace the test engine and its arguments after
`--` with the engine command. Use the same absolute socket path in both
processes. Without exporter flags the proxy discards its summaries.

The collector refuses to overwrite an existing path. A normal shutdown
removes its socket. After a crash, verify the listener is gone before
removing a stale socket or choose a fresh path. The proxy tolerates a
missing listener and resumes sending when one appears.

Use the same build for `proxy` and `serve`. The socket carries only
[binary search summaries](docs/design.md#binary-schema-3). The receiver
discards packets with an unsupported schema. See the
[format comparison](docs/codec-benchmarks.md).

Delivery is best effort. The proxy never waits to flush on exit, so
aborted searches in particular can be undercounted. The collector keeps
up to 256 distinct combinations of the four proxy labels per run. See the
[metric contract](docs/design.md#prometheus-contract) and
[collector checks](docs/collector-checks.md).

The optional labels each default to `unknown` and accept 1–64 bytes of
UTF-8. Each requires `--socket` when specified. Use a filesystem path
up to 103 bytes on macOS or 107 on Linux. Paths beginning with `@`
are unsupported. Invalid flags fail before the engine starts.

## Game context and clocks

Build from source for these features. The v0.1.0 release uses an older
socket format. Upgrade the proxy and collector together between games.
Mixed versions discard each other's summaries.

If your client knows the game speed and starting clock, pass them when
it launches the proxy.

```sh
./uci-exporter proxy --socket="$PWD/.uci-run/events.sock" \
  --engine=miso --version=v1 --game-type=blitz --time-control=3+2 -- /path/to/miso
```

Every metric carries `engine`, `version`, `game_type` and `time_control`.
These values stay fixed for the life of the proxy. If one process plays
several time controls, launch a new proxy when the settings change or
leave those flags unset. Use a small set of stable values. Avoid game
IDs, player names and live clock readings in labels.

The proxy observes both clocks and the moving side's increment from
`go` when the preceding position identifies the turn. It converts
milliseconds to seconds. It records fixed `movetime`, depth and node
limits separately from the engine's results. A missing field contributes
no sample. For example, `go movetime 60000` requests 60 seconds of work
and tells us nothing about either player's remaining clock.

To find the fraction of completed clocked searches that began with
10 seconds or less remaining, group the histogram by starting clock.

```promql
sum by (engine, version, game_type, time_control) (
  rate(uci_search_clock_seconds_bucket{le="10"}[5m])
) / (
  sum by (engine, version, game_type, time_control) (
    rate(uci_search_clock_seconds_count[5m])
  ) > 0
)
```

Histograms summarize searches across games. They cannot reconstruct
an individual game's clock history. Older series lack both game labels.
Use `game_type=~".*"` and `time_control=~".*"` to include them.

## Development

```sh
go vet ./...
go test ./...
go test -race ./...
go test -fuzz '^FuzzChunking$' -fuzztime=15s ./internal/uci
go test -fuzz '^FuzzBinary$' -fuzztime=15s ./internal/ipc
```

To run the optional engine checks, set one or both paths to local
executables. The tests use a fixed opening position and loopback HTTP.

```sh
UCI_TEST_MISO=/path/to/miso UCI_TEST_STOCKFISH=/path/to/stockfish \
  go test -count=1 -run '^TestRealEngine$' -v ./cmd/uci-exporter
```

The [benchmark driver](scripts/benchmark.py) measures direct pipes,
forwarding, observation, the full collector and receiver failures.
See [reproduction instructions](docs/validation.md#reproduce) for
the optional CPU load and [raw results](docs/phase-5-results.csv).
The earlier [delivery benchmarks](docs/delivery-benchmarks.md) cover healthy,
absent and stalled receivers. Earlier measurements isolate
[search observation](docs/observer-benchmarks.md) and
[forwarding](docs/forwarding-baseline.md).

Start with the [design brief](docs/design-brief.md) for the measurement
that motivated the project. The [v0.1 design](docs/design.md) describes
how the proxy protects gameplay and what the metrics mean. The
[implementation plan](docs/implementation-plan.md) breaks the work into
reviewable changes and defines how to measure overhead.
