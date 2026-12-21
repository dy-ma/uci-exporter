# uci-exporter

A Prometheus exporter in development for chess engines that speak the
[Universal Chess Interface (UCI)](https://backscattering.de/chess/uci/).

The goal is to measure how an engine searches during real games. A user
should be able to point an existing chess client at a wrapper and keep
using their engine unchanged.

**Status** — Phase 3 forwards the UCI exchange and can send search
summaries to a local Unix datagram socket. The collector and Prometheus
endpoint are still planned.

## Run the proxy

Build with Go 1.25 or later on Linux or macOS. Pass the engine executable
and its arguments after `--`.

```sh
go build -o uci-exporter ./cmd/uci-exporter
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

## Send search summaries

Point the proxy at a Unix datagram listener in a private directory. Pass
all exporter flags before `--`. Without flags, the proxy continues to
observe searches locally and discards the summaries.

```sh
./uci-exporter proxy --socket=/run/uci-exporter/events.sock \
  --engine=miso --version=51ee677 -- /path/to/engine
```

The listener owns the socket. It can start late or restart while the
engine is playing. The proxy drops measurements when delivery fails
and never waits for a receiver on shutdown. See the
[message format and loss accounting](docs/design.md#delivery-and-loss).

The optional labels each default to `unknown` and accept 1–64 bytes of
UTF-8. Both require `--socket` when specified. Use a filesystem path
up to 103 bytes on macOS or 107 on Linux. Paths beginning with `@`
are unsupported. Invalid flags fail before the engine starts.

## Development

```sh
go vet ./...
go test ./...
go test -race ./...
go test -fuzz '^FuzzChunking$' -fuzztime=15s ./internal/uci
```

The [delivery benchmarks](docs/delivery-benchmarks.md) cover healthy,
absent and stalled receivers. Earlier measurements isolate
[search observation](docs/observer-benchmarks.md) and
[forwarding](docs/forwarding-baseline.md).

Start with the [design brief](docs/design-brief.md) for the measurement
that motivated the project. The [v0.1 design](docs/design.md) describes
how the proxy protects gameplay and what the metrics mean. The
[implementation plan](docs/implementation-plan.md) breaks the work into
reviewable changes and defines how to measure overhead.
