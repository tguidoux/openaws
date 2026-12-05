package dashboard

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/metricmath"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
)

// PromQLFunc runs a PromQL range query for an account and returns one
// series per result, labelled with its label set ({k="v", ...}).
type PromQLFunc func(ctx context.Context, account, query string, start, end time.Time, step time.Duration) ([]metricmath.Series, error)

// Evaluator evaluates metric widgets on the engine.
type Evaluator struct {
	Engine *cloudwatch.Engine
	// PromQL evaluates PromQL rows (nil disables them).
	PromQL PromQLFunc
}

// Range is the time range of a dashboard view.
type Range struct {
	Start, End time.Time
	// PeriodOverride is the dashboard periodOverride ("auto" by default:
	// periods grow with the range; "inherit" keeps each widget's period).
	PeriodOverride string
}

// SeriesResult is one series of a widget.
type SeriesResult struct {
	ID         string    `json:"id"`
	Label      string    `json:"label"`
	Color      string    `json:"color,omitempty"`
	YAxis      string    `json:"yAxis,omitempty"`
	Language   string    `json:"language"`
	Timestamps []int64   `json:"timestamps"`
	Values     []float64 `json:"values"`
}

// HeatmapColumn is the distribution of one period: values at the deciles
// p0, p10, ..., p100 of the merged percentile sketches, plus the count.
type HeatmapColumn struct {
	Timestamp int64     `json:"t"`
	Count     float64   `json:"count"`
	Deciles   []float64 `json:"deciles"`
}

// WidgetResult is the data of a metric widget.
type WidgetResult struct {
	Period   int             `json:"period"`
	Start    int64           `json:"start"`
	End      int64           `json:"end"`
	Series   []SeriesResult  `json:"series"`
	Heatmap  []HeatmapColumn `json:"heatmap,omitempty"`
	Messages []string        `json:"messages,omitempty"`
}

// DefaultStat is the statistic of rows without one.
const DefaultStat = "Average"

// validPeriods are the periods chosen automatically, finest first.
var validPeriods = []time.Duration{10 * time.Second, 30 * time.Second, time.Minute, 5 * time.Minute, 15 * time.Minute,
	time.Hour, 6 * time.Hour, 24 * time.Hour}

// maxAutoPoints bounds the points per series of an automatic period.
const maxAutoPoints = 360

// AutoPeriod returns the finest standard period that keeps a range under
// maxAutoPoints points (10 and 30 seconds only within the last 3 hours).
func AutoPeriod(start, end, now time.Time) time.Duration {
	for _, p := range validPeriods {
		if p < time.Minute && now.Sub(start) > 3*time.Hour {
			continue
		}
		if end.Sub(start)/p <= maxAutoPoints {
			return p
		}
	}
	return validPeriods[len(validPeriods)-1]
}

// period returns the period of a widget for a range.
func (p *MetricProps) period(r Range, now time.Time) time.Duration {
	if p.SetPeriodToTimeRange {
		d := r.End.Sub(r.Start).Round(time.Minute)
		if d < time.Minute {
			d = time.Minute
		}
		return d
	}
	auto := AutoPeriod(r.Start, r.End, now)
	if p.Period <= 0 {
		return auto
	}
	base := time.Duration(p.Period) * time.Second
	if r.PeriodOverride != "inherit" && auto > base {
		return auto
	}
	return base
}

