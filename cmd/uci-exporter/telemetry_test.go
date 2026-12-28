package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"uci-exporter/internal/ipc"
)

func socketPath(t testing.TB) string {
	t.Helper()
	// Use a short private directory even when the platform's TMPDIR is long.
	dir, err := os.MkdirTemp("/tmp", "uci-cli-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "events")
}

func listener(t testing.TB, path string) *net.UnixConn {
	t.Helper()
	c, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func readEvent(t testing.TB, c *net.UnixConn) ipc.Event {
	t.Helper()
	if err := c.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var buf [ipc.MaxDatagram + 1]byte
	n, err := c.Read(buf[:])
	if err != nil || n > ipc.MaxDatagram {
		t.Fatalf("received %d bytes: %v", n, err)
	}
	event, ok := ipc.Decode(buf[:n])
	if !ok {
		t.Fatalf("invalid event %x", buf[:n])
	}
	return event
}

func TestCollectorRestart(t *testing.T) {
	path := socketPath(t)
	const fixture = "../../testdata/search.uci"
	want, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	cmd := command(t, true, "search", fixture)
	cmd.Args = slices.Insert(cmd.Args, 2, "--socket", path, "--engine=miso", "--version=51ee677", "--game-type=blitz", "--time-control=3+2")
	s := startCommand(t, cmd)
	for range 2 {
		c := listener(t, path)
		if _, err := io.WriteString(s.in, "position startpos moves e2e4\ngo wtime 170000 btime 180000 winc 1000 binc 2000\n"); err != nil {
			t.Fatal(err)
		}
		reply := make([]byte, len(want))
		if _, err := io.ReadFull(s.out, reply); err != nil || !bytes.Equal(reply, want) {
			t.Fatalf("reply %q: %v", reply, err)
		}
		e := readEvent(t, c)
		if e.Engine != "miso" || e.Version != "51ee677" || e.GameType != "blitz" || e.TimeControl != "3+2" || e.Dropped != 0 ||
			e.Limits.ClockMS.Number != 180000 || e.Limits.OpponentMS.Number != 170000 || e.Limits.IncrementMS.Number != 2000 ||
			e.Nodes.Number != 8318 || e.Depth.Number != 3 || e.TimeMS.Number != 20 {
			t.Fatalf("unexpected summary %+v", e)
		}
		c.Close()
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	s.in.Close()
	if err := s.cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestGameDuringCollectorFailure(t *testing.T) {
	for _, mode := range []string{"direct", "absent", "stalled"} {
		t.Run(mode, func(t *testing.T) {
			cmd := command(t, mode != "direct", "search")
			path := socketPath(t)
			if mode != "direct" {
				cmd.Args = slices.Insert(cmd.Args, 2, "--socket="+path)
			}
			var c *net.UnixConn
			if mode == "stalled" {
				c = listener(t, path)
				if err := c.SetReadBuffer(4096); err != nil {
					t.Fatal(err)
				}
			}
			s := startCommand(t, cmd)
			r := bufio.NewReader(s.out)
			for n := range 1000 {
				if _, err := fmt.Fprintln(s.in, "go"); err != nil {
					t.Fatal(err)
				}
				if line, err := r.ReadString('\n'); err != nil || line != "bestmove e2e4\n" {
					t.Fatalf("move %d: %q, %v", n, line, err)
				}
			}
			s.in.Close()
			if extra, err := io.ReadAll(r); err != nil || len(extra) != 0 {
				t.Fatalf("trailing bytes %q: %v", extra, err)
			}
			if err := s.cmd.Wait(); err != nil {
				t.Fatal(err)
			}
			// Leave the reader stalled until the proxy has already exited.
			if c != nil {
				e := readEvent(t, c)
				if e.Engine != "unknown" || e.Version != "unknown" {
					t.Fatalf("defaults %+v", e)
				}
			}
		})
	}
}

func TestInvalidTelemetryFlags(t *testing.T) {
	for _, flag := range []string{"--socket=", "--socket=@abstract", "--version=missing-socket", "--badflag", "extra"} {
		cmd := command(t, true, "search")
		cmd.Args = slices.Insert(cmd.Args, 2, flag)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err == nil || cmd.ProcessState.ExitCode() != 2 || len(out) != 0 || stderr.Len() == 0 {
			t.Errorf("%s: stdout %q, stderr %q, error %v", flag, out, stderr.String(), err)
		}
	}
}
