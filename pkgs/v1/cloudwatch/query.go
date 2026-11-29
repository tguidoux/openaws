package cloudwatch

import (
	"errors"
	"sort"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// Bucket is the aggregate of one period.
type Bucket struct {
	Start time.Time
	Agg   model.Agg
}

// tierFor picks the finest tier that still holds data at start and whose
// resolution divides period. When none matches (e.g. a 10-second period on
// month-old data), the coarsest tier that still covers start is used.
func (e *Engine) tierFor(start time.Time, period time.Duration) Tier {
	age := e.now().Sub(start)
	for _, t := range e.tiers {
		if age <= t.Retention && period >= t.Resolution && period%t.Resolution == 0 {
			return t
		}
	}
	for _, t := range e.tiers {
		if age <= t.Retention {
			return t
		}
	}
	return e.tiers[len(e.tiers)-1]
}

// Query returns the per-period aggregates of a series in [start, end),
// periods aligned on multiples of period since the Unix epoch, sorted by
// time. Periods without data are omitted.
func (e *Engine) Query(account, seriesID string, start, end time.Time, period time.Duration) ([]Bucket, error) {
	if err := checkAccount(account); err != nil {
		return nil, err
	}
	if period < time.Second {
		period = time.Second
	}
	t := e.tierFor(start, period)
	raw, err := e.readBuckets(t, account, seriesID, start, end)
	if err != nil {
		return nil, err
	}
	ps := int64(period / time.Second)
	merged := map[int64]model.Agg{}
	for bs, a := range raw {
		p := bs - mod(bs, ps)
		merged[p] = merged[p].Merge(a)
	}
	out := make([]Bucket, 0, len(merged))
	for p, a := range merged {
		out = append(out, Bucket{Start: time.Unix(p, 0).UTC(), Agg: a})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	return out, nil
}

// Sample is one raw-ish data point: the aggregate of one storage bucket.
type Sample struct {
	T   time.Time
	Agg model.Agg
}

// Samples returns the stored buckets of a series in [start, end] at the
// finest tier that covers start (used by the Prometheus query API, which
// needs individual samples rather than periods).
func (e *Engine) Samples(account, seriesID string, start, end time.Time) ([]Sample, Tier, error) {
	if err := checkAccount(account); err != nil {
		return nil, Tier{}, err
	}
	t := e.tierFor(start, time.Second)
	raw, err := e.readBuckets(t, account, seriesID, start, end.Add(time.Nanosecond))
	if err != nil {
		return nil, t, err
	}
	out := make([]Sample, 0, len(raw))
	for bs, a := range raw {
		out = append(out, Sample{T: time.Unix(bs, 0).UTC(), Agg: a})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].T.Before(out[j].T) })
	return out, t, nil
}

// readBuckets loads every stored bucket of a series in [start, end) from one tier.
func (e *Engine) readBuckets(t Tier, account, seriesID string, start, end time.Time) (map[int64]model.Agg, error) {
	out := map[int64]model.Agg{}
	// Never probe chunks outside what the tier can hold (bounds the work of
	// unbounded ranges such as EndTime=year 9999).
	now := e.now()
	if oldest := now.Add(-t.Retention - t.ChunkSpan); start.Before(oldest) {
		start = oldest
	}
	if newest := now.Add(maxFuture + t.ChunkSpan); end.After(newest) {
		end = newest
	}
	if !end.After(start) {
		return out, nil
	}
	s, eUnix := start.Unix(), end.Unix()
	if end.Nanosecond() > 0 {
		eUnix++
	}
	err := e.store.View(func(r kv.Reader) error {
		span := int64(t.ChunkSpan / time.Second)
		for cs := t.chunkStart(start); cs < eUnix; cs += span {
			var c chunk
			err := kv.GetJSON(r, t.bucket(), chunkKey(account, seriesID, cs), &c)
			if errors.Is(err, kv.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			for bs, a := range c.B {
				// A bucket belongs to the range when its start is in it; the
				// first bucket may start before `start` when start is not aligned.
				if bs+int64(t.Resolution/time.Second) <= s || bs >= eUnix {
					continue
				}
				out[bs] = a.agg()
			}
		}
		return nil
	})
	return out, err
}

// Compact applies retention: it deletes the chunks every tier no longer
// keeps, and series that have no data left in any tier. It returns the
// number of deleted chunks and series.
func (e *Engine) Compact() (chunks, series int, err error) {
	accounts, err := e.Accounts()
	if err != nil {
		return 0, 0, err
	}
	now := e.now()
	for _, account := range accounts {
		all, err := e.AllSeries(account)
		if err != nil {
			return chunks, series, err
		}
		for _, s := range all {
			n, removed, err := e.compactSeries(account, s, now)
			if err != nil {
				return chunks, series, err
			}
			chunks += n
			if removed {
				series++
			}
		}
	}
	return chunks, series, nil
}

func (e *Engine) compactSeries(account string, s model.Series, now time.Time) (int, bool, error) {
	coarsest := e.tiers[len(e.tiers)-1]
	if s.MaxTS.Before(now.Add(-coarsest.Retention)) {
		return 0, true, e.DeleteSeries(account, s.ID)
	}
	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	deleted := 0
	err := e.store.Update(func(tx kv.Tx) error {
		var cur model.Series
		if err := kv.GetJSON(tx, seriesBucket, seriesKey(account, s.ID), &cur); err != nil {
			if errors.Is(err, kv.ErrNotFound) {
				return nil
			}
			return err
		}
		if cur.Purged == nil {
			cur.Purged = map[string]int64{}
		}
		changed := false
		for _, t := range e.tiers {
			span := int64(t.ChunkSpan / time.Second)
			// Chunks entirely older than the retention cutoff are removed.
			cutoff := t.chunkStart(now.Add(-t.Retention))
			from, ok := cur.Purged[t.Name]
			if !ok || from < t.chunkStart(cur.MinTS) {
				from = t.chunkStart(cur.MinTS)
			}
			for cs := from; cs < cutoff; cs += span {
				key := chunkKey(account, s.ID, cs)
				if _, err := tx.Get(t.bucket(), key); err == nil {
					if err := tx.Delete(t.bucket(), key); err != nil {
						return err
					}
					deleted++
				} else if !errors.Is(err, kv.ErrNotFound) {
					return err
				}
			}
			if cutoff > from {
				cur.Purged[t.Name] = cutoff
				changed = true
			}
		}
		if !changed {
			return nil
		}
		return kv.PutJSON(tx, seriesBucket, seriesKey(account, s.ID), cur)
	})
	return deleted, false, err
}
