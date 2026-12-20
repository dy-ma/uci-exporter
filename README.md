# uci-exporter

A proposed Prometheus exporter for chess engines that speak the
[Universal Chess Interface (UCI)](https://backscattering.de/chess/uci/).

The goal is to measure how an engine searches during real games. A user
should be able to point an existing chess client at a wrapper and keep
using their engine unchanged.

**Status** — Design stage. No executable is available yet.

See the [design brief](docs/design-brief.md) for the observed behavior,
proposed architecture and acceptance tests.
