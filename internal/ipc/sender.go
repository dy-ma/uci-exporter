// Package ipc delivers best-effort search summaries over local Unix datagrams.
package ipc

import (
	"context"
	"errors"
	"sync/atomic"
	"unicode/utf8"

	"uci-exporter/internal/uci"
)

const (
	queueSize   = 64
	MaxDatagram = 1024
)

// Event is a decoded search summary. The three optional fields distinguish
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

func validLabel(label string) bool {
	return len(label) > 0 && len(label) <= maxLabelBytes && utf8.ValidString(label)
}

// Start launches delivery without opening or probing the socket on the caller.
// Canceling ctx stops the worker without requiring a queue flush.
func Start(ctx context.Context, path, engine, version string) (*Sender, error) {
	if !validPath(path) {
		return nil, errSocketPath
	}
	for _, label := range []string{engine, version} {
		if !validLabel(label) {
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
	var buf [maxBinarySize]byte
	for {
		select {
		case <-ctx.Done():
			return
		case summary := <-s.queue:
			// Drops during this send stay pending for the next event.
			dropped := s.dropped.Swap(0)
			if send(encodeBinary(&buf, engine, version, summary, dropped)) != nil {
				s.dropped.Add(dropped + 1)
			}
		}
	}
}
