package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

type runningCollector struct {
	cmd    *exec.Cmd
	url    string
	client *http.Client
}

func startCollector(t testing.TB, path string) *runningCollector {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, executable, "serve", "--socket="+path, "--listen=127.0.0.1:0")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	})
	line, err := bufio.NewReader(stderr).ReadString('\n')
	addr, ok := strings.CutPrefix(strings.TrimSpace(line), "uci-exporter: listening on ")
	if err != nil || !ok || !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("startup %q: %v", line, err)
	}
	return &runningCollector{cmd: cmd, url: "http://" + addr + "/metrics", client: &http.Client{Timeout: 3 * time.Second}}
}

func (c *runningCollector) stop(t testing.TB) {
	t.Helper()
	if err := c.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := c.cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

func (c *runningCollector) scrape(t testing.TB) string {
	t.Helper()
	r, err := c.client.Get(c.url)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b, err := io.ReadAll(r.Body)
	if err != nil || r.StatusCode != http.StatusOK {
		t.Fatalf("scrape %d: %v", r.StatusCode, err)
	}
	return string(b)
}

func (c *runningCollector) expect(t *testing.T, version string, count int) {
	t.Helper()
	want := []string{
		fmt.Sprintf("uci_searches_total{engine=\"fixture\",game_type=\"unknown\",mode=\"normal\",outcome=\"completed\",time_control=\"unknown\",version=%q} %d\n", version, count),
		fmt.Sprintf("uci_search_nodes_total{engine=\"fixture\",game_type=\"unknown\",time_control=\"unknown\",version=%q} %d\n", version, 8318*count),
		fmt.Sprintf("uci_search_duration_seconds_count{engine=\"fixture\",game_type=\"unknown\",time_control=\"unknown\",version=%q} %d\n", version, count),
		fmt.Sprintf("uci_search_reported_duration_seconds_bucket{engine=\"fixture\",game_type=\"unknown\",time_control=\"unknown\",version=%q,le=\"0.02\"} %d\n", version, count),
		fmt.Sprintf("uci_search_depth_sum{engine=\"fixture\",game_type=\"unknown\",time_control=\"unknown\",version=%q} %d\n", version, 3*count),
		fmt.Sprintf("uci_telemetry_dropped_total{engine=\"fixture\",game_type=\"unknown\",time_control=\"unknown\",version=%q} 0\n", version),
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		body := c.scrape(t)
		for _, text := range []string{"bestmove", "e2e4", "info depth", "search.uci", "go_goroutines", "process_cpu"} {
			if strings.Contains(body, text) {
				t.Fatalf("unexpected text %q in metrics", text)
			}
		}
		missing := ""
		for _, line := range want {
			if !strings.Contains(body, line) {
				missing = line
				break
			}
		}
		if missing == "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("missing %q in %s", missing, body)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestServeEndToEnd(t *testing.T) {
	path := socketPath(t)
	c := startCollector(t, path)
	if body := c.scrape(t); body != "" {
		t.Fatalf("startup metrics %q", body)
	}
	// A truncated packet and a formerly valid JSON event must leave the
	// counters untouched. The first real search checks both exact totals.
	conn, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	const legacy = `{"schema":1,"engine":"fixture","version":"v1","mode":"normal","outcome":"completed","elapsed_ns":25000000,"depth":3,"nodes":8318,"time_ms":20,"dropped":0}`
	for _, packet := range []string{"UCI\x02", legacy + "\n"} {
		if _, err := conn.Write([]byte(packet)); err != nil {
			t.Fatal(err)
		}
	}
	const fixture = "../../testdata/search.uci"
	want, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	versions := []string{"v1", "v1", "v2"}
	var clients []*session
	for _, v := range versions {
		cmd := command(t, true, "search", fixture)
		cmd.Args = slices.Insert(cmd.Args, 2, "--socket="+path, "--engine=fixture", "--version="+v)
		clients = append(clients, startCommand(t, cmd))
	}
	// Each round starts all three searches before scraping. Wait for the
	// full metrics, rather than assuming an HTTP scrape is atomic.
	for round := 1; round <= 8; round++ {
		for _, s := range clients {
			if _, err := io.WriteString(s.in, "go\n"); err != nil {
				t.Fatal(err)
			}
		}
		c.scrape(t)
		for _, s := range clients {
			buf := make([]byte, len(want))
			if _, err := io.ReadFull(s.out, buf); err != nil || !bytes.Equal(buf, want) {
				t.Fatalf("reply %q: %v", buf, err)
			}
		}
		c.expect(t, "v1", 2*round)
		c.expect(t, "v2", round)
	}
	for _, s := range clients[:2] {
		s.in.Close()
	}
	for _, s := range clients[:2] {
		if err := s.cmd.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	c.expect(t, "v1", 16)
	c.stop(t)
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket still present: %v", err)
	}
	c = startCollector(t, path)
	if body := c.scrape(t); body != "" {
		t.Fatalf("metrics survived collector restart: %s", body)
	}
	last := clients[2]
	if _, err := io.WriteString(last.in, "go\n"); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len(want))
	if _, err := io.ReadFull(last.out, buf); err != nil || !bytes.Equal(buf, want) {
		t.Fatalf("reply %q: %v", buf, err)
	}
	c.expect(t, "v2", 1)
	last.in.Close()
	if err := last.cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	c.stop(t)
}
