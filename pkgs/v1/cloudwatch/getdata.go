package cloudwatch

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/metricmath"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// ValidationError is a client error (CloudWatch "ValidationError" /
// "InvalidParameterValue").
type ValidationError struct{ Msg string }

func (e *ValidationError) Error() string { return e.Msg }

func invalid(format string, args ...any) error {
	return &ValidationError{Msg: fmt.Sprintf(format, args...)}
}

// MetricStat is the MetricStat member of a GetMetricData query.
type MetricStat struct {
	Metric model.MetricID
	Period time.Duration
	Stat   string
	// Unit, when set, only matches series stored with that unit.
	Unit string
}

// DataQuery is one GetMetricData query: a MetricStat or an Expression.
type DataQuery struct {
	ID         string
	Label      string
	ReturnData bool
	MetricStat *MetricStat
	Expression string
	// Period applies to expressions (defaults to the period of the referenced metrics).
	Period time.Duration
}

// DataResult is one GetMetricData result.
type DataResult struct {
	ID         string
	Label      string
	Timestamps []time.Time
	Values     []float64
	// StatusCode is "Complete" or "InternalError".
	StatusCode string
	Messages   []string
}

// MaxDataPointsPerQuery bounds the periods one MetricStat may cover.
const MaxDataPointsPerQuery = 100800

// MaxDataQueries is the CloudWatch limit of queries per GetMetricData request.
const MaxDataQueries = 500

// GetMetricData evaluates metric and expression queries. Results are sorted
// by time descending unless ascending is true (ScanBy=TimestampAscending).
func (e *Engine) GetMetricData(account string, queries []DataQuery, start, end time.Time, ascending bool) ([]DataResult, error) {
	if len(queries) == 0 {
		return nil, invalid("The parameter MetricDataQueries is required.")
	}
	if len(queries) > MaxDataQueries {
		return nil, invalid("The collection MetricDataQueries must not have a size greater than %d.", MaxDataQueries)
	}
	if !end.After(start) {
		return nil, invalid("The parameter EndTime must be greater than StartTime.")
	}
	byID := map[string]*DataQuery{}
	var metricIDs []string
	defaultPeriod := time.Duration(0)
	for i := range queries {
		q := &queries[i]
		if q.ID == "" {
			return nil, invalid("The parameter MetricDataQueries.member.%d.Id is required.", i+1)
		}
		if _, dup := byID[q.ID]; dup {
			return nil, invalid("The values for parameter Id in MetricDataQueries are not unique.")
		}
		if (q.MetricStat == nil) == (q.Expression == "") {
			return nil, invalid("Exactly one of MetricStat and Expression must be specified for query %q.", q.ID)
		}
		if q.MetricStat != nil {
			if err := validatePeriod(q.MetricStat.Period, start, e.now()); err != nil {
				return nil, err
			}
			if n := int64(end.Sub(start) / q.MetricStat.Period); n > MaxDataPointsPerQuery {
				return nil, invalid("Query %q requests %d datapoints, more than the limit of %d; use a longer Period or a shorter range.", q.ID, n, MaxDataPointsPerQuery)
			}
			if _, err := model.ParseStat(q.MetricStat.Stat); err != nil {
				return nil, invalid("%s", err.Error())
			}
			metricIDs = append(metricIDs, q.ID)
			if defaultPeriod == 0 {
				defaultPeriod = q.MetricStat.Period
			}
		}
		byID[q.ID] = q
	}

	computed := map[string]metricmath.Series{}
	results := make([]DataResult, 0, len(queries))
	var evaluating map[string]bool
	var evalQuery func(id string) (metricmath.Series, error)
	evalQuery = func(id string) (metricmath.Series, error) {
		if s, ok := computed[id]; ok {
			return s, nil
		}
		q, ok := byID[id]
		if !ok {
			return metricmath.Series{}, invalid("Unknown id %q in expression.", id)
		}
		if evaluating[id] {
			return metricmath.Series{}, invalid("Circular dependency on id %q.", id)
		}
		evaluating[id] = true
		defer delete(evaluating, id)
		var s metricmath.Series
		if q.MetricStat != nil {
			var err error
			s, err = e.evalMetricStat(account, q.MetricStat, start, end)
			if err != nil {
				return s, err
			}
		} else {
			period := q.Period
			if period == 0 {
				period = defaultPeriod
			}
			var lookupErr error
			env := metricmath.Env{
				IDs:    metricIDs,
				Period: int64(period / time.Second),
				Lookup: func(ref string) (metricmath.Series, bool) {
					rs, err := evalQuery(ref)
					if err != nil {
						lookupErr = err
						return rs, false
					}
					return rs, true
				},
			}
			out, err := metricmath.Eval(q.Expression, env)
			if lookupErr != nil {
				return s, lookupErr
			}
			if err != nil {
				return s, invalid("Error in expression %q: %s", q.ID, err.Error())
			}
			if len(out) != 1 {
				return s, invalid("Expression %q must return a single time series; use SUM/AVG/MIN/MAX to combine an array.", q.ID)
			}
			s = out[0]
		}
		s.ID = q.ID
		computed[id] = s
		return s, nil
	}

	for i := range queries {
		q := &queries[i]
		evaluating = map[string]bool{}
		s, err := evalQuery(q.ID)
		if err != nil {
			return nil, err
		}
		if !q.ReturnData {
			continue
		}
		label := q.Label
		if label == "" {
			if q.MetricStat != nil {
				label = q.MetricStat.Metric.MetricName
			} else {
				label = q.ID
			}
		}
		r := DataResult{ID: q.ID, Label: label, StatusCode: "Complete"}
		idx := make([]int, len(s.Times))
		for j := range idx {
			idx[j] = j
		}
		sort.Slice(idx, func(a, b int) bool {
			if ascending {
				return s.Times[idx[a]] < s.Times[idx[b]]
			}
			return s.Times[idx[a]] > s.Times[idx[b]]
		})
		for _, j := range idx {
			r.Timestamps = append(r.Timestamps, time.Unix(s.Times[j], 0).UTC())
			r.Values = append(r.Values, s.Values[j])
		}
		results = append(results, r)
	}
	return results, nil
}

