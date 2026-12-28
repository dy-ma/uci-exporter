package ipc

import (
	"bytes"
	"math"
	"testing"
	"time"

	"uci-exporter/internal/uci"
)

func fullLimits(v uci.Value) uci.Limits {
	return uci.Limits{ClockMS: v, OpponentMS: v, IncrementMS: v, MoveTimeMS: v, Depth: v, Nodes: v}
}

func TestBinaryCombinations(t *testing.T) {
	var buf [MaxDatagram]byte
	labels := Labels{"mïsø", "開発", "blitz", "3+2"}
	for flags := 0; flags <= int(knownFlags); flags++ {
		s := uci.Summary{Ponder: flags&1 != 0, Aborted: flags&2 != 0, Elapsed: math.MaxInt64}
		l := &s.Limits
		for i, v := range [...]*uci.Value{&s.Depth, &s.Nodes, &s.TimeMS, &l.ClockMS, &l.OpponentMS, &l.IncrementMS, &l.MoveTimeMS, &l.Depth, &l.Nodes} {
			if flags&(4<<i) != 0 {
				*v = uci.Value{Number: uint64(i), Present: true}
			}
		}
		packet := encodeBinary(&buf, labels, s, math.MaxUint64)
		got, ok := Decode(packet)
		clear(packet)
		want := Event{Labels: labels, Summary: s, Dropped: math.MaxUint64}
		if !ok || got != want {
			t.Fatalf("flags %011b: got %+v, want %+v", flags, got, want)
		}
	}
}

func TestMalformedBinary(t *testing.T) {
	var buf [MaxDatagram]byte
	packet := encodeBinary(&buf, Labels{"a", "b", "a", "b"}, uci.Summary{Nodes: uci.Value{Present: true}}, 0)
	for n := range len(packet) {
		if _, ok := Decode(packet[:n]); ok {
			t.Fatalf("accepted prefix of length %d", n)
		}
	}
	for _, tc := range []struct {
		name   string
		offset int
		value  byte
	}{
		{"bad magic", 1, 'X'}, {"old schema", 3, 2}, {"future schema", 3, 4},
		{"unknown bit", 5, 0x80}, {"absent field with payload", 4, 0},
		{"missing field", 4, 0x0c}, {"bad length", 6, 255}, {"negative elapsed", 17, 128},
		{"invalid engine", len(packet) - 4, 255}, {"invalid version", len(packet) - 3, 255},
		{"invalid game type", len(packet) - 2, 255}, {"invalid time control", len(packet) - 1, 255},
	} {
		bad := bytes.Clone(packet)
		bad[tc.offset] = tc.value
		if _, ok := Decode(bad); ok {
			t.Errorf("accepted %s", tc.name)
		}
	}
	if _, ok := Decode(append(packet, 0)); ok {
		t.Error("accepted extra byte")
	}
	for _, labels := range [][2]string{{"", "a"}, {"a", ""}, {"\xc3", "\xa9"}, {string(bytes.Repeat([]byte{'a'}, 65)), "b"}} {
		if _, ok := Decode(encodeBinary(&buf, Labels{labels[0], labels[1], "a", "b"}, uci.Summary{}, 0)); ok {
			t.Errorf("accepted labels %q", labels)
		}
	}
}

func FuzzBinary(f *testing.F) {
	var buf [MaxDatagram]byte
	f.Add(bytes.Clone(encodeBinary(&buf, Labels{"a", "b", "a", "b"}, uci.Summary{}, 0)))
	v := uci.Value{Number: math.MaxUint64, Present: true}
	f.Add(bytes.Clone(encodeBinary(&buf, Labels{"miso", "test", "a", "b"}, uci.Summary{Depth: v, Nodes: v, TimeMS: v}, 1)))
	f.Fuzz(func(t *testing.T, data []byte) {
		e, ok := Decode(data)
		if !ok {
			return
		}
		var out [MaxDatagram]byte
		if !bytes.Equal(data, encodeBinary(&out, e.Labels, e.Summary, e.Dropped)) {
			t.Fatal("noncanonical binary event")
		}
	})
}

func BenchmarkCodec(b *testing.B) {
	search := uci.Summary{Elapsed: 25 * time.Millisecond, Depth: uci.Value{Present: true, Number: 3},
		Nodes: uci.Value{Present: true, Number: 8318}, TimeMS: uci.Value{Present: true, Number: 20}}
	var buf [MaxDatagram]byte
	for _, tc := range []struct {
		name    string
		summary uci.Summary
	}{
		{"minimal", uci.Summary{}},
		{"search", search},
	} {
		b.Run("decode/"+tc.name, func(b *testing.B) {
			packet := encodeBinary(&buf, Labels{"miso", "51ee677", "a", "b"}, tc.summary, 0)
			b.ReportAllocs()
			for b.Loop() {
				if _, ok := Decode(packet); !ok {
					b.Fatal("rejected valid event")
				}
			}
			b.ReportMetric(float64(len(packet)), "bytes/event")
		})
	}
	b.Run("encode/search", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			encodeBinary(&buf, Labels{"miso", "51ee677", "a", "b"}, search, 0)
		}
	})
}
