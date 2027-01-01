package main

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"tryxds/internal/mesh"
)

func fixed(ms, workers, queue uint32) mesh.Work {
	return mesh.Work{Service: "inventory", MedianMs: ms, P99Ms: ms, Workers: workers, Queue: queue}
}

func TestPoolQueuesThenRejects(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p pool
		p.set(fixed(100, 2, 1))
		start := time.Now()
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() { p.do(t.Context(), time.Time{}) })
			synctest.Wait()
		}
		if c := p.counters(); c.Busy != 2 || c.Queued != 1 || c.Rejected != 1 {
			t.Errorf("while busy: %+v", c)
		}
		wg.Wait()
		if c := p.counters(); c.Arrived != 4 || c.Done != 3 || c.Busy != 0 || c.Wasted != 0 {
			t.Errorf("at the end: %+v", c)
		}
		if took := time.Since(start); took != 200*time.Millisecond {
			t.Errorf("took %v", took)
		}
	})
}

func TestPoolFinishesWorkNobodyWaitsFor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p pool
		p.set(fixed(100, 1, 10))
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		start := time.Now()
		p.do(ctx, time.Time{})
		if c := p.counters(); c.Wasted != 1 || time.Since(start) != 100*time.Millisecond {
			t.Errorf("after %v: %+v", time.Since(start), c)
		}
	})
}

func TestPoolKeepsQueueWhenWorkChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p pool
		p.set(fixed(1000, 1, 10))
		var wg sync.WaitGroup
		for range 3 {
			wg.Go(func() { p.do(t.Context(), time.Time{}) })
		}
		synctest.Wait()
		start := time.Now()
		p.set(fixed(100, 1, 10))
		if c := p.counters(); c.Queued != 2 {
			t.Errorf("queued = %d", c.Queued)
		}
		wg.Wait()
		if took := time.Since(start); took != 1200*time.Millisecond {
			t.Errorf("took %v", took)
		}

		p.set(mesh.Work{})
		if r := p.do(t.Context(), time.Time{}); r != unlimited {
			t.Error("still limited")
		}
	})
}

func TestPoolCanStopWhenCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p pool
		w := fixed(100, 1, 10)
		w.StopsWhenCancelled = true
		p.set(w)
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		start := time.Now()
		var wg sync.WaitGroup
		for range 3 {
			wg.Go(func() { p.do(ctx, time.Time{}) })
		}
		wg.Wait()
		// Only one had a worker. The others left the queue.
		if c := p.counters(); time.Since(start) != 50*time.Millisecond || c.Done != 1 || c.Wasted != 1 || c.Busy != 0 || c.Queued != 0 {
			t.Errorf("after %v: %+v", time.Since(start), c)
		}
	})
}

func TestPoolTurnsDownWhatItCannotFinishInTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p pool
		p.set(fixed(100, 1, 10))
		deadline := time.Now().Add(150 * time.Millisecond)
		results := make([]result, 3)
		var wg sync.WaitGroup
		for n := range results {
			wg.Go(func() { results[n] = p.do(t.Context(), deadline) })
			synctest.Wait()
		}
		start := time.Now()
		wg.Wait()
		// After the first one 50 ms are left, and turning the others down takes no time.
		if results[0] != done || results[1] != expired || results[2] != expired || time.Since(start) != 100*time.Millisecond {
			t.Errorf("%v after %v", results, time.Since(start))
		}
		if c := p.counters(); c.Expired != 2 || c.Done != 1 || c.Busy != 0 || c.Queued != 0 {
			t.Errorf("%+v", c)
		}
	})
}
