package ipc

import (
	"encoding/binary"
	"math/bits"
	"time"

	"uci-exporter/internal/uci"
)

const (
	schemaVersion = 3
	magic         = "UCI"
	headerSize    = 10              // magic, schema, flags, four label lengths
	fixedSize     = headerSize + 16 // elapsed nanoseconds and dropped count
	maxLabelBytes = 64
	observations  = 9
	MaxDatagram   = fixedSize + observations*8 + 4*maxLabelBytes
)

const (
	ponderFlag uint16 = 1 << iota
	abortedFlag
	firstValueFlag
	optionalFlags = ((1 << observations) - 1) * firstValueFlag
	knownFlags    = ponderFlag | abortedFlag | optionalFlags
)

// Labels is fixed for the lifetime of a proxy.
type Labels struct {
	Engine, Version, GameType, TimeControl string
}

func (l Labels) valid() bool {
	return validLabel(l.Engine) && validLabel(l.Version) && validLabel(l.GameType) && validLabel(l.TimeControl)
}

// Event owns its labels and observations after the receive buffer is reused.
type Event struct {
	Labels
	uci.Summary
	Dropped uint64
}

// The order of the optional values defines both the presence bits and the
// payload layout. Keep it identical on the two sides of the socket.
func values(s *uci.Summary) [observations]*uci.Value {
	l := &s.Limits
	return [observations]*uci.Value{
		&s.Depth, &s.Nodes, &s.TimeMS,
		&l.ClockMS, &l.OpponentMS, &l.IncrementMS, &l.MoveTimeMS, &l.Depth, &l.Nodes,
	}
}

// encodeBinary runs on the sender worker, never on the pipe pumps.
func encodeBinary(buf *[MaxDatagram]byte, labels Labels, s uci.Summary, dropped uint64) []byte {
	var flags uint16
	if s.Ponder {
		flags |= ponderFlag
	}
	if s.Aborted {
		flags |= abortedFlag
	}
	copy(buf[:], magic)
	buf[3] = schemaVersion
	buf[6], buf[7] = byte(len(labels.Engine)), byte(len(labels.Version))
	buf[8], buf[9] = byte(len(labels.GameType)), byte(len(labels.TimeControl))
	data := binary.LittleEndian.AppendUint64(buf[:headerSize], uint64(s.Elapsed))
	data = binary.LittleEndian.AppendUint64(data, dropped)
	for i, v := range values(&s) {
		if v.Present {
			flags |= firstValueFlag << i
			data = binary.LittleEndian.AppendUint64(data, v.Number)
		}
	}
	binary.LittleEndian.PutUint16(buf[4:], flags)
	data = append(data, labels.Engine...)
	data = append(data, labels.Version...)
	data = append(data, labels.GameType...)
	return append(data, labels.TimeControl...)
}

// Decode accepts exactly one complete binary search summary.
func Decode(data []byte) (Event, bool) {
	if len(data) < fixedSize || len(data) > MaxDatagram || string(data[:3]) != magic || data[3] != schemaVersion {
		return Event{}, false
	}
	flags := binary.LittleEndian.Uint16(data[4:])
	labelsAt := fixedSize + 8*bits.OnesCount16(flags&optionalFlags)
	engineEnd := int(data[6])
	versionEnd := engineEnd + int(data[7])
	gameEnd := versionEnd + int(data[8])
	if flags&^knownFlags != 0 || len(data) != labelsAt+gameEnd+int(data[9]) {
		return Event{}, false
	}
	elapsed := int64(binary.LittleEndian.Uint64(data[headerSize:]))
	if elapsed < 0 {
		return Event{}, false
	}
	labels := string(data[labelsAt:])
	e := Event{
		Labels:  Labels{labels[:engineEnd], labels[engineEnd:versionEnd], labels[versionEnd:gameEnd], labels[gameEnd:]},
		Summary: uci.Summary{Elapsed: time.Duration(elapsed), Ponder: flags&ponderFlag != 0, Aborted: flags&abortedFlag != 0},
		Dropped: binary.LittleEndian.Uint64(data[headerSize+8:]),
	}
	if !e.Labels.valid() {
		return Event{}, false
	}
	pos := fixedSize
	for i, v := range values(&e.Summary) {
		if flags&(firstValueFlag<<i) != 0 {
			*v = uci.Value{Number: binary.LittleEndian.Uint64(data[pos:]), Present: true}
			pos += 8
		}
	}
	return e, true
}
