# UCI exporter implementation plan for v0.1

Build the [design](design.md) in five reviewable changes. Each step
should leave the previous behavior covered by automated tests. Begin with
an offline fake engine so correctness and latency can be checked without
a chess account, network service or engine installation.

## Repository layout

```text
cmd/uci-exporter/      CLI, proxy and serve entry points
internal/proxy/        child lifecycle, byte pumps and search handoff
internal/uci/          incremental observation and search summaries
internal/ipc/          bounded queue, datagram codec, sender and receiver
internal/collector/    Prometheus registry and HTTP handler
testdata/              transcripts and a scripted fake engine
```

Keep tests and benchmarks beside the code they exercise. Use the Go
standard library for the proxy where practical and the official
Prometheus Go client in the collector. Add packages as their steps land.
Target Linux amd64 and arm64 for static builds. Keep local development
and the offline test suite working on macOS.

## 1. Establish transparent forwarding and a baseline

- Initialize the Go module, implement `proxy -- <engine> [args...]` and
  launch the child without a shell. Use independent fixed-buffer pumps.
  Handle EOF, partial writes, startup failure, child exit and signals.
- Build a scripted subprocess that can echo bytes, report its arguments
  and working directory, write stderr, answer instantly, hold output
  open or exit with a chosen status. Run the same script directly and
  through the proxy. Capture both directions separately.
- Add CI for formatting checks, `go vet ./...`, `go test ./...`,
  `go test -race ./...` and `CGO_ENABLED=0` builds. Configure Dependabot
  to open reviewable PRs for Go modules and GitHub Actions. Keep merging
  manual.

**Exit check** — Compare byte streams exactly, including a partial line
that must arrive before its newline, CRLF, long lines, arbitrary bytes
and simultaneous input and output. Verify argument boundaries, environment,
stderr, EOF, exit status, signal forwarding and no surviving child on
handled disconnects. Record direct and forwarding-only timing before
adding observation.

## 2. Observe searches inline

- Implement the bounded observer and search rules in the design. Supply
  monotonic timestamps to the state machine so transcript tests control
  time without sleeping. Use fixed read buffers and reusable line scratch.
- Publish the start before forwarding `go` and close the search before
  forwarding `bestmove`. Send summaries to a test sink first. Exercise
  both transitions with an immediate reply followed by an immediate
  next command.
- Replay fixtures in one chunk, at every single split point for short
  cases, and with seeded random chunking. Report the seed on failure.
  Fuzz arbitrary bytes, malformed numbers, overlong lines and recovery
  at the next delimiter. Save regressions as fixtures.

**Exit check** — All chunkings of a valid transcript produce identical
summaries at the same simulated times. The design example yields 8,318
nodes exactly once. Cover a search with no `info`, partial fields, zero
versus missing values, MultiPV, `info string`, ponder, `stop`, `0000`,
aborted and overlapping searches, and startup without a search. Repeat
the forwarding tests with observation enabled.

## 3. Isolate telemetry delivery

- Add explicit socket and identity flags. Start with a 64-summary queue
  per proxy and a 175-byte datagram limit. Keep serialization and all socket
  work in the sender. Verify the send operation returns promptly when
  the kernel queue is full. A Go networking call can wait for writability
  even when the underlying descriptor is nonblocking.
- Test overflow deterministically by holding the sender behind a test
  barrier with a queue of capacity one. Complete several searches before
  releasing it. Account for queue and send losses exactly once on the
  next successful send, including drops concurrent with that send.
- Exercise real Unix sockets in temporary private directories. Start
  without a listener, stop reading, remove and rebind the socket, then
  verify a later search arrives without restarting the proxy.

**Exit check** — A client completes a scripted game while the sender is
still blocked. Protocol bytes match the direct run, queue memory stays
bounded, and shutdown doesn't require collector recovery. Check that a
lost final event doesn't manufacture a successful delivery.

## 4. Expose aggregate metrics

- Implement `serve` with a private Prometheus registry and `/metrics`.
  Protect an existing live listener and unrelated files when binding
  or cleaning up the socket. Reject truncated, malformed, oversized
  and incompatible datagrams without stopping service.
- Map each accepted event to the [metric contract](design.md#prometheus-contract).
  Start time buckets at 1, 2, 5, 10, 20, 50, 100, 200 and 500 ms,
  then 1, 2, 5, 10, 30 and 60 s. Start depth buckets at 0, 1, 2, 4,
  6, 8, 10, 12, 16, 20, 24, 32, 48 and 64 plies.
- Scrape during concurrent searches from several proxies. Validate
  counts, sums, buckets, label sets and separation by configured version.
  Check encoded messages and exposition for transcript content.

**Exit check** — A controlled healthy run reports every expected summary.
Keep the proxies alive until receipt in this test. Separately test rapid
exit and report any tail loss. Metrics survive proxy exit, reset on
collector restart and resume on the next delivered event. Missing fields
produce no sample and ponder or aborted searches affect only counts.

## 5. Measure the cost and validate real engines

Use a persistent fake engine with an immediate, fixed reply. Time each
round trip from the client's write of `go` through its receipt of the full
`bestmove` line. Exclude startup and warm-up from search latency and
report startup separately. Use the same client, engine and workload in
each run.

| Run | What it isolates |
| --- | --- |
| Direct pipes | Client, engine and scheduler baseline |
| Forwarding only | Extra pipes and proxy scheduling |
| Observer with a discard sink | Parsing and search handoff |
| Healthy collector | Full delivery path |
| Absent or saturated collector | Failure isolation |

Run at least 100,000 measured exchanges per configuration, repeat in
alternating order, and compare both idle and CPU-contended hosts. Repeat
with a burst of `info` lines before each reply. Record hardware, OS, Go
version, CPU limits, workload and sample size. Report p50, p99, p99.9,
maximum, CPU time, peak resident memory and losses. Count missing events
independently in the harness. The exporter cannot observe all losses.

| Initial engineering target | Goal |
| --- | --- |
| Increase in p50 round-trip latency | < 50 µs |
| Increase in p99 round-trip latency | < 100 µs |
| Increase in p99.9 round-trip latency | < 1 ms |
| Steady-state forwarding and observation | 0 heap allocations per exchange |
| Waiting on telemetry in either pump | Never |

Compare each percentile to the same percentile of the direct baseline.
These differences describe two distributions. They do not bound the delay
of any individual move. Check allocations with Go microbenchmarks and
`-benchmem`. Keep timing experiments off shared CI as pass/fail gates.
Investigate regressions with execution traces and profiles before changing
the architecture. A move blocked on telemetry is a correctness failure
regardless of benchmark results.

Finally, run opt-in offline smoke tests against Miso at `51ee677` and a
recorded Stockfish version. Use a fixed position, single-threaded search
where supported and a shallow depth limit. Check the handshake, legal
reply, metrics against that run's raw output, and clean shutdown with
and without the collector. Avoid asserting exact engine timing or node
counts across runs.

**Release check** — Attach reproducible benchmark commands and results
to the review, explain any missed targets, and document tested platforms,
known loss modes and example commands before advertising v0.1. Leave
container images, dashboards and deployment guides for later work.
