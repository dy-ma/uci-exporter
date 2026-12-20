# Measuring chess engine searches

## What we want to learn

How deep does the engine search? How much time and work does it spend on
each move? How do these change with a new engine version? Keep the tool
useful for any UCI client, from a desktop GUI to a tournament runner.
Account ratings, opponents and game results belong to a separate integration.

## Why observe the protocol

[lichess-bot](https://github.com/lichess-bot-devs/lichess-bot) launches a
local executable, exchanges UCI over pipes and parses the responses with
python-chess. A second reader on the same pipe could steal lines from the
client. The bridge's usual console summary also loses precision.

In a local test with [Miso](https://github.com/paroxysmic/miso) at
`51ee677`, the bridge parsed 64,785 nodes and 20 ms. Its summary displayed
64.8K nodes and omitted the duration. This makes the raw UCI exchange useful
for measuring short searches. Miso reports depth, score, nodes and time.
Other engines may provide more or fewer fields.

## Proposed design to evaluate

One Go binary with two modes. These are example interfaces, subject to review.

```sh
uci-exporter serve --listen=127.0.0.1:9090
uci-exporter proxy -- /path/to/engine
```

The client launches a short-lived proxy in place of the engine. The proxy
starts the requested engine and forwards both directions. A separate process
aggregates telemetry in memory across engine exits and exposes Prometheus
metrics. This matters because a client may start a fresh process for a
configuration check and another for each game. Several engines may run
concurrently. A process launch alone tells us nothing about games played.

Compare a bounded, nonblocking local datagram transport with other IPC
options. Consider missing sockets, server restarts, loss and slow consumers.
Also evaluate whether a simpler log-based approach or bridge integration
meets enough of the goal. No transport or packaging choice is final.

## Behavior worth testing

- Preserve the byte stream even for unknown commands, long lines, malformed
  telemetry and partial reads. Preserve arguments, working directory,
  stderr, EOF, shutdown, exit status and signal handling. Keep the proxy's
  own diagnostics off protocol stdout.
- Forward traffic promptly. Bound memory and let telemetry drop if the
  collector is absent or slow. Measure drops where possible. Benchmark
  latency and CPU against a direct pipe before making overhead claims.
- Observe `go`, optional intermediate `info` updates and `bestmove`. Treat
  nodes as cumulative within a search. For example, reports of 40, 327
  and 8,318 nodes describe 8,318 reported nodes for that search. Distinguish
  partial or aborted searches, missing fields, MultiPV and pondering.
  Clients may omit `ucinewgame`.
- Keep measured wall time separate from engine-reported time. Convert UCI
  milliseconds to seconds. A fixed `movetime` and a remaining game clock
  have different meanings. Avoid inferring a budget from the game clock.
- Start with search counts, duration and depth distributions, reported
  nodes and dropped telemetry. Evaluate speed, engine identity/version,
  process exits, hash utilization and tablebase hits as optional extensions.
  Avoid unbounded labels, raw positions, chat, game IDs and credentials.
- Use a deterministic fake engine and transcripts first. Cover concurrency,
  failure recovery, races and direct vs proxied benchmarks. Exercise Miso
  and Stockfish as independent real-engine checks.

## Distribution ideas

Aim for a static binary and Linux AMD64 and ARM64 images, with tested
releases, an example Grafana dashboard and optional deployment guides.
Keep the core independent of Kubernetes, a specific engine or a bot account.
