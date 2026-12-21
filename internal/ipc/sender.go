// Package ipc delivers best-effort search summaries over local Unix datagrams.
package ipc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"unicode/utf8"

	"uci-exporter/internal/uci"
)

const (
	queueSize   = 64
	MaxDatagram = 1024
	Schema      = 1
)

// Event is the complete wire format. The three optional fields distinguish
// missing observations from reported zeros. No protocol text crosses the socket.
type Event struct {
	Schema    int     `json:"schema"`
	Engine    string  `json:"engine"`
	Version   string  `json:"version"`
	Mode      string  `json:"mode"`
	Outcome   string  `json:"outcome"`
	ElapsedNS int64   `json:"elapsed_ns"`
	Depth     *uint64 `json:"depth,omitempty"`
	Nodes     *uint64 `json:"nodes,omitempty"`
	TimeMS    *uint64 `json:"time_ms,omitempty"`
	Dropped   uint64  `json:"dropped"`
}

// Sender has one worker. Only the queue and loss counter are shared with
// the forwarding path.
type Sender struct {
	queue   chan uci.Summary
	dropped atomic.Uint64
}

// Start launches delivery without opening or probing the socket on the caller.
// Canceling ctx stops the worker without requiring a queue flush.
func Start(ctx context.Context, path, engine, version string) (*Sender, error) {
	if !validPath(path) {
		return nil, errors.New("--socket requires a nonempty filesystem path within the OS length limit and cannot start with @")
	}
	// Even with six-byte JSON escapes, two 64-byte labels fit in one event.
	for _, label := range []string{engine, version} {
		if len(label) == 0 || len(label) > 64 || !utf8.ValidString(label) {
			return nil, errors.New("engine and version must each be 1-64 bytes of UTF-8")
		}
	}
	s := &Sender{queue: make(chan uci.Summary, queueSize)}
	go func() {
		dest := newDestination(path)
		defer dest.close()
		s.run(ctx, engine, version, dest.send)
	}()
	return s, nil
}

// Offer never waits for capacity. A full queue drops only the new summary.
func (s *Sender) Offer(summary uci.Summary) {
	select {
	case s.queue <- summary:
	default:
		s.dropped.Add(1)
	}
}

func (s *Sender) run(ctx context.Context, engine, version string, send func([]byte) error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	event := Event{Schema: Schema, Engine: engine, Version: version}
	var summary uci.Summary
	for {
		select {
		case <-ctx.Done():
			return
		case summary = <-s.queue:
		}
		event.Mode = "normal"
		if summary.Ponder {
			event.Mode = "ponder"
		}
		event.Outcome = "completed"
		if summary.Aborted {
			event.Outcome = "aborted"
		}
		event.ElapsedNS = summary.Elapsed.Nanoseconds()
		event.Depth = optional(&summary.Depth)
		event.Nodes = optional(&summary.Nodes)
		event.TimeMS = optional(&summary.TimeMS)

		// Claim only the losses known before encoding. Drops during this
		// send are left for the next event, even when this send succeeds.
		event.Dropped = s.dropped.Swap(0)
		buf.Reset()
		if err := enc.Encode(&event); err != nil || buf.Len() > MaxDatagram || send(buf.Bytes()) != nil {
			s.dropped.Add(event.Dropped + 1)
		}
	}
}

func optional(v *uci.Value) *uint64 {
	if v.Present {
		return &v.Number
	}
	return nil
}
