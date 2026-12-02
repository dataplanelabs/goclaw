package providers

import (
	"context"
	"time"
)

const (
	DefaultServerErrorRetries = 1
	DefaultServerErrorBase    = 10 * time.Second
	MaxServerErrorRetries     = 5
	MaxServerErrorDelay       = 30 * time.Second
)

// ServerErrorBackoff is the extra wait-and-retry a fallback candidate gets after a
// provider 5xx, on top of the provider client's own short retries, before the
// next candidate is tried. The delay doubles each retry and is capped.
type ServerErrorBackoff struct {
	Retries int
	Base    time.Duration
}

// DefaultServerErrorBackoff waits once, 10s, then moves on.
func DefaultServerErrorBackoff() ServerErrorBackoff {
	return ServerErrorBackoff{Retries: DefaultServerErrorRetries, Base: DefaultServerErrorBase}
}

// Normalized clamps the values so the total wait stays bounded.
func (b ServerErrorBackoff) Normalized() ServerErrorBackoff {
	if b.Retries < 0 {
		b.Retries = 0
	}
	if b.Retries > MaxServerErrorRetries {
		b.Retries = MaxServerErrorRetries
	}
	if b.Base <= 0 {
		b.Base = DefaultServerErrorBase
	}
	if b.Base > MaxServerErrorDelay {
		b.Base = MaxServerErrorDelay
	}
	return b
}

// Delay is the wait before retry n (1-based).
func (b ServerErrorBackoff) Delay(n int) time.Duration {
	d := b.Base
	for i := 1; i < n && d < MaxServerErrorDelay; i++ {
		d *= 2
	}
	return min(d, MaxServerErrorDelay)
}

// TotalWait is the longest the backoff sleeps for one candidate.
func (b ServerErrorBackoff) TotalWait() time.Duration {
	var total time.Duration
	for n := 1; n <= b.Retries; n++ {
		total += b.Delay(n)
	}
	return total
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
