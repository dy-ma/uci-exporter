package collector

import (
	"fmt"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"

	"uci-exporter/internal/ipc"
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
	e := ipc.Event{Schema: 1, Engine: "miso", Version: "v1", Mode: "normal", Outcome: "completed", ElapsedNS: int64(25 * time.Millisecond)}
	m.record(e)
	got := gather(t, m)
	if len(got) != 3 || len(got["uci_search_duration_seconds"]) != 1 {
		t.Fatalf("missing fields created series: %v", got)
	}
	e.Depth, e.Nodes, e.TimeMS = new(uint64), new(uint64), new(uint64)
	e.ElapsedNS = 0
	m.record(e)
	*e.Depth, *e.Nodes, *e.TimeMS = 3, 8318, 20
	e.ElapsedNS = int64(25 * time.Millisecond)
	m.record(e)
	e.Mode = "ponder"
	e.Dropped = 4
	m.record(e)
	e.Mode, e.Outcome = "normal", "aborted"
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
			if labels["engine"] != "miso" || labels["version"] != "v1" {
				t.Fatalf("%s labels %v", name, labels)
			}
			if name == "uci_searches_total" {
				key := labels["mode"] + "/" + labels["outcome"]
				want := map[string]float64{"normal/completed": 3, "normal/aborted": 1, "ponder/completed": 1}
				if len(series) != 3 || len(labels) != 4 || metric.Counter.GetValue() != want[key] {
					t.Errorf("%s %s: %v", name, key, metric)
				}
			} else if len(labels) != 2 || len(series) != 1 {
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
	e := ipc.Event{Engine: "example", Mode: "ponder", Outcome: "aborted"}
	for i := range maxIdentities {
		e.Version = fmt.Sprint(i)
		if !m.record(e) {
			t.Fatalf("rejected identity %d", i)
		}
	}
	e.Version = "extra"
	if m.record(e) {
		t.Fatal("accepted excess label pair")
	}
	e.Version = "0"
	if !m.record(e) {
		t.Fatal("lost existing identity")
	}
	got := gather(t, m)
	if len(got) != 2 || len(got["uci_searches_total"]) != maxIdentities {
		t.Fatal("unexpected series at limit")
	}
}