func (e *Engine) evalMetricStat(account string, ms *MetricStat, start, end time.Time) (metricmath.Series, error) {
	out := metricmath.Series{}
	series, err := e.GetSeries(account, ms.Metric)
	if errors.Is(err, kv.ErrNotFound) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	if ms.Unit != "" && ms.Unit != model.UnitNone && series.Unit != ms.Unit {
		return out, nil
	}
	stat, _ := model.ParseStat(ms.Stat)
	buckets, err := e.Query(account, series.ID, start, end, ms.Period)
	if err != nil {
		return out, err
	}
	for _, b := range buckets {
		if v, ok := stat.Compute(b.Agg); ok {
			out.Times = append(out.Times, b.Start.Unix())
			out.Values = append(out.Values, v)
		}
	}
	return out, nil
}

// validatePeriod applies the CloudWatch period rules: 1, 5, 10, 30 or a
// multiple of 60 seconds (high resolution only within 3 hours).
func validatePeriod(p time.Duration, start, now time.Time) error {
	s := int64(p / time.Second)
	if s <= 0 || p%time.Second != 0 {
		return invalid("The parameter Period must be greater than 0.")
	}
	switch s {
	case 1, 5, 10, 30:
		if now.Sub(start) > 3*time.Hour+time.Minute {
			return invalid("The parameter Period must be a multiple of 60 for data older than 3 hours.")
		}
		return nil
	}
	if s%60 != 0 {
		return invalid("The parameter Period must be 1, 5, 10, 30, or a multiple of 60.")
	}
	return nil
}

// StatDatapoint is one GetMetricStatistics datapoint.
type StatDatapoint struct {
	Timestamp time.Time
	Unit      string
	// Values maps standard statistic names to values.
	Values map[string]float64
	// Extended maps extended statistic names (p99, tm90...) to values.
	Extended map[string]float64
}

// MaxStatDatapoints is the CloudWatch limit of GetMetricStatistics datapoints.
const MaxStatDatapoints = 1440

// GetMetricStatistics returns statistics of one metric per period.
func (e *Engine) GetMetricStatistics(account string, metric model.MetricID, start, end time.Time, period time.Duration,
	statistics, extended []string, unit string) ([]StatDatapoint, error) {
	if len(statistics) == 0 && len(extended) == 0 {
		return nil, invalid("Must specify either Statistics or ExtendedStatistics.")
	}
	if len(statistics)+len(extended) > 10 {
		return nil, invalid("The collection Statistics and ExtendedStatistics must not have more than 10 members combined.")
	}
	if !end.After(start) {
		return nil, invalid("The parameter StartTime must be less than the parameter EndTime.")
	}
	if err := validatePeriod(period, start, e.now()); err != nil {
		return nil, err
	}
	if int64(end.Sub(start)/period) > MaxStatDatapoints {
		return nil, invalid("You have requested up to %d datapoints, which exceeds the limit of %d.", int64(end.Sub(start)/period), MaxStatDatapoints)
	}
	std := make([]model.Stat, 0, len(statistics))
	for _, s := range statistics {
		st, err := model.ParseStat(s)
		if err != nil || st.IsExtended() {
			return nil, invalid("The parameter Statistics contains an invalid value %q.", s)
		}
		std = append(std, st)
	}
	ext := make([]model.Stat, 0, len(extended))
	for _, s := range extended {
		st, err := model.ParseStat(s)
		if err != nil || !st.IsExtended() {
			return nil, invalid("The parameter ExtendedStatistics contains an invalid value %q.", s)
		}
		ext = append(ext, st)
	}

	series, err := e.GetSeries(account, metric)
	if errors.Is(err, kv.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if unit != "" && series.Unit != unit && !(unit == model.UnitNone && series.Unit == "") {
		return nil, nil
	}
	outUnit := series.Unit
	if outUnit == "" {
		outUnit = model.UnitNone
	}
	buckets, err := e.Query(account, series.ID, start, end, period)
	if err != nil {
		return nil, err
	}
	out := make([]StatDatapoint, 0, len(buckets))
	for _, b := range buckets {
		dp := StatDatapoint{Timestamp: b.Start, Unit: outUnit}
		for _, st := range std {
			if v, ok := st.Compute(b.Agg); ok {
				if dp.Values == nil {
					dp.Values = map[string]float64{}
				}
				dp.Values[st.Name] = v
			}
		}
		for _, st := range ext {
			if v, ok := st.Compute(b.Agg); ok {
				if dp.Extended == nil {
					dp.Extended = map[string]float64{}
				}
				dp.Extended[st.Name] = v
			}
		}
		out = append(out, dp)
	}
	return out, nil
}
