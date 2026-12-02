// Package cloudwatch holds the domain logic of the OpenCloudWatch service:
// a multi-tenant metric store on the shared kv backends (pkgs/v1/common/kv)
// with CloudWatch semantics (Namespace + MetricName + Dimensions, statistics,
// periods). Intakes (CloudWatch PutMetricData, Datadog, OTLP, Prometheus
// remote_write, StatsD) convert their payloads to model.Datum and call Put;
// readers use ListMetrics, Query and Samples. Wire-protocol concerns live in
// apps/go/cloudwatch/server.
package cloudwatch

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

const seriesBucket = "cw_series"

// seriesTouchInterval bounds how often a series record is rewritten only to
// refresh LastSeen (ListMetrics RecentlyActive has a 3-hour granularity).
const seriesTouchInterval = time.Minute

// maxFuture is how far ahead of the clock data points are accepted.
const maxFuture = 14 * 24 * time.Hour

// Retention configures how long each tier keeps data.
type Retention struct {
	Raw    time.Duration
	Minute time.Duration
	Hour   time.Duration
}

// DefaultRetention keeps raw 1-second data for 24 hours, 1-minute rollups for
// 15 days and 1-hour rollups for 63 days (the CloudWatch tiers).
var DefaultRetention = Retention{Raw: 24 * time.Hour, Minute: 15 * 24 * time.Hour, Hour: 63 * 24 * time.Hour}

// Options configures an Engine.
type Options struct {
	Retention Retention
	// Region is used in alarm ARNs (default us-east-1).
	Region string
	// Now overrides the clock (tests).
	Now func() time.Time
}

// Engine stores and queries metrics.
type Engine struct {
	store kv.Store
	tiers []Tier
	now   func() time.Time

	// writeMu serializes Put so read-modify-write of chunks never races,
	// whatever the kv backend's isolation level.
	writeMu sync.Mutex
	// alarmMu serializes alarm read-modify-write transactions.
	alarmMu sync.Mutex
	region  string
}

