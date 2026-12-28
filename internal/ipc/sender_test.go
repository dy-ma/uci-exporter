package ipc

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"uci-exporter/internal/uci"
)

func TestBlockedSender(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		s := &Sender{queue: make(chan uci.Summary, 1)}
		started := make(chan Event)
		release := make(chan error)
		go s.run(ctx, Labels{"example", "dev", "rapid", "10+5"}, func(data []byte) error {
			event, ok := Decode(data)
			if !ok {
				t.Errorf("invalid packet %x", data)
			}
			started <- event
			return <-release
		})
		o := uci.New(time.Now, s.Offer)
		move := func(n int) {
			o.Client([]byte("go\n"))
			time.Sleep(time.Duration(n)) // Virtual time gives each search a unique marker.
			o.Engine([]byte("bestmove e2e4\n"))
		}
		check := func(id int64, lost uint64) {
			t.Helper()
			if event := <-started; event.Elapsed.Nanoseconds() != id || event.Dropped != lost {
				t.Fatalf("attempt %+v, want search %d with %d drops", event, id, lost)
			}
		}

		move(1)
		check(1, 0)
		// The worker cannot return until we release it. Only move 2 fits.
		for n := 2; n <= 100; n++ {
			move(n)
		}
		if len(s.queue) != 1 || s.dropped.Load() != 98 {
			t.Fatal("queue did not stay bounded")
		}
		release <- errors.New("listener absent")
		check(2, 99)
		// Drop two more during a failed send carrying the previous 99.
		move(101)
		move(102)
		move(103)
		release <- errors.New("still absent")
		check(101, 102)
		// Drops during a successful send belong to the following event.
		move(104)
		move(105)
		release <- nil
		check(104, 1)
		release <- nil
		move(106)
		check(106, 0)
		release <- errors.New("final event lost")
		synctest.Wait()
		if s.dropped.Load() != 1 {
			t.Fatalf("final loss count %d", s.dropped.Load())
		}
		cancel()
		synctest.Wait()
	})
}

func TestOfferAllocations(t *testing.T) {
	s := &Sender{queue: make(chan uci.Summary, 1)}
	allocs := testing.AllocsPerRun(1000, func() {
		s.Offer(uci.Summary{})
		s.Offer(uci.Summary{}) // overflow
		<-s.queue
	})
	if allocs != 0 {
		t.Fatalf("offer allocated %.1f times", allocs)
	}
}
