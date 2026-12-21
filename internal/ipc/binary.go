package ipc

import (
	"encoding/binary"
	"math/bits"

	"uci-exporter/internal/uci"
)

const (
	schemaVersion = 2

	magic         = "UCI"
	headerSize    = 7               // magic, schema, flags, two label lengths
	fixedSize     = headerSize + 16 // elapsed nanoseconds and dropped count
	maxLabelBytes = 64
	MaxDatagram   = fixedSize + 3*8 + 2*maxLabelBytes
)

const (
	ponderFlag byte = 1 << iota
	abortedFlag
	depthFlag
	nodesFlag
	timeFlag
	optionalFlags = depthFlag | nodesFlag | timeFlag
	knownFlags    = ponderFlag | abortedFlag | optionalFlags
)

// Event is a decoded search summary. The three optional fields distinguish
// missing observations from reported zeros. No protocol text crosses the socket.
type Event struct {
	Engine    string
	Version   string
	Mode      string
	Outcome   string
	ElapsedNS int64
	Depth     *uint64
	Nodes     *uint64
	TimeMS    *uint64
	Dropped   uint64
}

// encodeBinary uses the sending worker's buffer. Start has already validated
// both labels. Only the worker serializes events, never the pipe pumps.
func encodeBinary(buf *[MaxDatagram]byte, engine, version string, s uci.Summary, dropped uint64) []byte {
	var flags byte
	if s.Ponder {
		flags |= ponderFlag
	}
	if s.Aborted {
		flags |= abortedFlag
	}
	copy(buf[:], magic)
	buf[3] = schemaVersion
	buf[5], buf[6] = byte(len(engine)), byte(len(version))
	data := binary.LittleEndian.AppendUint64(buf[:headerSize], uint64(s.Elapsed))
	data = binary.LittleEndian.AppendUint64(data, dropped)
	if s.Depth.Present {
		flags |= depthFlag
		data = binary.LittleEndian.AppendUint64(data, s.Depth.Number)
	}
	if s.Nodes.Present {
		flags |= nodesFlag
		data = binary.LittleEndian.AppendUint64(data, s.Nodes.Number)
	}
	if s.TimeMS.Present {
		flags |= timeFlag
		data = binary.LittleEndian.AppendUint64(data, s.TimeMS.Number)
	}
	buf[4] = flags
	data = append(data, engine...)
	return append(data, version...)
}

// Decode accepts exactly one complete binary search summary.
func Decode(data []byte) (Event, bool) {
	if len(data) < fixedSize || len(data) > MaxDatagram || string(data[:3]) != magic || data[3] != schemaVersion {
		return Event{}, false
	}
	flags, ne, nv := data[4], int(data[5]), int(data[6])
	labelsAt := fixedSize + 8*bits.OnesCount8(flags&optionalFlags)
	if flags&^knownFlags != 0 || len(data) != labelsAt+ne+nv {
		return Event{}, false
	}
	elapsed := int64(binary.LittleEndian.Uint64(data[headerSize:]))
	if elapsed < 0 {
		return Event{}, false
	}

	// Own the labels after Receive reuses its buffer. Validate each split
	// separately, including UTF-8 sequences straddling the boundary.
	labels := string(data[labelsAt:])
	e := Event{
		Engine: labels[:ne], Version: labels[ne:],
		Mode: "normal", Outcome: "completed", ElapsedNS: elapsed,
		Dropped: binary.LittleEndian.Uint64(data[headerSize+8:]),
	}
	if !validLabel(e.Engine) || !validLabel(e.Version) {
		return Event{}, false
	}
	if flags&ponderFlag != 0 {
		e.Mode = "ponder"
	}
	if flags&abortedFlag != 0 {
		e.Outcome = "aborted"
	}
	if flags&optionalFlags == 0 {
		return e, true
	}
	// All present observations share one allocation.
	var values [3]uint64
	next := 0
	read := func(flag byte) *uint64 {
		if flags&flag == 0 {
			return nil
		}
		v := &values[next]
		*v = binary.LittleEndian.Uint64(data[fixedSize+8*next:])
		next++
		return v
	}
	e.Depth = read(depthFlag)
	e.Nodes = read(nodesFlag)
	e.TimeMS = read(timeFlag)
	return e, true
}
