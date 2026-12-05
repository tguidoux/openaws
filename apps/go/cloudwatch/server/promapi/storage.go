// Package promapi serves a subset of the Prometheus HTTP API on top of the
// OpenCloudWatch engine, so Grafana (Prometheus data source) and other
// PromQL clients can read every metric whatever its intake:
//
//	GET|POST /api/v1/query, /api/v1/query_range
//	GET|POST /api/v1/series, /api/v1/labels, GET /api/v1/label/<name>/values
//	GET      /api/v1/metadata, /api/v1/status/buildinfo
//
// A metric is exposed as __name__ = sanitized MetricName,
// cloudwatch_namespace = Namespace, plus one label per dimension (sanitized
// names). Each stored bucket becomes one sample whose value is the bucket's
// Sum for counters and its last value otherwise.
package promapi

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/metricmath"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/promql"
)

// Labels returns the Prometheus labels of a series.
func Labels(s model.Series) promql.Labels {
	m := map[string]string{
		promql.NameLabel:         promql.SanitizeMetricName(s.Metric.MetricName),
		model.PromNamespaceLabel: s.Metric.Namespace,
	}
	for _, d := range s.Metric.Dimensions {
		name := promql.SanitizeLabelName(d.Name)
		if name == promql.NameLabel || name == model.PromNamespaceLabel {
			name = "dim_" + name
		}
		if _, dup := m[name]; dup {
			// Two dimensions sanitized to the same name: keep both distinct.
			name = name + "_"
		}
		m[name] = d.Value
	}
	return promql.NewLabels(m)
}

// storage adapts the engine to promql.Storage for one account.
type storage struct {
	engine  *cloudwatch.Engine
	account string
}

// matching returns the series of the account matching all matchers.
func (s storage) matching(matchers []*promql.Matcher, mint, maxt int64) ([]model.Series, []promql.Labels, error) {
	all, err := s.engine.AllSeries(s.account)
	if err != nil {
		return nil, nil, err
	}
	// Restrict by namespace/name first when an equality matcher allows it.
	var series []model.Series
	var labels []promql.Labels
	for _, ser := range all {
		if mint != 0 && (ser.MaxTS.UnixMilli() < mint-int64(time.Hour/time.Millisecond) || ser.MinTS.UnixMilli() > maxt) {
			continue
		}
		ls := Labels(ser)
		if promql.MatchLabels(matchers, ls) {
			series = append(series, ser)
			labels = append(labels, ls)
		}
	}
	return series, labels, nil
}

// Select implements promql.Storage.
func (s storage) Select(ctx context.Context, matchers []*promql.Matcher, mint, maxt int64) ([]promql.Series, error) {
	series, labels, err := s.matching(matchers, mint, maxt)
	if err != nil {
		return nil, err
	}
	out := make([]promql.Series, 0, len(series))
	for i, ser := range series {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		samples, tier, err := s.engine.Samples(s.account, ser.ID, time.UnixMilli(mint), time.UnixMilli(maxt))
		if err != nil {
			return nil, err
		}
		if len(samples) == 0 {
			continue
		}
		ps := promql.Series{Labels: labels[i], Points: make([]promql.Point, 0, len(samples))}
		var running float64
		for _, smp := range samples {
			// A sample is stamped at the end of its bucket, like a scrape.
			t := smp.T.Add(tier.Resolution).UnixMilli()
			if tier.Resolution == time.Second {
				t = smp.Agg.LastT
				if t < smp.T.UnixMilli() {
					t = smp.T.UnixMilli()
				}
			}
			if t > maxt {
				t = maxt
			}
			v := smp.Agg.Last
			if ser.Kind == model.KindCounter {
				// Counters are stored as increments: expose a running total so
				// rate()/increase() work as with a Prometheus counter.
				running += smp.Agg.Sum
				v = running
			}
			if n := len(ps.Points); n > 0 && ps.Points[n-1].T >= t {
				ps.Points[n-1].V = v
				continue
			}
			ps.Points = append(ps.Points, promql.Point{T: t, V: v})
		}
		out = append(out, ps)
	}
	return out, nil
}

// RangeSeries runs a PromQL range query for an account and returns one
// metric math series per result, labelled with its label set, so dashboard
// widgets can mix PromQL with CloudWatch metrics, metric math and Metrics
// Insights (see pkgs/v1/cloudwatch/dashboard).
func RangeSeries(engine *cloudwatch.Engine, pe *promql.Engine) func(ctx context.Context, account, query string, start, end time.Time, step time.Duration) ([]metricmath.Series, error) {
	return func(ctx context.Context, account, query string, start, end time.Time, step time.Duration) ([]metricmath.Series, error) {
		res, err := pe.RangeQuery(ctx, storage{engine, account}, query, start, end, step)
		if err != nil {
			return nil, err
		}
		var src []promql.Series
		switch res.Type {
		case promql.ValueMatrix:
			src = res.Matrix
		case promql.ValueVector:
			src = res.Vector
		case promql.ValueScalar:
			src = []promql.Series{{Points: []promql.Point{res.Scalar}}}
		}
		out := make([]metricmath.Series, 0, len(src))
		for _, s := range src {
			ms := metricmath.Series{Label: labelString(s.Labels)}
			for _, p := range s.Points {
				// A point covers the step before it: stamp it with the start of
				// that step, like a CloudWatch period.
				t := p.T/1000 - int64(step/time.Second)
				if t < start.Unix() {
					continue
				}
				ms.Times = append(ms.Times, t)
				ms.Values = append(ms.Values, p.V)
			}
			out = append(out, ms)
		}
		return out, nil
	}
}

func labelString(ls promql.Labels) string {
	m := ls.Map()
	name := m[promql.NameLabel]
	keys := make([]string, 0, len(m))
	for k := range m {
		if k != promql.NameLabel {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%q", k, m[k]))
	}
	if len(parts) == 0 {
		return name
	}
	return name + "{" + strings.Join(parts, ", ") + "}"
}
