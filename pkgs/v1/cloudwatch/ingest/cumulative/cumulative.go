// Package cumulative converts cumulative streams (OTLP cumulative sums and
// histograms) to per-interval deltas, which is how OpenCloudWatch stores
// counters (the CloudWatch Sum statistic is then the increase over a period).
//
// The first point of a stream only sets the baseline, unless the stream
// started after the tracker was created (its start time is known and later
// than the tracker's), in which case the whole value is the first delta.
// A value going down, or a new start time, is a reset: the new value is the delta.
package cumulative

import (
	"sync"
	"time"
)

// DefaultTTL is how long an idle stream is remembered.
const DefaultTTL = time.Hour

// Tracker remembers the last value of each cumulative stream. It is safe for
// concurrent use.
type Tracker struct {
	mu      sync.Mutex
	streams map[string]*state
	created time.Time
	ttl     time.Duration
	now     func() time.Time
	ops     int
}

type state struct {
	start  int64
	values []float64
	seen   time.Time
}

// New creates a tracker. ttl <= 0 uses DefaultTTL.
func New(ttl time.Duration) *Tracker {
	return NewWithClock(ttl, time.Now)
}

// NewWithClock creates a tracker with a custom clock (tests).
func NewWithClock(ttl time.Duration, now func() time.Time) *Tracker {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	return &Tracker{streams: map[string]*state{}, created: now(), ttl: ttl, now: now}
}

// Delta returns the per-component deltas of a cumulative stream (values are
// e.g. [count, sum, bucket0, bucket1, ...]). start is the stream start time
// in unix nanoseconds (0 when unknown). ok is false when the point only sets
// the baseline.
func (t *Tracker) Delta(key string, start int64, values []float64) (deltas []float64, ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	t.sweep(now)
	cur := append([]float64(nil), values...)
	prev, found := t.streams[key]
	t.streams[key] = &state{start: start, values: cur, seen: now}
	if !found {
		if start > 0 && start >= t.created.UnixNano() {
			return cur, true
		}
		return nil, false
	}
	reset := len(prev.values) != len(cur) || (start != 0 && prev.start != 0 && start != prev.start)
	if !reset {
		for i := range cur {
			if cur[i] < prev.values[i] {
				reset = true
				break
			}
		}
	}
	if reset {
		return cur, true
	}
	deltas = make([]float64, len(cur))
	for i := range cur {
		deltas[i] = cur[i] - prev.values[i]
	}
	return deltas, true
}

// Len returns the number of tracked streams.
func (t *Tracker) Len() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.streams)
}

// sweep drops idle streams every 1024 operations.
func (t *Tracker) sweep(now time.Time) {
	t.ops++
	if t.ops%1024 != 0 {
		return
	}
	for k, s := range t.streams {
		if now.Sub(s.seen) > t.ttl {
			delete(t.streams, k)
		}
	}
}
