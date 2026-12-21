# uci-exporter

A proposed Prometheus exporter for chess engines that speak the
[Universal Chess Interface (UCI)](https://backscattering.de/chess/uci/).

The goal is to measure how an engine searches during real games. A user
should be able to point an existing chess client at a wrapper and keep
using their engine unchanged.

**Status** — Design stage. No executable is available yet.

Start with the [design brief](docs/design-brief.md) for the measurement
that motivated the project. The [v0.1 design](docs/design.md) describes
how the proxy protects gameplay and what the metrics mean. The
[implementation plan](docs/implementation-plan.md) breaks the work into
reviewable changes and defines how to measure overhead.
