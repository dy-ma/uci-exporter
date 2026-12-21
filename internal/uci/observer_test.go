package uci

import (
	"math"
	"math/rand"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func value(n uint64) Value { return Value{Number: n, Present: true} }

// A turn is a group of bytes from one peer at a single simulated time.
// Even turns come from the client, odd turns from the engine.
const tick = 25 * time.Millisecond

func replay(turns []string, feed func(func([]byte), []byte)) []Summary {
	var now time.Time
	var got []Summary
	o := New(func() time.Time { return now }, func(s Summary) { got = append(got, s) })
	for i, turn := range turns {
		f := o.Client
		if i%2 != 0 {
			f = o.Engine
		}
		feed(f, []byte(turn))
		now = now.Add(tick)
	}
	o.End()
	return got
}

func whole(f func([]byte), b []byte) { f(b) }

func TestTranscripts(t *testing.T) {
	example, err := os.ReadFile("../../testdata/search.uci")
	if err != nil {
		t.Fatal(err)
	}
	veryLong := strings.Repeat("X", maxInfoBytes*2)
	exact := "info depth 9"
	exact += strings.Repeat(" ", maxInfoBytes-len(exact))
	tests := []struct {
		name  string
		turns []string
		want  []Summary
	}{
		{"design example", []string{
			"position startpos\ngo movetime 50\n",
			string(example),
		}, []Summary{{Elapsed: tick, Depth: value(3), Nodes: value(8318), TimeMS: value(20)}}},
		{"time boundaries follow delimiters", []string{
			"go ponder", "", "\n", "info nodes 31\nbestmove e2", "", "e4\n",
		}, []Summary{{Elapsed: 3 * tick, Ponder: true, Nodes: value(31)}}},
		{"excess leading whitespace", []string{
			"go\n", strings.Repeat(" ", maxInfoBytes) + "info depth 2\nbestmove 0000\n",
		}, []Summary{{Elapsed: tick}}},
		{"startup and unsolicited replies", []string{
			"uci\nisready\n", "id name example\nuciok\nreadyok\ninfo nodes 100\nbestmove 0000\n", "quit\n",
		}, nil},
		{"ignore incomplete replies", []string{
			"go\n", "bestmove\nbestmove   \t\r\ninfo depth 1\nbestmove (none)\n",
		}, []Summary{{Elapsed: tick, Depth: value(1)}}},
		{"ignore lines started while idle", []string{
			"uci\n", "info nodes 99", "go\n", "\nbestmove e2e4\nbestmove e2", "go\n", "e4\ninfo nodes 77\nbestmove 0000\n",
		}, []Summary{{Elapsed: tick}, {Elapsed: tick, Nodes: value(77)}}},
		{"zero missing and reset", []string{
			"go wtime 30000 btime 30000\r\n", "info nodes 0 time 0 depth 0\r\nbestmove 0000\r\n",
			"go\n", "bestmove e2e4 ponder e7e5\nbestmove 0000\n",
		}, []Summary{{Elapsed: tick, Nodes: value(0), Depth: value(0), TimeMS: value(0)}, {Elapsed: tick}}},
		{"partial and invalid numbers", []string{
			"\t go\tdepth 10\r",
			"info nodes 55 depth 4 time 11\rinfo depth -2 time 18446744073709551616 nodes 7x\ninfo depth nodes 51 time\ninfo time 1.5\nbestmove 0000\r",
		}, []Summary{{Elapsed: tick, Depth: value(4), Nodes: value(51), TimeMS: value(11)}}},
		{"primary only", []string{
			"go\n", "info depth 7 multipv 1 nodes 18446744073709551615 score cp 36 pv e2e4\n" +
				"info depth 8 nodes 990 multipv 2\ninfo nodes 100 multipv\ninfo nodes 101 multipv x\n" +
				"info string nodes 991 depth 9\ninfo time 42 string multipv 2 depth 0\nbestmove e2e4\n",
		}, []Summary{{Elapsed: tick, Depth: value(7), Nodes: value(math.MaxUint64), TimeMS: value(42)}}},
		{"ponder and stop", []string{
			"go ponder wtime 2000\n", "info depth 4\n", "ponderhit\n", "info time 2\n", "stop\n", "info nodes 99\nbestmove d2d4\n",
		}, []Summary{{Elapsed: 5 * tick, Ponder: true, Depth: value(4), TimeMS: value(2), Nodes: value(99)}}},
		{"abort on exit", []string{
			"go infinite\n", "info nodes 3\n", "stop\nquit\n", "info time 12\nbestmove a2a4",
		}, []Summary{{Elapsed: 4 * tick, Aborted: true, Nodes: value(3), TimeMS: value(12)}}},
		{"overlap and recovery", []string{
			"go\n", "info nodes 1\n", "go\ngo ponder\n", "info nodes 2\nbestmove d2d4\n", "go\n", "bestmove e2e4\n",
		}, []Summary{{Elapsed: tick}}},
		{"wrong direction and unknown tokens", []string{
			"goose\nsetoption name go\n", "go\nbestmove e2e4\n", "go\ninfo depth 2\nbestmove a2a4\n", "bestmoves xyz\ninformation time 4\ninfo seldepth 78\nbestmove 0000\n",
		}, []Summary{{Elapsed: tick}}},
		{"oversized lines and resync", []string{
			"position " + veryLong + "\ngo " + veryLong + " ponder\n",
			exact + "\ninfo nodes 22 " + veryLong + "\ninfo depth 1 " + veryLong + " multipv 2\ninfo time 8\nbestmove e2e4 " + veryLong + "\n",
		}, []Summary{{Elapsed: tick, Ponder: true, Depth: value(9), TimeMS: value(8)}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			check := func(label string, seed int64, feed func(func([]byte), []byte)) {
				t.Helper()
				if got := replay(tc.turns, feed); !slices.Equal(got, tc.want) {
					t.Fatalf("%s %d: got %+v, want %+v", label, seed, got, tc.want)
				}
			}
			check("whole", 0, whole)
			for turn, text := range tc.turns {
				if len(text) > 512 {
					continue
				}
				for split := 1; split < len(text); split++ {
					i := 0
					check("split", int64(split), func(f func([]byte), b []byte) {
						if i == turn {
							f(b[:split])
							b = b[split:]
						}
						f(b)
						i++
					})
				}
			}
			for seed := range int64(16) {
				r := rand.New(rand.NewSource(seed))
				check("seed", seed, func(f func([]byte), b []byte) {
					for len(b) > 0 {
						n := min(len(b), 1+r.Intn(19))
						f(b[:n])
						b = b[n:]
					}
				})
			}
		})
	}
}

func FuzzChunking(f *testing.F) {
	f.Add("go ponder\n", "info depth 1 nodes 4\r\nbestmove e2e4\n")
	f.Add("go\n", "info depth -1 nodes 18446744073709551616 time 0\ninfo string \xff\n")
	f.Add("go\n", "info time 1 "+strings.Repeat(" ", maxInfoBytes)+"multipv 2\n")
	f.Fuzz(func(t *testing.T, in, out string) {
		// Reset even when the arbitrary prefix ends mid-line or overlaps.
		turns := []string{in + "\n", out + "\nbestmove 0000\n", "go\n", "info nodes 7\nbestmove e2e4\n"}
		want := replay(turns, whole)
		got := replay(turns, func(f func([]byte), b []byte) {
			for i := range b {
				f(b[i : i+1])
			}
		})
		if !slices.Equal(got, want) || len(got) == 0 || got[len(got)-1] != (Summary{Elapsed: tick, Nodes: value(7)}) {
			t.Fatalf("single-byte %+v, whole %+v", got, want)
		}
	})
}

func BenchmarkSearch(b *testing.B) {
	in := []byte("go wtime 1000 btime 1000\n")
	out, err := os.ReadFile("../../testdata/search.uci")
	if err != nil {
		b.Fatal(err)
	}
	var count int
	o := New(time.Now, func(s Summary) {
		if s.Nodes.Number == 8318 {
			count++
		}
	})
	b.ReportAllocs()
	for b.Loop() {
		o.Client(in)
		o.Engine(out)
	}
	if count != b.N {
		b.Fatalf("received %d summaries", count)
	}
}
