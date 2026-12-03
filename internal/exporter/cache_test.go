package exporter

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCacheKeepsAResultForNineTenthsOfTheInterval(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	calls := 0
	fetch := func(context.Context) (int, error) {
		calls++
		return calls, nil
	}
	c := NewCache[int](time.Minute, time.Second)

	if r := c.Get(clock, fetch); !r.Called || r.Value != 1 {
		t.Fatalf("first Get = %+v, want a call returning 1", r)
	}
	now = now.Add(53 * time.Second)
	if r := c.Get(clock, fetch); r.Called || r.Value != 1 {
		t.Errorf("Get 53s after the call = %+v, want the kept result without a call", r)
	}
	now = now.Add(time.Second)
	if r := c.Get(clock, fetch); !r.Called || r.Value != 2 {
		t.Errorf("Get 54s after the call, nine tenths of the interval = %+v, want a new call", r)
	}
}

func TestCacheKeepsAFailure(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	errDown := errors.New("down")
	calls := 0
	fetch := func(context.Context) (int, error) {
		calls++
		return 0, errDown
	}
	c := NewCache[int](time.Minute, time.Second)

	c.Get(clock, fetch)
	now = now.Add(30 * time.Second)
	if r := c.Get(clock, fetch); !errors.Is(r.Err, errDown) || r.Called {
		t.Errorf("Get inside the interval after a failure = %+v, want the kept failure without a call", r)
	}
	if calls != 1 {
		t.Errorf("made %d calls, want 1", calls)
	}
}

func TestCacheMeasuresTheCallAndBoundsIt(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	var deadline time.Time
	fetch := func(ctx context.Context) (int, error) {
		deadline, _ = ctx.Deadline()
		now = now.Add(3 * time.Second)
		return 1, nil
	}
	c := NewCache[int](time.Minute, 5*time.Second)

	start := time.Now()
	r := c.Get(clock, fetch)
	if r.Duration != 3*time.Second {
		t.Errorf("Duration = %s, want the 3s the call took", r.Duration)
	}
	if d := deadline.Sub(start); d < 4*time.Second || d > 6*time.Second {
		t.Errorf("the call's deadline was %s away, want about the 5s timeout", d)
	}
}

func TestConcurrentGetsShareOneCall(t *testing.T) {
	release := make(chan struct{})
	arrived := make(chan struct{}, 16)
	var calls atomic.Int32
	fetch := func(context.Context) (int, error) {
		calls.Add(1)
		arrived <- struct{}{}
		<-release
		return 1, nil
	}
	c := NewCache[int](time.Minute, time.Second)

	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.Get(time.Now, fetch)
		}()
	}
	<-arrived
	// Give the other Gets time to call too, if anything let them.
	time.Sleep(200 * time.Millisecond)
	close(release)
	wg.Wait()

	if n := calls.Load(); n != 1 {
		t.Errorf("5 concurrent Gets made %d calls, want 1", n)
	}
}