// New creates an engine on top of a kv store.
func New(store kv.Store, opts Options) *Engine {
	r := opts.Retention
	if r.Raw <= 0 {
		r.Raw = DefaultRetention.Raw
	}
	if r.Minute <= 0 {
		r.Minute = DefaultRetention.Minute
	}
	if r.Hour <= 0 {
		r.Hour = DefaultRetention.Hour
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	region := opts.Region
	if region == "" {
		region = "us-east-1"
	}
	return &Engine{
		store:  store,
		now:    now,
		region: region,
		tiers: []Tier{
			{Name: "raw", Resolution: time.Second, ChunkSpan: 10 * time.Minute, Retention: r.Raw},
			{Name: "1m", Resolution: time.Minute, ChunkSpan: 6 * time.Hour, Retention: r.Minute},
			{Name: "1h", Resolution: time.Hour, ChunkSpan: 10 * 24 * time.Hour, Retention: r.Hour},
		},
	}
}

// Tiers returns the storage tiers, finest first.
func (e *Engine) Tiers() []Tier { return append([]Tier(nil), e.tiers...) }

// MaxRetention is the retention of the coarsest tier.
func (e *Engine) MaxRetention() time.Duration { return e.tiers[len(e.tiers)-1].Retention }

// ErrInvalidAccount is returned for an empty account or one containing "/".
var ErrInvalidAccount = errors.New("invalid account id")

func checkAccount(account string) error {
	if account == "" || strings.Contains(account, "/") {
		return ErrInvalidAccount
	}
	return nil
}

func seriesKey(account, id string) string { return account + "/" + id }

// PutResult reports what Put stored.
type PutResult struct {
	Accepted int
	// Dropped counts datums outside the retention window or with an empty aggregate.
	Dropped int
}

// Put stores data points for an account. Points older than the coarsest
// retention, more than 2 weeks in the future, or without samples are dropped.
func (e *Engine) Put(_ context.Context, account string, data []model.Datum) (PutResult, error) {
	var res PutResult
	if err := checkAccount(account); err != nil {
		return res, err
	}
	now := e.now()
	oldest := now.Add(-e.MaxRetention())
	newest := now.Add(maxFuture)

	series := map[string]*seriesUpdate{}
	// pending[tier][chunkKey][bucketStart] = merged aggregate of this batch.
	pending := make([]map[string]map[int64]model.Agg, len(e.tiers))
	for i := range pending {
		pending[i] = map[string]map[int64]model.Agg{}
	}

	for _, d := range data {
		if d.Agg.Empty() || !finite(d.Agg) || d.Timestamp.Before(oldest) || d.Timestamp.After(newest) {
			res.Dropped++
			continue
		}
		res.Accepted++
		id := d.Metric.Hash()
		su := series[id]
		if su == nil {
			su = &seriesUpdate{metric: d.Metric, kind: d.Kind, minTS: d.Timestamp, maxTS: d.Timestamp}
			series[id] = su
		}
		if d.Unit != "" && d.Unit != model.UnitNone {
			su.unit = d.Unit
		}
		if d.Timestamp.Before(su.minTS) {
			su.minTS = d.Timestamp
		}
		if d.Timestamp.After(su.maxTS) {
			su.maxTS = d.Timestamp
		}
		for i, t := range e.tiers {
			if d.Timestamp.Before(now.Add(-t.Retention)) {
				continue
			}
			ck := chunkKey(account, id, t.chunkStart(d.Timestamp))
			buckets := pending[i][ck]
			if buckets == nil {
				buckets = map[int64]model.Agg{}
				pending[i][ck] = buckets
			}
			bs := t.bucketStart(d.Timestamp)
			if merged := buckets[bs].Merge(d.Agg); finite(merged) {
				buckets[bs] = merged
			}
		}
	}
	if res.Accepted == 0 {
		return res, nil
	}

	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	err := e.store.Update(func(tx kv.Tx) error {
		for id, su := range series {
			if err := e.upsertSeries(tx, account, id, su, now); err != nil {
				return err
			}
		}
		for i, t := range e.tiers {
			for ck, buckets := range pending[i] {
				if err := mergeChunk(tx, t.bucket(), ck, buckets); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return PutResult{}, err
	}
	return res, nil
}

type seriesUpdate struct {
	metric model.MetricID
	unit   string
	kind   string
	minTS  time.Time
	maxTS  time.Time
}

func (e *Engine) upsertSeries(tx kv.Tx, account, id string, su *seriesUpdate, now time.Time) error {
	key := seriesKey(account, id)
	var s model.Series
	err := kv.GetJSON(tx, seriesBucket, key, &s)
	switch {
	case errors.Is(err, kv.ErrNotFound):
		s = model.Series{ID: id, Metric: su.metric, Unit: su.unit, Kind: su.kind, FirstSeen: now, LastSeen: now, MinTS: su.minTS, MaxTS: su.maxTS}
		return kv.PutJSON(tx, seriesBucket, key, s)
	case err != nil:
		return err
	}
	changed := false
	if su.minTS.Before(s.MinTS) {
		s.MinTS, changed = su.minTS, true
	}
	if su.maxTS.After(s.MaxTS) {
		s.MaxTS, changed = su.maxTS, true
	}
	if su.unit != "" && su.unit != s.Unit {
		s.Unit, changed = su.unit, true
	}
	if su.kind != s.Kind {
		s.Kind, changed = su.kind, true
	}
	if now.Sub(s.LastSeen) >= seriesTouchInterval {
		s.LastSeen, changed = now, true
	}
	if !changed {
		return nil
	}
	return kv.PutJSON(tx, seriesBucket, key, s)
}

func mergeChunk(tx kv.Tx, bucket, key string, buckets map[int64]model.Agg) error {
	var c chunk
	if err := kv.GetJSON(tx, bucket, key, &c); err != nil && !errors.Is(err, kv.ErrNotFound) {
		return err
	}
	if c.B == nil {
		c.B = make(map[int64]*storedAgg, len(buckets))
	}
	for bs, a := range buckets {
		if old, ok := c.B[bs]; ok {
			merged := old.agg().Merge(a)
			if !finite(merged) {
				// Overflow: keep the stored bucket rather than failing the batch.
				continue
			}
			a = merged
		}
		c.B[bs] = toStored(a)
	}
	return kv.PutJSON(tx, bucket, key, c)
}

// finite reports whether an aggregate can be stored (JSON has no NaN/Inf).
func finite(a model.Agg) bool {
	for _, v := range []float64{a.Count, a.Sum, a.Min, a.Max, a.Last} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return true
}

// GetSeries returns the stored series for a metric.
func (e *Engine) GetSeries(account string, metric model.MetricID) (*model.Series, error) {
	return e.GetSeriesByID(account, metric.Hash())
}

// GetSeriesByID returns a stored series by its ID (kv.ErrNotFound if missing).
func (e *Engine) GetSeriesByID(account, id string) (*model.Series, error) {
	if err := checkAccount(account); err != nil {
		return nil, err
	}
	var s model.Series
	err := e.store.View(func(r kv.Reader) error {
		return kv.GetJSON(r, seriesBucket, seriesKey(account, id), &s)
	})
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// AllSeries returns every series of an account.
func (e *Engine) AllSeries(account string) ([]model.Series, error) {
	if err := checkAccount(account); err != nil {
		return nil, err
	}
	var out []model.Series
	err := e.store.View(func(r kv.Reader) error {
		var err error
		out, err = kv.ListJSON[model.Series](r, seriesBucket, account+"/")
		return err
	})
	return out, err
}

// Accounts returns the account IDs that have at least one series.
func (e *Engine) Accounts() ([]string, error) {
	seen := map[string]bool{}
	var out []string
	err := e.store.View(func(r kv.Reader) error {
		entries, err := r.List(seriesBucket, "")
		if err != nil {
			return err
		}
		for _, en := range entries {
			if i := strings.IndexByte(en.Key, '/'); i > 0 && !seen[en.Key[:i]] {
				seen[en.Key[:i]] = true
				out = append(out, en.Key[:i])
			}
		}
		return nil
	})
	return out, err
}

// DeleteSeries removes a series and all its data points.
func (e *Engine) DeleteSeries(account, id string) error {
	if err := checkAccount(account); err != nil {
		return err
	}
	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	return e.store.Update(func(tx kv.Tx) error {
		if err := tx.Delete(seriesBucket, seriesKey(account, id)); err != nil {
			return err
		}
		for _, t := range e.tiers {
			entries, err := tx.List(t.bucket(), seriesKey(account, id)+"/")
			if err != nil {
				return err
			}
			for _, en := range entries {
				if err := tx.Delete(t.bucket(), en.Key); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// String implements fmt.Stringer for logs.
func (t Tier) String() string {
	return fmt.Sprintf("%s (resolution %s, retention %s)", t.Name, t.Resolution, t.Retention)
}
