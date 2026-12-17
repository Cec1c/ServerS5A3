// Package querycache provides bounded, process-local query caches.
// Values are shared. Treat slices, maps and their contents as immutable.
package querycache

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"
)

type Options struct {
	FreshTTL, StaleTTL time.Duration
	MaxEntries         int
	RefreshTimeout     time.Duration
	Now                func() time.Time
}

type Stats struct {
	Hits, StaleHits, Misses, FlightWaits, RefreshErrors, Evictions uint64
	Entries                                                        int
}

type entry[V any] struct {
	value                  V
	freshUntil, staleUntil time.Time
	access                 uint64
}

type call[V any] struct {
	done  chan struct{}
	value V
	err   error
}

// FlightGroup shares a single load per key. The owning cache mutex protects
// both the lookup and registration, so a miss cannot race a completed fill.
type FlightGroup[K comparable, V any] map[K]*call[V]

type Cache[K comparable, V any] struct {
	opts    Options
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	mu      sync.Mutex
	entries map[K]*entry[V]
	flights FlightGroup[K, V]
	tick    uint64
	stats   Stats
}

func New[K comparable, V any](opts Options) *Cache[K, V] {
	if opts.FreshTTL <= 0 || (opts.StaleTTL != 0 && opts.StaleTTL < opts.FreshTTL) {
		panic("querycache: invalid TTL")
	}
	if opts.StaleTTL == 0 {
		opts.StaleTTL = opts.FreshTTL
	}
	if opts.MaxEntries <= 0 {
		opts.MaxEntries = 256
	}
	if opts.RefreshTimeout <= 0 {
		opts.RefreshTimeout = 15 * time.Second
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Cache[K, V]{opts: opts, ctx: ctx, cancel: cancel, entries: make(map[K]*entry[V]), flights: make(FlightGroup[K, V])}
}

func (c *Cache[K, V]) peekLocked(key K, now time.Time) (v V, fresh, ok bool) {
	e := c.entries[key]
	if e == nil || !now.Before(e.staleUntil) {
		return
	}
	c.tick++
	e.access = c.tick
	return e.value, now.Before(e.freshUntil), true
}

func (c *Cache[K, V]) Peek(key K) (V, bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.peekLocked(key, c.opts.Now())
}

// GetOrLoad returns a value and whether it was served stale. Canceling any
// waiter, including the first, does not cancel work shared by other callers.
func (c *Cache[K, V]) GetOrLoad(ctx context.Context, key K, loader func(context.Context) (V, error)) (V, bool, error) {
	var zero V
	if err := ctx.Err(); err != nil {
		return zero, false, err
	}
	c.mu.Lock()
	if c.ctx.Err() != nil {
		c.mu.Unlock()
		return zero, false, context.Canceled
	}
	v, fresh, ok := c.peekLocked(key, c.opts.Now())
	if fresh {
		c.stats.Hits++
		c.mu.Unlock()
		return v, false, nil
	}
	if ok {
		c.stats.StaleHits++
	} else {
		c.stats.Misses++
	}
	f := c.flights[key]
	if f == nil {
		f = &call[V]{done: make(chan struct{})}
		c.flights[key] = f
		c.wg.Add(1)
		go c.load(key, f, loader)
	} else if !ok {
		c.stats.FlightWaits++
	}
	c.mu.Unlock()
	if ok {
		return v, true, nil
	}
	select {
	case <-ctx.Done():
		return zero, false, ctx.Err()
	case <-f.done:
		return f.value, false, f.err
	}
}

func (c *Cache[K, V]) load(key K, f *call[V], loader func(context.Context) (V, error)) {
	defer c.wg.Done()
	ctx, cancel := context.WithTimeout(c.ctx, c.opts.RefreshTimeout)
	defer cancel()
	defer func() {
		if x := recover(); x != nil {
			f.err = fmt.Errorf("querycache: loader panic: %v", x)
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if f.err == nil {
			f.err = ctx.Err()
		}
		if f.err != nil {
			c.stats.RefreshErrors++
		}
		// An explicit Set/Delete or invalidation detaches older loads. They
		// may finish for existing waiters but cannot repopulate the cache.
		if c.flights[key] == f {
			delete(c.flights, key)
			if f.err == nil {
				c.putLocked(key, f.value)
			}
		}
		close(f.done)
	}()
	f.value, f.err = loader(ctx)
}

func (c *Cache[K, V]) putLocked(key K, v V) {
	now := c.opts.Now()
	if c.entries[key] == nil && len(c.entries) >= c.opts.MaxEntries {
		for k, e := range c.entries {
			if !now.Before(e.staleUntil) {
				delete(c.entries, k)
				c.stats.Evictions++
			}
		}
		if len(c.entries) >= c.opts.MaxEntries {
			keys := make([]K, 0, len(c.entries))
			for k := range c.entries {
				keys = append(keys, k)
			}
			sort.Slice(keys, func(i, j int) bool { return c.entries[keys[i]].access < c.entries[keys[j]].access })
			for _, k := range keys[:max(1, c.opts.MaxEntries/4)] {
				delete(c.entries, k)
				c.stats.Evictions++
			}
		}
	}
	c.tick++
	c.entries[key] = &entry[V]{value: v, freshUntil: now.Add(c.opts.FreshTTL), staleUntil: now.Add(c.opts.StaleTTL), access: c.tick}
}

func (c *Cache[K, V]) Set(key K, v V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ctx.Err() != nil {
		return
	}
	delete(c.flights, key)
	c.putLocked(key, v)
}

func (c *Cache[K, V]) Delete(key K) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, key)
	delete(c.flights, key)
}

func (c *Cache[K, V]) InvalidateAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.entries)
	clear(c.flights)
}

// InvalidateFunc calls match under the cache lock. It must not reenter c.
func (c *Cache[K, V]) InvalidateFunc(match func(K) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.entries {
		if match(k) {
			delete(c.entries, k)
			delete(c.flights, k)
		}
	}
	for k := range c.flights {
		if match(k) {
			delete(c.flights, k)
		}
	}
}

func (c *Cache[K, V]) Stats() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.stats
	s.Entries = len(c.entries)
	return s
}

func (c *Cache[K, V]) Close() {
	c.mu.Lock()
	c.cancel()
	clear(c.entries)
	clear(c.flights)
	c.mu.Unlock()
	c.wg.Wait()
}
