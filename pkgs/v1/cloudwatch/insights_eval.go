package cloudwatch

import (
	"math"
	"sort"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/insights"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/metricmath"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
)

// insightsAccountKey is the Metrics Insights label of the account.
const insightsAccountKey = "AWS.AccountId"

// insightsOtherGroup is the group value of metrics without a GROUP BY label.
const insightsOtherGroup = "Other"

// EvalInsights evaluates a Metrics Insights query over the account's
// metrics: matching series are merged per period (so AVG is the average of
// every observation, like CloudWatch), one result per GROUP BY group, sorted
// by ORDER BY (or by group labels) and cut to LIMIT (at most 500).
func (e *Engine) EvalInsights(account string, q *insights.Query, start, end time.Time, period time.Duration) ([]metricmath.Series, error) {
	stat, err := model.ParseStat(insights.Functions[q.Function])
	if err != nil {
		return nil, invalid("%s", err.Error())
	}
	all, err := e.AllSeries(account)
	if err != nil {
		return nil, err
	}
	type group struct {
		values []string
		aggs   map[int64]model.Agg
	}
	groups := map[string]*group{}
	for _, s := range all {
		if !insightsMatches(q, account, s) {
			continue
		}
		if s.MaxTS.Before(start) || !s.MinTS.Before(end) {
			continue
		}
		values := make([]string, len(q.GroupBy))
		for i, k := range q.GroupBy {
			v, ok := insightsLabel(account, s.Metric, k)
			if !ok {
				v = insightsOtherGroup
			}
			values[i] = v
		}
		key := strings.Join(values, "\x1f")
		g := groups[key]
		if g == nil {
			g = &group{values: values, aggs: map[int64]model.Agg{}}
			groups[key] = g
		}
		buckets, err := e.Query(account, s.ID, start, end, period)
		if err != nil {
			return nil, err
		}
		for _, b := range buckets {
			t := b.Start.Unix()
			g.aggs[t] = g.aggs[t].Merge(b.Agg)
		}
	}

	out := make([]metricmath.Series, 0, len(groups))
	for _, g := range groups {
		s := metricmath.Series{Label: strings.Join(g.values, " ")}
		times := make([]int64, 0, len(g.aggs))
		for t := range g.aggs {
			times = append(times, t)
		}
		sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
		for _, t := range times {
			if v, ok := stat.Compute(g.aggs[t]); ok {
				s.Times = append(s.Times, t)
				s.Values = append(s.Values, v)
			}
		}
		if len(q.GroupBy) == 0 || len(s.Times) > 0 {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	if q.OrderBy != "" {
		score := make(map[string]float64, len(out))
		for _, s := range out {
			score[s.Label] = orderScore(q.OrderBy, s.Values)
		}
		sort.SliceStable(out, func(i, j int) bool {
			a, b := score[out[i].Label], score[out[j].Label]
			if q.OrderDesc {
				return a > b
			}
			return a < b
		})
	}
	limit := insights.MaxLimit
	if q.Limit > 0 {
		limit = q.Limit
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// insightsMatches applies FROM, SCHEMA and WHERE to a series.
func insightsMatches(q *insights.Query, account string, s model.Series) bool {
	if s.Metric.Namespace != q.Namespace || s.Metric.MetricName != q.MetricName {
		return false
	}
	if q.Schema {
		if len(s.Metric.Dimensions) != len(q.SchemaKeys) {
			return false
		}
		for _, k := range q.SchemaKeys {
			if _, ok := s.Metric.Dimension(k); !ok {
				return false
			}
		}
	}
	for _, c := range q.Where {
		if c.CurrentAccount {
			c.Value = account
		}
		v, ok := insightsLabel(account, s.Metric, c.Key)
		if !c.Match(v, ok) {
			return false
		}
	}
	return true
}

// insightsLabel returns a label of a metric: a dimension, or the account
// (AWS.AccountId). Resource tags (tag.<key>) are not stored, so they never
// match.
func insightsLabel(account string, m model.MetricID, key string) (string, bool) {
	if key == insightsAccountKey {
		return account, true
	}
	return m.Dimension(key)
}

// orderScore reduces a series to the ORDER BY value.
func orderScore(fn string, vs []float64) float64 {
	if len(vs) == 0 {
		return math.Inf(-1)
	}
	sum, mn, mx := 0.0, math.Inf(1), math.Inf(-1)
	for _, v := range vs {
		sum += v
		mn = math.Min(mn, v)
		mx = math.Max(mx, v)
	}
	switch fn {
	case "SUM":
		return sum
	case "MIN":
		return mn
	case "MAX":
		return mx
	case "COUNT":
		return float64(len(vs))
	}
	return sum / float64(len(vs))
}
