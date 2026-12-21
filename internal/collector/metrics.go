// Package collector aggregates validated search events across proxy lifetimes.
package collector

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"uci-exporter/internal/ipc"
)

// Bound the number of series even if a sender uses a different version
// for every search. Existing identities remain usable at the limit.
const maxIdentities = 256

type metrics struct {
	registry                 *prometheus.Registry
	identities               map[[2]string]struct{}
	searches, nodes, dropped *prometheus.CounterVec
	elapsed, reported, depth *prometheus.HistogramVec
}

func newMetrics() *metrics {
	labels := []string{"engine", "version"}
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
		identities: make(map[[2]string]struct{}),
		searches:   counter("uci_searches_total", "Search summaries received by mode and outcome.", []string{"engine", "version", "mode", "outcome"}),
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
	id := [2]string{e.Engine, e.Version}
	if _, ok := m.identities[id]; !ok {
		if len(m.identities) >= maxIdentities {
			return false
		}
		m.identities[id] = struct{}{}
	}
	m.searches.WithLabelValues(e.Engine, e.Version, e.Mode, e.Outcome).Inc()
	m.dropped.WithLabelValues(e.Engine, e.Version).Add(float64(e.Dropped))
	if e.Mode == "normal" && e.Outcome == "completed" {
		m.elapsed.WithLabelValues(e.Engine, e.Version).Observe(time.Duration(e.ElapsedNS).Seconds())
		if e.TimeMS != nil {
			m.reported.WithLabelValues(e.Engine, e.Version).Observe(float64(*e.TimeMS) / 1000)
		}
		if e.Depth != nil {
			m.depth.WithLabelValues(e.Engine, e.Version).Observe(float64(*e.Depth))
		}
		if e.Nodes != nil {
			m.nodes.WithLabelValues(e.Engine, e.Version).Add(float64(*e.Nodes))
		}
	}
	return true
}
