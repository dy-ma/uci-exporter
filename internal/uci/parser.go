package uci

import "math"

const maxInfoBytes = 8 << 10

type command uint8

const (
	unknown command = iota
	goCommand
	position
	newGame
	info
	wantMove
	bestmove
	ignore
)

type field uint8

const (
	none field = iota
	depth
	nodes
	timeMS
	multiPV
	whiteTime
	blackTime
	whiteInc
	blackInc
	moveTime
)

type fields struct {
	depth, nodes, timeMS Value
}

func (f *fields) merge(next fields) {
	if next.depth.Present {
		f.depth = next.depth
	}
	if next.nodes.Present {
		f.nodes = next.nodes
	}
	if next.timeMS.Present {
		f.timeMS = next.timeMS
	}
}

// Keep only the current token and tentative fields. Even very long go and
// bestmove commands retain their boundaries without buffering entire lines.
type parser struct {
	token        [32]byte
	n, size      int
	kind         command
	want         field
	ponder, text bool
	fields       fields
	request      request
	position     positionState
}

func (p *parser) feed(chunk []byte, accept func() bool, line func(*parser)) {
	for _, b := range chunk {
		if b == '\n' || b == '\r' {
			p.endToken()
			if p.want != multiPV && p.kind != ignore && p.kind != unknown {
				line(p)
			}
			*p = parser{}
			continue
		}
		if p.kind == ignore {
			continue
		}
		if p.size == 0 && accept != nil && !accept() {
			p.kind = ignore
			continue
		}
		if p.size <= maxInfoBytes {
			p.size++
		}
		if p.size > maxInfoBytes && p.kind == info {
			// A late multipv token could invalidate every earlier field.
			p.kind = ignore
			continue
		}
		if p.text || p.kind == bestmove {
			continue
		}
		switch b {
		case ' ', '\t', '\v', '\f':
			p.endToken()
		default:
			if p.n < len(p.token) {
				p.token[p.n] = b
			}
			if p.n <= len(p.token) {
				p.n++
			}
		}
	}
}

func (p *parser) endToken() {
	if p.n == 0 {
		return
	}
	// A truncated token never matches a keyword or a valid number.
	var token []byte
	if p.n <= len(p.token) {
		token = p.token[:p.n]
	}
	p.n = 0
	switch p.kind {
	case unknown:
		switch string(token) {
		case "position":
			p.kind = position
		case "ucinewgame":
			p.kind = newGame
		case "go":
			p.kind = goCommand
		case "bestmove":
			p.kind = wantMove
		case "info":
			if p.size > maxInfoBytes {
				p.kind = ignore
				return
			}
			p.kind = info
		default:
			p.kind = ignore
		}
	case wantMove:
		// Require a move token, without imposing chess variant rules.
		p.kind = bestmove
	case position:
		p.position.consume(token)
	case goCommand:
		p.goToken(token)
	case info:
		p.infoToken(token)
	}
}

func (p *parser) infoToken(token []byte) {
	if p.want != none {
		v, ok := number(token)
		if p.want == multiPV && (!ok || v != 1) {
			p.kind = ignore
			return
		}
		key := p.want
		p.want = none
		if ok {
			value := Value{Number: v, Present: true}
			switch key {
			case depth:
				p.fields.depth = value
			case nodes:
				p.fields.nodes = value
			case timeMS:
				p.fields.timeMS = value
			}
			return
		}
		// A missing value can be followed immediately by another key.
	}
	switch string(token) {
	case "depth":
		p.want = depth
	case "nodes":
		p.want = nodes
	case "time":
		p.want = timeMS
	case "multipv":
		p.want = multiPV
	case "string":
		p.text = true
	}
}

// Parse unsigned decimal without allocating errors on malformed input.
func number(token []byte) (uint64, bool) {
	var n uint64
	for _, b := range token {
		d := uint64(b - '0')
		if d > 9 || n > (math.MaxUint64-d)/10 {
			return 0, false
		}
		n = n*10 + d
	}
	return n, len(token) != 0
}
