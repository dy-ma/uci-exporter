package proxy

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"uci-exporter/internal/uci"
)

func TestImmediateSearches(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const count = 1000
		var got []uci.Summary
		o := uci.New(time.Now, func(s uci.Summary) { got = append(got, s) })
		requests, client := io.Pipe()
		commands, toEngine := io.Pipe()
		replies, engine := io.Pipe()
		moves, toClient := io.Pipe()
		pump := func(dst *io.PipeWriter, src *io.PipeReader, observe func([]byte)) {
			defer dst.Close()
			if err := forward(dst, src, observe); err != nil {
				t.Error(err)
			}
		}
		go pump(toEngine, requests, o.Client)
		go pump(toClient, replies, o.Engine)
		go func() {
			defer engine.Close()
			scanner := bufio.NewScanner(commands)
			for n := 1; scanner.Scan(); n++ {
				if scanner.Text() != "go" {
					t.Errorf("command %q", scanner.Text())
				}
				if _, err := fmt.Fprintf(engine, "info nodes %d\nbestmove e2e4\n", n); err != nil {
					t.Error(err)
					return
				}
			}
			if err := scanner.Err(); err != nil {
				t.Error(err)
			}
		}()
		r := bufio.NewReader(moves)
		for n := 1; n <= count; n++ {
			if _, err := io.WriteString(client, "go\n"); err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{fmt.Sprintf("info nodes %d\n", n), "bestmove e2e4\n"} {
				if line, err := r.ReadString('\n'); err != nil || line != want {
					t.Fatalf("got %q, want %q: %v", line, want, err)
				}
			}
		}
		client.Close()
		if _, err := r.ReadByte(); err != io.EOF {
			t.Fatalf("expected EOF, got %v", err)
		}
		o.End()
		if len(got) != count {
			t.Fatalf("got %d summaries for %d replies", len(got), count)
		}
		for i, s := range got {
			if s.Aborted || !s.Nodes.Present || s.Nodes.Number != uint64(i+1) {
				t.Fatalf("search %d: %+v", i+1, s)
			}
		}
	})
}

func TestObserveOnceOnShortWrites(t *testing.T) {
	var got []uci.Summary
	o := uci.New(time.Now, func(s uci.Summary) { got = append(got, s) })
	for _, side := range []struct {
		data    string
		observe func([]byte)
	}{
		{"go ponder\r\n", o.Client},
		{"info nodes 5\ninfo time 2\nbestmove 0000\r\n", o.Engine},
	} {
		dst := &shortWriter{limit: 1}
		if err := forward(dst, bytes.NewBufferString(side.data), side.observe); err != nil || dst.String() != side.data {
			t.Fatalf("got %q: %v", dst.String(), err)
		}
	}
	o.End()
	if len(got) != 1 || !got[0].Ponder || got[0].Nodes.Number != 5 || got[0].TimeMS.Number != 2 || got[0].Aborted {
		t.Fatalf("summaries %+v", got)
	}
}
