# uci-exporter

A Prometheus exporter in development for chess engines that speak the
[Universal Chess Interface (UCI)](https://backscattering.de/chess/uci/).

The goal is to measure how an engine searches during real games. A user
should be able to point an existing chess client at a wrapper and keep
using their engine unchanged.

**Status** — Phase 1 implements byte forwarding and engine lifecycle
management. Search parsing, telemetry delivery and the Prometheus endpoint
are still planned.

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

## Development

```sh
go vet ./...
go test ./...
go test -race ./...
```

See the [forwarding baseline](docs/forwarding-baseline.md) for the
benchmark command, results and limitations.

Start with the [design brief](docs/design-brief.md) for the measurement
that motivated the project. The [v0.1 design](docs/design.md) describes
how the proxy protects gameplay and what the metrics mean. The
[implementation plan](docs/implementation-plan.md) breaks the work into
reviewable changes and defines how to measure overhead.
