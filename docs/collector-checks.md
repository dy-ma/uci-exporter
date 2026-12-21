# Phase 4 collector checks

## Concurrent games and restarts

The end-to-end test starts the real CLI entry points on a private
Unix datagram socket and an ephemeral loopback HTTP port. Three proxy
processes run the [scripted engine](../testdata/engine/main.go).
Two share a version and one uses a different version.

Eight rounds of concurrent searches yielded 16 and 8 completed searches
respectively, with zero reported drops. The test checks the move bytes
and scrapes all six metric families while the proxies remain alive.
Totals survive proxy exit. After a clean collector restart the registry
is empty and the remaining proxy delivers its next search to the new
listener without restarting.

```sh
go test -race -run '^TestServeEndToEnd$' -count=3 ./cmd/uci-exporter
go test -race ./internal/collector ./internal/ipc
```

The package tests cover missing fields, legitimate zeros, cumulative
nodes, histogram buckets, ponder and abort handling, label limits,
listener conflicts, socket replacement and continued receipt after
malformed or oversized datagrams.

## Immediate exit experiment

On macOS arm64 with Go 1.25.2, a separate experiment started a fresh
proxy and fake engine for each of 200 trials. Each received `go` followed
immediately by EOF. A final marker datagram on the same socket confirmed
that the collector had processed earlier datagrams before reading totals.

| Engine behavior | Searches started | Summaries received | Missing |
| --- | ---: | ---: | ---: |
| Returns three updates and a move | 100 | 100 | 0 |
| Echoes the command and exits without a move | 100 | 48 | 52 |

The completed searches contributed 831,800 reported nodes. Every reply
matched the expected bytes. These counts describe one run and depend
on scheduling.

The observer can offer a completed search while the proxy is still
forwarding the move. It detects an abort after the engine has exited
and its output has drained. At that point the sender may have very
little time before process exit. The proxy does not wait for delivery.
The lost final event also has no later event on which to report a loss.
Treat both the aborted search count and the reported loss count as
lower bounds.
