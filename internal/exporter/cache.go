package exporter

import (
	"context"
	"sync"
	"time"
)

// Result is one upstream call's outcome, as a Cache keeps it.
type Result[T any] struct {
	Value    T
	Err      error
	Duration time.Duration
	// Called is true when this Get made the call, so a caller logs a failure
	// once per call rather than once per scrape.
	Called bool
}

// Cache keeps an upstream call's result, failures included, for nine tenths
// of an interval counted from the call's start. Scrapes one interval apart
// therefore each make a call even when their timing wobbles, while scrapes
// closer together share one. Get holds a mutex across the call, so
// concurrent scrapes wait for one call rather than each making their own.
type Cache[T any] struct {
	interval time.Duration
	timeout  time.Duration

	mu        sync.Mutex
	fetched   bool
	fetchedAt time.Time
	last      Result[T]
}

// NewCache returns a cache that calls upstream at most about once per
// interval, each call bounded by timeout.
func NewCache[T any](interval, timeout time.Duration) *Cache[T] {
	return &Cache[T]{interval: interval, timeout: timeout}
}

// Get returns the last result while it is fresh, and otherwise calls fetch.
// now is the clock, which tests replace.
func (c *Cache[T]) Get(now func() time.Time, fetch func(context.Context) (T, error)) Result[T] {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.fetched && now().Sub(c.fetchedAt) < c.interval-c.interval/10 {
		r := c.last
		r.Called = false
		return r
	}

	ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
	defer cancel()
	start := now()
	v, err := fetch(ctx)
	c.last = Result[T]{Value: v, Err: err, Duration: now().Sub(start), Called: true}
	c.fetched = true
	c.fetchedAt = start
	return c.last
}
