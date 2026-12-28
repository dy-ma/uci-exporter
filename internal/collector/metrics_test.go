package collector

import (
	"fmt"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"

	"uci-exporter/internal/ipc"
	"uci-exporter/internal/uci"
)

func gather(t *testing.T, m *metrics) map[string][]*dto.Metric {
	t.Helper()
	families, err := m.registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	results := make(map[string][]*dto.Metric)
	for _, f := range families {
		results[f.GetName()] = f.Metric
	}
	return results
}

func TestMetricContract(t *testing.T) {
	m := newMetrics()
	if len(gather(t, m)) != 0 {
		t.Fatal("unexpected startup series")
	}
	e := ipc.Event{Labels: ipc.Labels{Engine: "miso", Version: "v1", GameType: "blitz", TimeControl: "3+2"}, Summary: uci.Summary{Elapsed: 25 * time.Millisecond}}
	m.record(e)
	got := gather(t, m)
	if len(got) != 3 || len(got["uci_search_duration_seconds"]) != 1 {
		t.Fatalf("missing fields created series: %v", got)
	}
	e.Depth, e.Nodes, e.TimeMS = uci.Value{Present: true}, uci.Value{Present: true}, uci.Value{Present: true}
	e.Elapsed = 0
	m.record(e)
	e.Depth.Number, e.Nodes.Number, e.TimeMS.Number = 3, 8318, 20
	e.Elapsed = 25 * time.Millisecond
	m.record(e)
	e.Ponder = true
	e.Dropped = 4
	m.record(e)
	e.Ponder, e.Aborted = false, true
	m.record(e)
	got = gather(t, m)
	if len(got) != 6 {
		t.Fatalf("got %d metric families, want 6", len(got))
	}
	for name, series := range got {
		for _, metric := range series {
			labels := map[string]string{}
			for _, l := range metric.Label {
				labels[l.GetName()] = l.GetValue()
			}
			if labels["engine"] != "miso" || labels["version"] != "v1" || labels["game_type"] != "blitz" || labels["time_control"] != "3+2" {
				t.Fatalf("%s labels %v", name, labels)
			}
			if name == "uci_searches_total" {
				key := labels["mode"] + "/" + labels["outcome"]
				want := map[string]float64{"normal/completed": 3, "normal/aborted": 1, "ponder/completed": 1}
				if len(series) != 3 || len(labels) != 6 || metric.Counter.GetValue() != want[key] {
					t.Errorf("%s %s: %v", name, key, metric)
				}
			} else if len(labels) != 4 || len(series) != 1 {
				t.Fatalf("unexpected series %s: %v", name, series)
			}
		}
	}
	for name, want := range map[string]float64{"uci_search_nodes_total": 8318, "uci_telemetry_dropped_total": 8} {
		if v := got[name][0].Counter.GetValue(); v != want {
			t.Errorf("%s=%v, want %v", name, v, want)
		}
	}
	for _, tc := range []struct {
		name       string
		count      uint64
		sum, bound float64
		cumulative uint64
	}{
		{"uci_search_duration_seconds", 3, .05, .02, 1},
		{"uci_search_reported_duration_seconds", 2, .02, .02, 2},
		{"uci_search_depth", 2, 3, 0, 1},
	} {
		h := got[tc.name][0].Histogram
		if h.GetSampleCount() != tc.count || h.GetSampleSum() != tc.sum {
			t.Errorf("%s count %d sum %g", tc.name, h.GetSampleCount(), h.GetSampleSum())
		}
		found := false
		for _, bucket := range h.Bucket {
			if bucket.GetUpperBound() == tc.bound && bucket.GetCumulativeCount() == tc.cumulative {
				found = true
			}
		}
		if !found {
			t.Errorf("%s missing bucket le=%g count=%d", tc.name, tc.bound, tc.cumulative)
		}
	}
}

func TestIdentityLimit(t *testing.T) {
	m := newMetrics()
	e := ipc.Event{Labels: ipc.Labels{Engine: "example"}, Summary: uci.Summary{Ponder: true, Aborted: true}}
	for i := range maxIdentities {
		e.TimeControl = fmt.Sprint(i)
		if !m.record(e) {
			t.Fatalf("rejected identity %d", i)
		}
	}
	e.TimeControl = "extra"
	if m.record(e) {
		t.Fatal("accepted excess label combination")
	}
	e.TimeControl = "0"
	if !m.record(e) {
		t.Fatal("lost existing identity")
	}
	got := gather(t, m)
	if len(got) != 2 || len(got["uci_searches_total"]) != maxIdentities {
		t.Fatal("unexpected series at limit")
	}
}

func TestGameConditions(t *testing.T) {
	m := newMetrics()
	v := func(n uint64) uci.Value { return uci.Value{Present: true, Number: n} }
	e := ipc.Event{Labels: ipc.Labels{Engine: "miso", Version: "v1", GameType: "blitz", TimeControl: "3+2"}}
	e.Limits = uci.Limits{ClockMS: v(12500), OpponentMS: v(0), IncrementMS: v(2000), Depth: v(4), Nodes: v(500)}
	m.record(e)
	e.Aborted = true
	m.record(e)
	e.Aborted, e.Ponder = false, true
	m.record(e)
	e.Ponder = false
	e.GameType, e.TimeControl = "correspondence", "no-clock"
	e.Limits = uci.Limits{MoveTimeMS: v(60000)}
	m.record(e)
	got := gather(t, m)
	if len(got["uci_search_duration_seconds"]) != 2 {
		t.Fatal("merged different time controls")
	}
	for name, want := range map[string]float64{
		"uci_search_clock_seconds":          12.5,
		"uci_search_opponent_clock_seconds": 0,
		"uci_search_increment_seconds":      2,
		"uci_search_movetime_seconds":       60,
		"uci_search_depth_limit":            4,
		"uci_search_node_limit":             500,
	} {
		series := got[name]
		if len(series) != 1 || series[0].Histogram.GetSampleCount() != 1 || series[0].Histogram.GetSampleSum() != want {
			t.Errorf("%s: wanted a single sample of %g, got %v", name, want, series)
		}
	}
}
