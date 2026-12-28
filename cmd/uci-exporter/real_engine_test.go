package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Use a fixed start position so all legal replies can be checked without
// pulling a chess library into the exporter.
const openingMoves = "a2a3 a2a4 b2b3 b2b4 c2c3 c2c4 d2d3 d2d4 e2e3 e2e4 f2f3 f2f4 g2g3 g2g4 h2h3 h2h4 b1a3 b1c3 g1f3 g1h3"

func TestRealEngine(t *testing.T) {
	for _, name := range []string{"miso", "stockfish"} {
		key := "UCI_TEST_" + strings.ToUpper(name)
		path := os.Getenv(key)
		t.Run(name, func(t *testing.T) {
			if path == "" {
				t.Skipf("set %s to the engine executable", key)
			}
			if !filepath.IsAbs(path) {
				t.Fatalf("%s must be absolute", key)
			}
			for _, mode := range []string{"collector", "absent"} {
				t.Run(mode, func(t *testing.T) {
					checkEngine(t, path, name, mode == "collector")
				})
			}
		})
	}
}

func checkEngine(t *testing.T, path, name string, collect bool) {
	socket := socketPath(t)
	var c *runningCollector
	if collect {
		c = startCollector(t, socket)
	}
	cmd := command(t, true)
	cmd.Args = []string{executable, "proxy", "--socket=" + socket, "--engine=" + name, "--version=smoke", "--", path}
	s := startCommand(t, cmd)
	reader := bufio.NewReader(s.out)
	send := func(line string) {
		t.Helper()
		if _, err := fmt.Fprintln(s.in, line); err != nil {
			t.Fatal(err)
		}
	}
	next := func() string {
		t.Helper()
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("waiting for engine: %v", err)
		}
		return strings.TrimSpace(line)
	}
	send("uci")
	var id string
	var threads bool
	for line := next(); line != "uciok"; line = next() {
		if strings.HasPrefix(line, "id name ") {
			id = strings.TrimPrefix(line, "id name ")
		}
		if strings.HasPrefix(line, "option name Threads type spin ") {
			threads = true
		}
	}
	if !strings.Contains(strings.ToLower(id), name) {
		t.Fatalf("unexpected engine id %q", id)
	}
	if threads {
		send("setoption name Threads value 1")
	}
	send("ucinewgame")
	send("isready")
	for next() != "readyok" {
	}
	send("position startpos")
	start := time.Now()
	send("go depth 4")

	// Read the reference values directly from the engines' own primary
	// info lines, independently of the production observer.
	last := map[string]uint64{}
	var move string
	for move == "" {
		f := strings.Fields(next())
		if len(f) < 2 {
			continue
		}
		if f[0] == "bestmove" {
			move = f[1]
			break
		}
		if f[0] != "info" {
			continue
		}
		if i := slices.Index(f, "string"); i >= 0 {
			f = f[:i]
		}
		if i := slices.Index(f, "multipv"); i >= 0 && (i+1 == len(f) || f[i+1] != "1") {
			continue
		}
		for _, key := range []string{"nodes", "depth", "time"} {
			i := slices.Index(f, key)
			if i < 0 || i+1 >= len(f) {
				continue
			}
			n, err := strconv.ParseUint(f[i+1], 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			last[key] = n
		}
	}
	elapsed := time.Since(start)
	if !slices.Contains(strings.Fields(openingMoves), move) {
		t.Fatalf("illegal opening move %q", move)
	}
	if len(last) != 3 {
		t.Fatalf("incomplete raw observations %v", last)
	}
	t.Logf("%s: %s, depth %d, nodes %d, reported %d ms", id, move, last["depth"], last["nodes"], last["time"])
	if collect {
		checkSearchMetrics(t, c, name, last, elapsed)
	}
	send("quit")
	if _, err := io.Copy(io.Discard, reader); err != nil {
		t.Fatal(err)
	}
	if err := s.cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if collect {
		c.stop(t)
	}
}

func checkSearchMetrics(t *testing.T, c *runningCollector, name string, last map[string]uint64, elapsed time.Duration) {
	id := fmt.Sprintf(`{engine=%q,game_type="unknown",time_control="unknown",version="smoke"}`, name)
	want := map[string]float64{
		fmt.Sprintf(`uci_searches_total{engine=%q,game_type="unknown",mode="normal",outcome="completed",time_control="unknown",version="smoke"}`, name): 1,
		"uci_search_nodes_total" + id:                     float64(last["nodes"]),
		"uci_search_depth_sum" + id:                       float64(last["depth"]),
		"uci_search_depth_count" + id:                     1,
		"uci_search_reported_duration_seconds_sum" + id:   float64(last["time"]) / 1000,
		"uci_search_reported_duration_seconds_count" + id: 1,
		"uci_search_duration_seconds_count" + id:          1,
		"uci_telemetry_dropped_total" + id:                0,
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		body := c.scrape(t)
		matches := 0
		for line := range strings.Lines(body) {
			key, raw, ok := strings.Cut(strings.TrimSpace(line), " ")
			if !ok || key == "#" {
				continue
			}
			v, err := strconv.ParseFloat(raw, 64)
			if err != nil {
				t.Fatal(err)
			}
			if val, needed := want[key]; needed && v == val {
				matches++
			}
			if key == "uci_search_duration_seconds_sum"+id && v > 0 && v <= elapsed.Seconds() {
				matches++
			}
		}
		if matches == len(want)+1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("metrics mismatch for %v (client round trip %v):\n%s", last, elapsed, body)
		}
		time.Sleep(time.Millisecond)
	}
}
