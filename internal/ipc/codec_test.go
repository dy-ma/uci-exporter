package ipc

import (
	"bytes"
	"math"
	"reflect"
	"testing"
	"time"

	"uci-exporter/internal/uci"
)

func TestBinaryCombinations(t *testing.T) {
	var buf [MaxDatagram]byte
	for flags := 0; flags < 32; flags++ {
		s := uci.Summary{
			Ponder: flags&1 != 0, Aborted: flags&2 != 0, Elapsed: math.MaxInt64,
			Depth:  uci.Value{Present: flags&4 != 0, Number: 0},
			Nodes:  uci.Value{Present: flags&8 != 0, Number: math.MaxUint64},
			TimeMS: uci.Value{Present: flags&16 != 0, Number: 123},
		}
		packet := encodeBinary(&buf, "mïsø", "開発", s, math.MaxUint64)
		got, ok := Decode(packet)
		clear(packet) // A receiver can immediately reuse its read buffer.
		want := Event{Engine: "mïsø", Version: "開発", Mode: "normal",
			Outcome: "completed", ElapsedNS: math.MaxInt64, Dropped: math.MaxUint64}
		if s.Ponder {
			want.Mode = "ponder"
		}
		if s.Aborted {
			want.Outcome = "aborted"
		}
		if s.Depth.Present {
			want.Depth = &s.Depth.Number
		}
		if s.Nodes.Present {
			want.Nodes = &s.Nodes.Number
		}
		if s.TimeMS.Present {
			want.TimeMS = &s.TimeMS.Number
		}
		if !ok || !reflect.DeepEqual(got, want) {
			t.Fatalf("flags %05b: got %+v, want %+v", flags, got, want)
		}
	}
}

func TestMalformedBinary(t *testing.T) {
	var buf [MaxDatagram]byte
	packet := encodeBinary(&buf, "a", "b", uci.Summary{Nodes: uci.Value{Present: true}}, 0)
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
		{"bad magic", 1, 'X'}, {"old schema", 3, 1}, {"future schema", 3, 3},
		{"unknown bit", 4, 0x88}, {"absent field with payload", 4, 0},
		{"missing field", 4, 0x0c}, {"bad length", 5, 255}, {"negative elapsed", 14, 128},
		{"invalid engine", len(packet) - 2, 255}, {"invalid version", len(packet) - 1, 255},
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
		if _, ok := Decode(encodeBinary(&buf, labels[0], labels[1], uci.Summary{}, 0)); ok {
			t.Errorf("accepted labels %q", labels)
		}
	}
}

func FuzzBinary(f *testing.F) {
	var buf [MaxDatagram]byte
	f.Add(bytes.Clone(encodeBinary(&buf, "a", "b", uci.Summary{}, 0)))
	v := uci.Value{Number: math.MaxUint64, Present: true}
	f.Add(bytes.Clone(encodeBinary(&buf, "miso", "test", uci.Summary{Depth: v, Nodes: v, TimeMS: v}, 1)))
	f.Fuzz(func(t *testing.T, data []byte) {
		e, ok := Decode(data)
		if !ok {
			return
		}
		value := func(v *uint64) uci.Value {
			if v == nil {
				return uci.Value{}
			}
			return uci.Value{Number: *v, Present: true}
		}
		s := uci.Summary{Ponder: e.Mode == "ponder", Aborted: e.Outcome == "aborted", Elapsed: time.Duration(e.ElapsedNS),
			Depth: value(e.Depth), Nodes: value(e.Nodes), TimeMS: value(e.TimeMS)}
		var out [MaxDatagram]byte
		if !bytes.Equal(data, encodeBinary(&out, e.Engine, e.Version, s, e.Dropped)) {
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
			packet := encodeBinary(&buf, "miso", "51ee677", tc.summary, 0)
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
			encodeBinary(&buf, "miso", "51ee677", search, 0)
		}
	})
}
