package crawler

import (
	"context"
	"math/rand/v2"
	"sync"
	"time"
)

// limiter spaces request start times according to delay, random delay and a
// maximum request rate. It is safe for concurrent use by all workers and
// auxiliary fetchers of one target.
type limiter struct {
	mu          sync.Mutex
	delay       time.Duration
	randomDelay time.Duration
	interval    time.Duration
	next        time.Time
	rng         *rand.Rand
}

func newLimiter(delay, randomDelay time.Duration, ratePerSecond float64, seed uint64) *limiter {
	l := &limiter{delay: delay, randomDelay: randomDelay}
	if ratePerSecond > 0 {
		l.interval = time.Duration(float64(time.Second) / ratePerSecond)
	}
	l.rng = rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	return l
}

// wait blocks until the next request slot or ctx cancellation. Each call
// reserves a slot atomically so concurrent workers are paced.
func (l *limiter) wait(ctx context.Context) error {
	if l == nil {
		return ctx.Err()
	}
	if l.delay == 0 && l.randomDelay == 0 && l.interval == 0 {
		return ctx.Err()
	}
	l.mu.Lock()
	now := time.Now()
	slot := l.next
	if slot.Before(now) {
		slot = now
	}
	spacing := l.delay
	if l.randomDelay > 0 {
		spacing += time.Duration(l.rng.Int64N(int64(l.randomDelay) + 1))
	}
	if l.interval > spacing {
		spacing = l.interval
	}
	l.next = slot.Add(spacing)
	l.mu.Unlock()

	d := time.Until(slot)
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// sleepCtx sleeps for d or until ctx is canceled.
func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
