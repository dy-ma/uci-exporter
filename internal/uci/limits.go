package uci

type color uint8

const (
	unknownColor color = iota
	white
	black
)

// Track only the base side and the parity of the moves. No positions,
// move lists or FEN strings are buffered or sent to the collector.
type positionState struct {
	side      color
	fenFields int
	moves     bool
	started   bool
}

func (p *positionState) consume(token []byte) {
	switch {
	case !p.started:
		p.started = true
		switch string(token) {
		case "startpos":
			p.side = white
		case "fen":
			p.fenFields = 6
		}
	case p.fenFields > 0:
		if p.fenFields == 5 {
			switch string(token) {
			case "w":
				p.side = white
			case "b":
				p.side = black
			}
		}
		p.fenFields--
	case !p.moves:
		if string(token) != "moves" {
			p.side = unknownColor
		}
		p.moves = true
	case p.side == white:
		p.side = black
	case p.side == black:
		p.side = white
	}
}

func (p positionState) turn() color {
	if p.fenFields != 0 {
		return unknownColor
	}
	return p.side
}

type request struct {
	wtime, btime, winc, binc Value
	movetime, depth, nodes   Value
}

func (r *request) limits(side color) Limits {
	l := Limits{MoveTimeMS: r.movetime, Depth: r.depth, Nodes: r.nodes}
	switch side {
	case white:
		l.ClockMS, l.OpponentMS, l.IncrementMS = r.wtime, r.btime, r.winc
	case black:
		l.ClockMS, l.OpponentMS, l.IncrementMS = r.btime, r.wtime, r.binc
	}
	return l
}

func (p *parser) goToken(token []byte) {
	if p.want != none {
		key := p.want
		p.want = none
		if n, ok := number(token); ok {
			v := Value{Number: n, Present: true}
			switch key {
			case whiteTime:
				p.request.wtime = v
			case blackTime:
				p.request.btime = v
			case whiteInc:
				p.request.winc = v
			case blackInc:
				p.request.binc = v
			case moveTime:
				p.request.movetime = v
			case depth:
				p.request.depth = v
			case nodes:
				p.request.nodes = v
			}
			return
		}
	}
	switch string(token) {
	case "ponder":
		p.ponder = true
	case "wtime":
		p.want = whiteTime
	case "btime":
		p.want = blackTime
	case "winc":
		p.want = whiteInc
	case "binc":
		p.want = blackInc
	case "movetime":
		p.want = moveTime
	case "depth":
		p.want = depth
	case "nodes":
		p.want = nodes
	}
}