// Metric evaluates a metric widget: every row becomes a GetMetricData query
// (MetricStat, metric math, Metrics Insights SELECT) or a PromQL query
// whose result metric math can reference by id.
func (ev *Evaluator) Metric(ctx context.Context, account string, props *MetricProps, r Range) (*WidgetResult, error) {
	rows, err := props.Rows()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if props.Start != "" {
		if t, err := ParseTime(props.Start, now); err == nil {
			r.Start = t
			r.End = now
			if props.End != "" {
				if e, err := ParseTime(props.End, now); err == nil {
					r.End = e
				}
			}
		}
	}
	if !r.End.After(r.Start) {
		return nil, fmt.Errorf("the end of the range must be after its start")
	}
	period := props.period(r, now)
	start := r.Start.Truncate(period)
	end := r.End
	res := &WidgetResult{Period: int(period / time.Second), Start: start.Unix(), End: end.Unix(), Series: []SeriesResult{}}

	ids := assignIDs(rows)
	queries := make([]cloudwatch.DataQuery, 0, len(rows))
	meta := map[string]Row{}
	for i, row := range rows {
		id := ids[i]
		meta[id] = row
		q := cloudwatch.DataQuery{ID: id, Label: row.Options.Label, ReturnData: row.Options.Visible == nil || *row.Options.Visible}
		rowPeriod := period
		if row.Options.Period > 0 && r.PeriodOverride == "inherit" {
			rowPeriod = time.Duration(row.Options.Period) * time.Second
		}
		switch {
		case row.IsExpression() && strings.EqualFold(row.Options.QueryLanguage, QueryLanguagePromQL):
			if ev.PromQL == nil {
				return nil, fmt.Errorf("query %s: the Prometheus query API is disabled (prometheus.enabled)", id)
			}
			series, err := ev.PromQL(ctx, account, row.Options.Expression, start, end, rowPeriod)
			if err != nil {
				return nil, fmt.Errorf("query %s (PromQL): %w", id, err)
			}
			if series == nil {
				series = []metricmath.Series{}
			}
			q.Precomputed = series
		case row.IsExpression():
			q.Expression = row.Options.Expression
			q.Period = rowPeriod
		default:
			stat := row.Options.Stat
			if stat == "" {
				stat = props.Stat
			}
			if stat == "" {
				stat = DefaultStat
			}
			dims := make([]model.Dimension, 0, len(row.Dimensions))
			for _, d := range row.Dimensions {
				dims = append(dims, model.Dimension{Name: d[0], Value: d[1]})
			}
			q.MetricStat = &cloudwatch.MetricStat{Metric: model.NewMetricID(row.Namespace, row.MetricName, dims), Period: rowPeriod, Stat: stat}
			if row.Options.Unit != nil {
				q.MetricStat.Unit = *row.Options.Unit
			}
			if q.Label == "" {
				q.Label = defaultLabel(row)
			}
		}
		queries = append(queries, q)
	}
	if len(queries) == 0 {
		return res, nil
	}
	results, err := ev.Engine.GetMetricData(account, queries, start, end, true)
	if err != nil {
		return nil, err
	}
	for _, dr := range results {
		row := meta[dr.ID]
		lang := "metric"
		switch {
		case strings.EqualFold(row.Options.QueryLanguage, QueryLanguagePromQL):
			lang = "promql"
		case row.IsExpression() && isSelect(row.Options.Expression):
			lang = "sql"
		case row.IsExpression():
			lang = "math"
		}
		sr := SeriesResult{ID: dr.ID, Label: dr.Label, Color: row.Options.Color, YAxis: row.Options.YAxis, Language: lang,
			Timestamps: make([]int64, len(dr.Timestamps)), Values: dr.Values}
		if sr.Values == nil {
			sr.Values = []float64{}
		}
		for i, t := range dr.Timestamps {
			sr.Timestamps[i] = t.Unix()
		}
		res.Series = append(res.Series, sr)
	}
	if props.View == "heatmap" {
		res.Heatmap, err = ev.heatmap(account, rows, start, end, period)
		if err != nil {
			return nil, err
		}
	}
	return res, nil
}

// heatmap returns the distribution per period of the metric rows, merged:
// the deciles of the stored percentile sketches.
func (ev *Evaluator) heatmap(account string, rows []Row, start, end time.Time, period time.Duration) ([]HeatmapColumn, error) {
	merged := map[int64]model.Agg{}
	for _, row := range rows {
		if row.IsExpression() || row.Namespace == "" {
			continue
		}
		dims := make([]model.Dimension, 0, len(row.Dimensions))
		for _, d := range row.Dimensions {
			dims = append(dims, model.Dimension{Name: d[0], Value: d[1]})
		}
		s, err := ev.Engine.GetSeries(account, model.NewMetricID(row.Namespace, row.MetricName, dims))
		if err != nil {
			continue
		}
		buckets, err := ev.Engine.Query(account, s.ID, start, end, period)
		if err != nil {
			return nil, err
		}
		for _, b := range buckets {
			t := b.Start.Unix()
			merged[t] = merged[t].Merge(b.Agg)
		}
	}
	times := make([]int64, 0, len(merged))
	for t := range merged {
		times = append(times, t)
	}
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	out := make([]HeatmapColumn, 0, len(times))
	for _, t := range times {
		a := merged[t]
		col := HeatmapColumn{Timestamp: t, Count: a.Count, Deciles: make([]float64, 11)}
		for i := 0; i <= 10; i++ {
			switch i {
			case 0:
				col.Deciles[i] = a.Min
			case 10:
				col.Deciles[i] = a.Max
			default:
				v, ok := a.Percentile(float64(i) / 10)
				if !ok {
					v = a.Average()
				}
				col.Deciles[i] = v
			}
		}
		out = append(out, col)
	}
	return out, nil
}

func isSelect(expr string) bool {
	s := strings.TrimSpace(expr)
	return len(s) >= 6 && strings.EqualFold(s[:6], "SELECT")
}

// assignIDs returns the query id of every row: its "id" property, or m1,
// m2, ... for metrics and e1, e2, ... for expressions (skipping used ids).
func assignIDs(rows []Row) []string {
	used := map[string]bool{}
	for _, r := range rows {
		if r.Options.ID != "" {
			used[r.Options.ID] = true
		}
	}
	ids := make([]string, len(rows))
	m, e := 0, 0
	for i, r := range rows {
		if r.Options.ID != "" {
			ids[i] = r.Options.ID
			continue
		}
		for {
			var id string
			if r.IsExpression() {
				e++
				id = fmt.Sprintf("e%d", e)
			} else {
				m++
				id = fmt.Sprintf("m%d", m)
			}
			if !used[id] {
				used[id] = true
				ids[i] = id
				break
			}
		}
	}
	return ids
}

func defaultLabel(r Row) string {
	if len(r.Dimensions) == 0 {
		return r.MetricName
	}
	parts := make([]string, 0, len(r.Dimensions))
	for _, d := range r.Dimensions {
		parts = append(parts, d[1])
	}
	return r.MetricName + " " + strings.Join(parts, " ")
}
