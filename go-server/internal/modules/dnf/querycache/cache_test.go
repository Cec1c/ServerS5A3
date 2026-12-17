package querycache

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func eventually(t *testing.T, ok func() bool) {
	t.Helper()
	until := time.Now().Add(3 * time.Second)
	for !ok() {
		if time.Now().After(until) {
			t.Fatal("timeout")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestFlight50AndCancel(t *testing.T) {
	c := New[string, int](Options{FreshTTL: time.Minute})
	defer c.Close()
	var calls atomic.Int32
	ready := make(chan struct{})
	loader := func(ctx context.Context) (int, error) {
		calls.Add(1)
		select {
		case <-ready:
			return 99, nil
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			v, stale, err := c.GetOrLoad(t.Context(), "k", loader)
			if v != 99 || stale || err != nil {
				t.Errorf("miss %d %t %v", v, stale, err)
			}
		})
	}
	eventually(t, func() bool { return c.Stats().FlightWaits == 49 })
	close(ready)
	wg.Wait()
	v, stale, err := c.GetOrLoad(t.Context(), "k", loader)
	if calls.Load() != 1 || v != 99 || stale || err != nil || c.Stats().Hits != 1 {
		t.Fatalf("%+v %d calls", c.Stats(), calls.Load())
	}

	ready = make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, _, err := c.GetOrLoad(ctx, "second", loader); done <- err }()
	eventually(t, func() bool { return calls.Load() == 2 })
	wg.Go(func() {
		v, _, e := c.GetOrLoad(t.Context(), "second", loader)
		if e != nil || v != 99 {
			t.Errorf("second waiter %d %v", v, e)
		}
	})
	eventually(t, func() bool { return c.Stats().FlightWaits == 50 })
	cancel()
	if !errors.Is(<-done, context.Canceled) {
		t.Fatal("caller failed to cancel")
	}
	close(ready)
	wg.Wait()
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
}

func TestSWRAndErrors(t *testing.T) {
	var tick atomic.Int64
	c := New[int, int](Options{FreshTTL: time.Second, StaleTTL: 3 * time.Second, Now: func() time.Time { return time.Unix(tick.Load(), 0) }})
	defer c.Close()
	c.Set(1, 1)
	tick.Store(1)
	var calls atomic.Int32
	slow := func(context.Context) (int, error) { calls.Add(1); time.Sleep(200 * time.Millisecond); return 2, nil }
	for range 10 {
		start := time.Now()
		v, s, e := c.GetOrLoad(t.Context(), 1, slow)
		if e != nil || !s || v != 1 || time.Since(start) >= 20*time.Millisecond {
			t.Fatalf("stale %v %v %v %v", v, s, e, time.Since(start))
		}
	}
	eventually(t, func() bool { v, f, _ := c.Peek(1); return v == 2 && f })
	if v, s, e := c.GetOrLoad(t.Context(), 1, slow); v != 2 || s || e != nil || calls.Load() != 1 {
		t.Fatal(v, s, e, calls.Load())
	}
	tick.Store(2)
	fail := func(context.Context) (int, error) { return 0, errors.New("failed") }
	c.GetOrLoad(t.Context(), 1, fail)
	eventually(t, func() bool { return c.Stats().RefreshErrors == 1 })
	if v, f, ok := c.Peek(1); !ok || f || v != 2 {
		t.Fatal(v, f, ok)
	}
	tick.Store(4)
	for _, load := range []func(context.Context) (int, error){fail, func(context.Context) (int, error) { panic("test") }} {
		if _, _, e := c.GetOrLoad(t.Context(), 1, load); e == nil {
			t.Fatal("lost error")
		}
		if _, _, ok := c.Peek(1); ok {
			t.Fatal("cached failure")
		}
	}
}

func TestBoundedAndInvalidate(t *testing.T) {
	now := time.Now()
	c := New[int, int](Options{FreshTTL: time.Second, MaxEntries: 8, Now: func() time.Time { return now }})
	defer c.Close()
	for i := range 8 {
		c.Set(i, i)
	}
	c.Peek(0)
	c.Set(8, 8)
	if st := c.Stats(); st.Entries != 7 || st.Evictions != 2 {
		t.Fatal(st)
	}
	if _, _, ok := c.Peek(0); !ok {
		t.Fatal("lost hot key")
	}
	c.Set(9, 9)
	now = now.Add(time.Second)
	c.Set(10, 10)
	if c.Stats().Entries != 1 {
		t.Fatal(c.Stats())
	}
	c.Set(11, 11)
	c.InvalidateFunc(func(k int) bool { return k%2 == 0 })
	if _, _, ok := c.Peek(10); ok {
		t.Fatal("predicate")
	}
	c.Delete(11)
	if c.Stats().Entries != 0 {
		t.Fatal(c.Stats())
	}
}

func TestInFlightInvalidationAndClose(t *testing.T) {
	c := New[int, int](Options{FreshTTL: time.Second})
	defer c.Close()
	var wg sync.WaitGroup
	started := make(chan struct{})
	wg.Go(func() {
		c.GetOrLoad(t.Context(), 1, func(ctx context.Context) (int, error) { close(started); <-ctx.Done(); return 1, nil })
	})
	<-started
	c.InvalidateAll()
	if v, _, e := c.GetOrLoad(t.Context(), 1, func(context.Context) (int, error) { return 2, nil }); v != 2 || e != nil {
		t.Fatal(v, e)
	}
	for range 20 {
		wg.Go(func() {
			c.Set(2, 1)
			c.InvalidateFunc(func(k int) bool { return k == 2 })
			c.InvalidateAll()
			c.Close()
		})
	}
	wg.Wait()
	if c.Stats().Entries != 0 {
		t.Fatal("late write after close")
	}
	if _, _, err := c.GetOrLoad(t.Context(), 1, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
