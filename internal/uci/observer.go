// Package uci observes UCI searches without owning or modifying the wire bytes.
package uci

import (
	"sync/atomic"
	"time"
)

// Value distinguishes an omitted field from an explicit zero.
type Value struct {
	Number  uint64
	Present bool
}

// Summary is a snapshot of one search. No slice points into the byte stream.
type Summary struct {
	Elapsed              time.Duration
	Ponder, Aborted      bool
	Depth, Nodes, TimeMS Value
}

const (
	idle uint32 = iota
	active
	overlap
)

// Observer has one caller for Client and one for Engine. The two callers may
// run concurrently. Only the client writes start and ponder, and only while
// idle. Only the engine releases the slot and owns the accumulated fields.
type Observer struct {
	now            func() time.Time
	emit           func(Summary)
	client, engine parser
	state          atomic.Uint32
	start          time.Time
	ponder         bool
	reported       fields
}

// New uses a monotonic clock. emit runs inline and must never block.
func New(now func() time.Time, emit func(Summary)) *Observer {
	return &Observer{now: now, emit: emit}
}

// Client observes a chunk before it is forwarded to the engine.
func (o *Observer) Client(chunk []byte) {
	o.client.feed(chunk, nil, o.command)
}

func (o *Observer) command(p *parser) {
	if p.kind != goCommand {
		return
	}
	// A second go before bestmove makes attribution ambiguous. Suppress
	// the whole search until the output pump sees the next boundary.
	if o.state.CompareAndSwap(active, overlap) || o.state.Load() != idle {
		return
	}
	o.start, o.ponder = o.now(), p.ponder
	o.state.Store(active)
}

// Engine observes a chunk before it is forwarded to the client.
func (o *Observer) Engine(chunk []byte) {
	// An unsolicited line may straddle a go. Decide whether to observe
	// it at its first byte, before we know which command it contains.
	o.engine.feed(chunk, func() bool { return o.state.Load() != idle }, o.response)
}

func (o *Observer) response(p *parser) {
	switch p.kind {
	case info:
		if o.state.Load() == active {
			o.reported.merge(p.fields)
		}
	case bestmove:
		o.finish(false)
	}
}

// End runs after the engine exits and the output pump drains. A partial
// final line cannot supply a completed bestmove.
func (o *Observer) End() {
	o.finish(true)
}

func (o *Observer) finish(aborted bool) {
	if o.state.Load() == idle {
		return
	}
	// Copy before releasing the slot. An overlapping go can invalidate
	// this snapshot until the Swap, but cannot overwrite its start time.
	s := Summary{
		Elapsed: o.now().Sub(o.start), Ponder: o.ponder, Aborted: aborted,
		Depth: o.reported.depth, Nodes: o.reported.nodes, TimeMS: o.reported.timeMS,
	}
	o.reported = fields{}
	if o.state.Swap(idle) == active {
		o.emit(s)
	}
}
