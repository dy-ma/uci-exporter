# UCI exporter design for v0.1

**Status** — The proxy and collector are implemented through Phase 4.
The [design brief](design-brief.md)
records the original observations. The
[implementation plan](implementation-plan.md) defines the tests and
performance experiments.

Measure search depth, elapsed time and reported work in an unmodified
[UCI](https://backscattering.de/chess/uci/) engine. The client only needs
to change how it launches the engine.

**A missing measurement is acceptable. A move waiting for the collector
is not.** Forwarding does a bounded amount of local observation. It never
waits for queue space, a socket, a scrape or a telemetry flush. The proxy
itself is still in the gameplay path. Scheduling, pipe backpressure and
proxy bugs can affect a game, so latency targets require measurements.

## One Go binary, two lifetimes

```text
UCI client  <---- stdin/stdout ---->  proxy  <---- pipes ---->  engine
                                        |
                               one summary per search
                               Unix datagram, best effort
                                        |
                                        v
Prometheus  ---- GET /metrics ---->   serve
```

These commands use a socket in a private directory shared by
the two processes.

```sh
uci-exporter serve --socket=/run/uci-exporter/events.sock --listen=127.0.0.1:9090
uci-exporter proxy --socket=/run/uci-exporter/events.sock \
  --engine=miso --version=51ee677 -- /path/to/miso
```

The client launches one proxy per engine process. That process may handle
zero searches, one game or many games. The separately started collector
serves all local proxies and keeps aggregates in memory across engine
exits. Restarting it resets counters and histograms. Proxies keep playing.

Both modes use an explicit socket path for delivery. Running the proxy
without flags disables delivery. The HTTP listener defaults to
loopback as shown. The optional engine and version flags default to
`unknown`. Use stable operator-supplied values for comparisons. UCI
`id name` can omit a revision, and a path can reveal private information.

### Why this shape

- Client logs can round nodes and omit short durations. Client-specific
  hooks require maintaining an integration for each client. A second
  reader of an existing pipe can consume the client's responses.
- A scrape endpoint per engine can disappear between scrapes. One
  collector also avoids assigning a port to every concurrent engine.
- Unix datagrams preserve message boundaries and use local filesystem
  permissions. A stream needs framing and connection recovery. UDP is
  an option for remote collection, which v0.1 doesn't need.
- Start with Go and reusable buffers. A separate collector keeps HTTP,
  aggregation and their allocations out of the proxy process. Revisit the
  proxy language only if profiling attributes unacceptable stalls to the
  runtime after reducing allocations.

## Forwarding and process lifetime

Launch the executable and arguments after `--` directly, with the client's
working directory, environment and stderr. Keep diagnostics off stdout.
Use independent pumps for each direction so a blocked write to one peer
doesn't prevent reads from the other. Handle short writes and forward
bytes unchanged, including unknown commands, whitespace and line endings.

Observe each fixed-size chunk before writing it. Never hold a partial line
back for parsing. Each direction retains up to 32 bytes of the current
token plus the fields under consideration. Skip an entire `info` update
longer than 8 KiB, since a late `multipv` token could change its meaning.
Continue recognizing `go` and `bestmove` boundaries on long lines. Ignore
response lines that began while no search was active, even if a new
search starts before their final delimiter.
Do no socket I/O, formatting, logging or per-line allocation in the pumps.

The input pump publishes the search start **before** writing the end of a
`go` command. The output pump owns the reported fields and closes the
search **before** exposing the end of `bestmove` to the client. Use a
single preallocated slot with atomic publication for the start time and
mode. The output pump releases the slot once it has copied the summary.
This preserves order even when an engine replies immediately or a
client starts the next search immediately. An overlapping `go` is
ambiguous. Discard the affected measurement and resume at a fresh `go`
after the next `bestmove`. Never rewrite the exchange to repair it.

Forward `quit` normally. On client stdin EOF, close engine stdin and
continue draining stdout. A client can still be waiting for a long
search. Check once per second after EOF for a closed output reader.
On a detected disconnect or a failed output write, send the child
SIGTERM. Allow one second after a termination request before SIGKILL.
During ordinary exit, let a slow reader finish consuming the engine's
final bytes. Never wait for another command from the client.

Forward SIGINT, SIGHUP, SIGTERM and SIGQUIT to the direct child and
reap it. Preserve normal exit codes. Re-raise SIGINT, SIGHUP, SIGTERM
and SIGKILL when they killed the child. Use exit code `128 + signal`
for other signals or if re-raising fails. A relay or launch failure
returns 1. Drain engine output before classifying an unfinished search.
Never wait for a telemetry acknowledgement on exit.

## What one search means

| Observed event | Measurement |
| --- | --- |
| `go` | Start a monotonic timer and clear all previous fields. No `ucinewgame` is required. |
| `go ponder` | Mark the whole search as ponder, including any time after `ponderhit`. |
| `info` | Update each valid field independently for the primary variation, where `multipv` is absent or 1. Ignore free text after `string`. |
| `stop` | Keep the search open for the engine's reply. |
| `bestmove <move>` | End the search, including a stopped search or a `0000` reply. Require a move token without checking chess legality. |
| Engine exits with an open search | Emit an aborted outcome if possible. Never infer a move. |

For example, these reports contribute **8,318 nodes, depth 3 and 0.020
seconds of reported time** to one completed search.

```text
> go movetime 50
< info depth 1 nodes 40 time 0
< info depth 2 nodes 327 time 2
< info depth 3 nodes 8318 time 20
< bestmove e2e4
```

The last valid value of each field wins. A missing or malformed field
doesn't erase an earlier value. Zero is a valid observation. Reported
work can exclude an unfinished iteration, as in
[Miso's search loop at 51ee677](https://github.com/paroxysmic/miso/blob/51ee677b32aca683e60de8c0590341f4a09fe6bd/src/lib/engine.c#L160-L203).
Keep depth as reported. Measure wall time independently from `go` to
`bestmove`. Neither a requested `movetime` nor the remaining game clock
is an observed duration.

## Delivery and loss

Each proxy offers a fixed-size summary to a 64-entry in-memory queue with
a nonblocking send. A full queue drops the new summary. A single worker
encodes one binary datagram per summary and sends it to the socket
path with a nonblocking system call. Address each send by path so a new
collector can receive the next search after a restart. No retries, disk
spool or replay.

### Binary schema 2

The proxy sends one packet of 25–175 bytes. The engine revision label
is independent of the schema version. There is no padding or terminator.
All integers wider than one byte use little-endian byte order.

| Offset | Size | Field |
| ---: | ---: | --- |
| 0 | 3 | ASCII `UCI` |
| 3 | 1 | Schema byte `0x02` |
| 4 | 1 | Flags, as defined below |
| 5 | 1 | Engine label length in bytes |
| 6 | 1 | Revision label length in bytes |
| 7 | 8 | Observed elapsed nanoseconds, nonnegative signed 64-bit |
| 15 | 8 | Dropped summaries, unsigned 64-bit |
| 23 | 0–24 | Present fields only, in order of depth, nodes, engine time in milliseconds. Each is unsigned 64-bit. |
| After observations | 2–128 | Engine label followed by revision label, each 1–64 bytes of UTF-8 |

Bit 0 indicates ponder and bit 1 indicates an aborted search. Clear
bits mean normal and completed respectively. Bits 2, 3 and 4 indicate
the presence of depth, nodes and engine time. A present zero takes
eight bytes. Bits 5–7 must be zero. The receiver rejects unknown
schemas, bad flags, invalid labels, negative elapsed times, truncated
packets and trailing data. The labels come only from configured flags.
No raw lines, moves, positions, game IDs or engine arguments are sent.
Use stable labels without secrets.

### Upgrading from JSON

Upgrade `serve` first. It accepts binary packets alongside the original
schema 1 JSON objects, with or without a trailing newline, up to
1,024 bytes. The JSON reader still rejects unknown schemas, duplicate
or unexpected keys, null values and missing required fields. Older
versions of `serve` discard binary packets. Roll back proxies first
if downgrading. There is no negotiation or duplicate transmission.

### Socket ownership and loss

Use a trusted directory where only the collector and intended senders
can modify entries. The collector never replaces an existing path.
On normal shutdown it checks the socket's filesystem identity before
unlinking it. This check and unlink are separate filesystem operations.
After a forced shutdown a stale socket can prevent restart.

Track queue overflow and failed sends locally. The worker snapshots and
clears pending losses before encoding `dropped`. On failure it adds the
snapshot and the failed event back to the counter. New losses during
the send stay pending for the next event. This gives a
**lower bound**. A proxy can exit with unsent data, and a successful send
doesn't prove that the collector processed the datagram. A short-lived
proxy may lose its final summary. Document these gaps when comparing runs.

## Prometheus contract

All search series use `engine` and `version`. Only the search counter
adds `mode` (`normal`, `ponder`) and `outcome` (`completed`, `aborted`).
Record distributions and nodes for completed normal searches only.

| Metric | Type | Observation |
| --- | --- | --- |
| `uci_searches_total` | Counter | One per received search summary, even without `info`. |
| `uci_search_duration_seconds` | Histogram | Monotonic elapsed time observed by the proxy. |
| `uci_search_reported_duration_seconds` | Histogram | Last reported `time` divided by 1,000, when present. |
| `uci_search_depth` | Histogram | Last reported depth in plies, when present. |
| `uci_search_nodes_total` | Counter | Add the last reported node count once, when present. |
| `uci_telemetry_dropped_total` | Counter | Known lost summaries reported by that engine and version. |

Keep labels independent of game or process identity. Use the same time
buckets for both durations, with resolution around short searches such
as 20 ms. Their observation counts can differ. Read the node counter as
reported search work. It cannot measure CPU time.

Each collector uses an in-memory registry, exposed at `GET /metrics`.
Only the six UCI metric families are registered. Series appear on the
first relevant observation. A scrape during an update can see different
metrics at slightly different points in that update.

To bound label growth, the collector accepts the first 256 distinct
engine/version pairs per process. It logs a single warning when the
limit is exceeded and continues updating known pairs. Rejected events
do not contribute to the proxy-reported drop counter. Restarting the
collector resets the registry and the identity limit together.

Defer scores, NPS, hash and tablebase statistics, game and account data,
durable storage, dashboards and deployment packaging. The first release
should establish trustworthy search measurements and quantify their cost.
