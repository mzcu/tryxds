package main

import (
	"context"
	"slices"
	"sync"
	"time"

	"tryxds/internal/mesh"
	"tryxds/internal/telemetry"
)

// pool does work with a limited number of workers. Requests wait for one in order.
type pool struct {
	mu       sync.Mutex
	work     mesh.Work // no limits while the service is empty
	waiting  []chan struct{}
	busy     int64
	arrived  int64
	rejected int64
	expired  int64
	done     int64
	wasted   int64
}

// set changes the work for requests that did not start yet. The ones waiting stay.
func (p *pool) set(w mesh.Work) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.work = w
	p.admit()
}

// result is what became of a request.
type result int

const (
	unlimited result = iota // no limits, so nothing was done
	done
	queueFull
	expired // the work would not have been done by the deadline
)

// do takes as long as the work for one request, including the wait for a worker.
//
// When it is a request's turn, and the work usually takes longer than what is left until
// the deadline, it is turned down. A zero deadline is unknown.
//
// If ctx is done, what a worker did counts as wasted. Whether it goes on is up to
// mesh.Work.
func (p *pool) do(ctx context.Context, deadline time.Time) result {
	p.mu.Lock()
	if p.work.Service == "" {
		p.mu.Unlock()
		return unlimited
	}
	p.arrived++
	if p.busy >= int64(p.work.Workers) && len(p.waiting) >= int(p.work.Queue) {
		p.rejected++
		p.mu.Unlock()
		return queueFull
	}
	var cancelled <-chan struct{} // never, if nil
	if p.work.StopsWhenCancelled {
		cancelled = ctx.Done()
	}
	turn := make(chan struct{})
	p.waiting = append(p.waiting, turn)
	p.admit()
	p.mu.Unlock()
	select {
	case <-turn:
	case <-cancelled:
		if p.leave(turn) {
			return done // nobody is there for the answer
		}
	}

	p.mu.Lock()
	if cancelled != nil && ctx.Err() != nil { // at the same moment as its turn came
		p.busy--
		p.admit()
		p.mu.Unlock()
		return done
	}
	usual := time.Duration(p.work.MedianMs) * time.Millisecond
	if !deadline.IsZero() && time.Until(deadline) < usual {
		p.expired++
		p.busy--
		p.admit()
		p.mu.Unlock()
		return expired
	}
	var d time.Duration
	if p.work.Service != "" { // or the limits were lifted in the meantime
		d = p.work.Time()
	}
	p.mu.Unlock()
	select {
	case <-time.After(d):
	case <-cancelled:
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.busy--
	p.done++
	if ctx.Err() != nil {
		p.wasted++
	}
	p.admit()
	return done
}

// leave gives up a place in the queue. It returns false if it was this one's turn already.
func (p *pool) leave(turn chan struct{}) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := slices.Index(p.waiting, turn)
	if n < 0 {
		return false
	}
	p.waiting = slices.Delete(p.waiting, n, n+1)
	return true
}

// admit gives free workers to the requests that waited longest. Needs the lock.
func (p *pool) admit() {
	for len(p.waiting) > 0 && (p.work.Service == "" || p.busy < int64(p.work.Workers)) {
		p.busy++
		close(p.waiting[0])
		p.waiting = p.waiting[1:]
	}
}

func (p *pool) counters() telemetry.AppCounters {
	p.mu.Lock()
	defer p.mu.Unlock()
	return telemetry.AppCounters{
		Arrived: p.arrived, Rejected: p.rejected, Expired: p.expired, Done: p.done, Wasted: p.wasted,
		Busy: p.busy, Queued: int64(len(p.waiting)),
	}
}
