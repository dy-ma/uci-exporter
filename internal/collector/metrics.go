// Package collector aggregates validated search events across proxy lifetimes.
package collector

import (
	"github.com/prometheus/client_golang/prometheus"

	"uci-exporter/internal/ipc"
	"uci-exporter/internal/uci"
)

// Bound the number of series even if a sender uses a different version
// for every search. Existing identities remain usable at the limit.
const maxIdentities = 256

type metrics struct {
	registry                                                    *prometheus.Registry
	identities                                                  map[ipc.Labels]struct{}
	searches, nodes, dropped                                    *prometheus.CounterVec
	elapsed, reported, depth                                    *prometheus.HistogramVec
	clock, opponent, increment, moveTime, depthLimit, nodeLimit *prometheus.HistogramVec
}

func newMetrics() *metrics {
	labels := []string{"engine", "version", "game_type", "time_control"}
	clocks := []float64{0, .1, .5, 1, 2, 5, 10, 15, 30, 60, 120, 180, 300, 600, 900, 1800, 3600}
	seconds := []float64{.001, .002, .005, .01, .02, .05, .1, .2, .5, 1, 2, 5, 10, 30, 60}
	plies := []float64{0, 1, 2, 4, 6, 8, 10, 12, 16, 20, 24, 32, 48, 64}
	reg := prometheus.NewRegistry()
	counter := func(name, help string, keys []string) *prometheus.CounterVec {
		c := prometheus.NewCounterVec(prometheus.CounterOpts{Name: name, Help: help}, keys)
		reg.MustRegister(c)
		return c
	}
	histogram := func(name, help string, buckets []float64) *prometheus.HistogramVec {
		h := prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: name, Help: help, Buckets: buckets}, labels)
		reg.MustRegister(h)
		return h
	}
	return &metrics{
		registry:   reg,
		clock:      histogram("uci_search_clock_seconds", "Side to move clock at search start, in seconds.", clocks),
		opponent:   histogram("uci_search_opponent_clock_seconds", "Opponent clock at search start, in seconds.", clocks),
		increment:  histogram("uci_search_increment_seconds", "Increment for the side to move, in seconds.", seconds),
		moveTime:   histogram("uci_search_movetime_seconds", "Requested fixed search time in seconds.", seconds),
		depthLimit: histogram("uci_search_depth_limit", "Requested search depth limit in plies.", plies),
		nodeLimit:  histogram("uci_search_node_limit", "Requested search node limit.", prometheus.ExponentialBuckets(1, 10, 12)),
		identities: make(map[ipc.Labels]struct{}),
		searches:   counter("uci_searches_total", "Search summaries received by mode and outcome.", append(labels, "mode", "outcome")),
		nodes:      counter("uci_search_nodes_total", "Last reported nodes summed over completed normal searches.", labels),
		dropped:    counter("uci_telemetry_dropped_total", "Lost summaries reported by proxies (lower bound).", labels),
		elapsed:    histogram("uci_search_duration_seconds", "Elapsed seconds observed by the proxy for completed normal searches.", seconds),
		reported:   histogram("uci_search_reported_duration_seconds", "Seconds reported by the engine for completed normal searches.", seconds),
		depth:      histogram("uci_search_depth", "Last reported depth in plies for completed normal searches.", plies),
	}
}

// Only the receive loop calls record. HTTP scrapes use the thread-safe
// registry and never access the identities map.
func (m *metrics) record(e ipc.Event) bool {
	id := e.Labels
	if _, ok := m.identities[id]; !ok {
		if len(m.identities) >= maxIdentities {
			return false
		}
		m.identities[id] = struct{}{}
	}
	mode, outcome := "normal", "completed"
	if e.Ponder {
		mode = "ponder"
	}
	if e.Aborted {
		outcome = "aborted"
	}
	labels := []string{e.Engine, e.Version, e.GameType, e.TimeControl}
	m.searches.WithLabelValues(append(labels, mode, outcome)...).Inc()
	m.dropped.WithLabelValues(labels...).Add(float64(e.Dropped))
	if e.Ponder || e.Aborted {
		return true
	}

	observe := func(metric *prometheus.HistogramVec, v uci.Value, divisor float64) {
		if v.Present {
			metric.WithLabelValues(labels...).Observe(float64(v.Number) / divisor)
		}
	}
	m.elapsed.WithLabelValues(labels...).Observe(e.Elapsed.Seconds())
	observe(m.reported, e.TimeMS, 1000)
	observe(m.depth, e.Depth, 1)
	if e.Nodes.Present {
		m.nodes.WithLabelValues(labels...).Add(float64(e.Nodes.Number))
	}
	observe(m.clock, e.Limits.ClockMS, 1000)
	observe(m.opponent, e.Limits.OpponentMS, 1000)
	observe(m.increment, e.Limits.IncrementMS, 1000)
	observe(m.moveTime, e.Limits.MoveTimeMS, 1000)
	observe(m.depthLimit, e.Limits.Depth, 1)
	observe(m.nodeLimit, e.Limits.Nodes, 1)
	return true
}
