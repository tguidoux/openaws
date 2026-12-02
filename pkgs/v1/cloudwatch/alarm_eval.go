package cloudwatch

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/metricmath"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// EvaluationResult reports what EvaluateAlarms did.
type EvaluationResult struct {
	Evaluated   int
	Transitions int
	Errors      int
}

// EvaluateAlarms evaluates every alarm of every account against the stored
// metric data and transitions the ones whose state changed. Actions are
// recorded in the alarm history, never delivered.
func (e *Engine) EvaluateAlarms() (EvaluationResult, error) {
	var res EvaluationResult
	type keyed struct {
		account string
		alarm   Alarm
	}
	var all []keyed
	err := e.store.View(func(r kv.Reader) error {
		entries, err := r.List(alarmBucket, "")
		if err != nil {
			return err
		}
		for _, en := range entries {
			i := strings.IndexByte(en.Key, '/')
			if i <= 0 {
				continue
			}
			var a Alarm
			if err := json.Unmarshal(en.Value, &a); err != nil {
				return fmt.Errorf("decoding %s/%s: %w", alarmBucket, en.Key, err)
			}
			all = append(all, keyed{account: en.Key[:i], alarm: a})
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	for _, k := range all {
		res.Evaluated++
		changed, err := e.evaluateAlarm(k.account, k.alarm)
		if err != nil {
			res.Errors++
			continue
		}
		if changed {
			res.Transitions++
		}
	}
	return res, nil
}

// EvaluateAlarm evaluates one alarm now (tests and the UI).
func (e *Engine) EvaluateAlarm(account, name string) error {
	a, err := e.GetAlarm(account, name)
	if err != nil {
		return err
	}
	_, err = e.evaluateAlarm(account, *a)
	return err
}

// decision is the outcome of an evaluation.
type decision struct {
	state      string
	reason     string
	reasonData string
}

func (e *Engine) evaluateAlarm(account string, a Alarm) (bool, error) {
	d := e.decide(account, a)
	if d.state == a.StateValue {
		return false, nil
	}
	changed := false
	e.alarmMu.Lock()
	defer e.alarmMu.Unlock()
	err := e.store.Update(func(tx kv.Tx) error {
		var cur Alarm
		err := kv.GetJSON(tx, alarmBucket, alarmKey(account, a.Name), &cur)
		if errors.Is(err, kv.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		// Skip when the alarm was reconfigured or set while evaluating.
		if !cur.ConfigUpdated.Equal(a.ConfigUpdated) || !cur.StateUpdated.Equal(a.StateUpdated) {
			return nil
		}
		changed = true
		return e.transition(tx, account, &cur, d.state, d.reason, d.reasonData)
	})
	return changed, err
}

// slot is one evaluation period.
type slot struct {
	start   time.Time
	value   float64
	present bool
}

// decide evaluates an alarm over its last EvaluationPeriods complete periods.
func (e *Engine) decide(account string, a Alarm) decision {
	now := e.now().UTC()
	period, values, thresholds, statName, err := e.alarmSeries(account, a, now)
	if err != nil {
		return decision{state: StateInsufficientData, reason: "Unchecked: " + err.Error()}
	}
	n := a.EvaluationPeriods
	m := n
	if a.DatapointsToAlarm != nil {
		m = *a.DatapointsToAlarm
	}
	ps := int64(period / time.Second)
	end := now.Unix() - mod(now.Unix(), ps)
	slots := make([]slot, n)
	for i := range slots {
		start := end - int64(n-i)*ps
		slots[i].start = time.Unix(start, 0).UTC()
		if v, ok := values[start]; ok {
			slots[i].value, slots[i].present = v, true
		}
	}

	treat := a.TreatMissingData
	if treat == "" {
		treat = "missing"
	}
	breaching, notBreaching, present := 0, 0, 0
	var evaluated []slot
	for _, s := range slots {
		if !s.present {
			switch treat {
			case "breaching":
				breaching++
			case "notBreaching":
				notBreaching++
			}
			continue
		}
		present++
		evaluated = append(evaluated, s)
		if breaches(a, s.value, thresholds, s.start.Unix()) {
			breaching++
		} else {
			notBreaching++
		}
	}

	data := reasonData(a, now, slots, evaluated, statName, period)
	if present == 0 {
		switch treat {
		case "breaching":
			return decision{StateAlarm, fmt.Sprintf("Threshold Crossed: no datapoints were received for %d period%s and %d missing datapoint%s were treated as [Breaching].", n, plural(n), n, plural(n)), data}
		case "notBreaching":
			return decision{StateOK, fmt.Sprintf("Threshold Crossed: no datapoints were received for %d period%s and %d missing datapoint%s were treated as [NonBreaching].", n, plural(n), n, plural(n)), data}
		case "ignore":
			return decision{a.StateValue, a.StateReason, a.StateReasonData}
		}
		return decision{StateInsufficientData, fmt.Sprintf("Insufficient Data: %d datapoint%s were unknown.", n, plural(n)), data}
	}
	switch {
	case breaching >= m:
		return decision{StateAlarm, crossedReason(a, evaluated, thresholds, breaching, true), data}
	case notBreaching > n-m:
		return decision{StateOK, crossedReason(a, evaluated, thresholds, notBreaching, false), data}
	}
	// Not enough datapoints to decide either way: keep the current state.
	return decision{a.StateValue, a.StateReason, a.StateReasonData}
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// breaches reports whether v crosses the threshold (static or, with
// ThresholdMetricId, the threshold series value at t).
func breaches(a Alarm, v float64, thresholds map[int64]float64, t int64) bool {
	th := 0.0
	if a.Threshold != nil {
		th = *a.Threshold
	}
	if a.ThresholdMetricID != "" {
		var ok bool
		if th, ok = thresholds[t]; !ok {
			return false
		}
	}
	switch a.ComparisonOperator {
	case "GreaterThanOrEqualToThreshold":
		return v >= th
	case "GreaterThanThreshold", "GreaterThanUpperThreshold":
		return v > th
	case "LessThanThreshold", "LessThanLowerThreshold":
		return v < th
	case "LessThanOrEqualToThreshold":
		return v <= th
	case "LessThanLowerOrGreaterThanUpperThreshold":
		return v != th
	}
	return false
}

func crossedReason(a Alarm, evaluated []slot, thresholds map[int64]float64, count int, breach bool) string {
	var pts []string
	for i := len(evaluated) - 1; i >= 0; i-- {
		s := evaluated[i]
		pts = append(pts, fmt.Sprintf("%s (%s)", strconv.FormatFloat(s.value, 'f', -1, 64), s.start.Format("02/01/06 15:04:05")))
	}
	verb := comparisonOperators[a.ComparisonOperator]
	if !breach {
		verb = "not " + verb
	}
	th := "the threshold metric " + a.ThresholdMetricID
	if a.Threshold != nil {
		th = strconv.FormatFloat(*a.Threshold, 'f', -1, 64)
	}
	return fmt.Sprintf("Threshold Crossed: %d out of the last %d datapoints [%s] was %s the threshold (%s) (minimum %d datapoint%s for %s transition).",
		count, a.EvaluationPeriods, strings.Join(pts, ", "), verb, th, datapointsToAlarm(a), plural(datapointsToAlarm(a)), map[bool]string{true: "OK -> ALARM", false: "ALARM -> OK"}[breach])
}

func datapointsToAlarm(a Alarm) int {
	if a.DatapointsToAlarm != nil {
		return *a.DatapointsToAlarm
	}
	return a.EvaluationPeriods
}

func reasonData(a Alarm, now time.Time, slots, evaluated []slot, statName string, period time.Duration) string {
	type point struct {
		Timestamp string  `json:"timestamp"`
		Value     float64 `json:"value"`
	}
	const layout = "2006-01-02T15:04:05.000+0000"
	recent := []float64{}
	points := []point{}
	for i := len(evaluated) - 1; i >= 0; i-- {
		recent = append(recent, evaluated[i].value)
		points = append(points, point{Timestamp: evaluated[i].start.Format(layout), Value: evaluated[i].value})
	}
	out := map[string]any{
		"version":             "1.0",
		"queryDate":           now.Format(layout),
		"startDate":           slots[0].start.Format(layout),
		"period":              int(period / time.Second),
		"recentDatapoints":    recent,
		"evaluatedDatapoints": points,
	}
	if statName != "" {
		out["statistic"] = statName
	}
	if a.Unit != "" {
		out["unit"] = a.Unit
	}
	if a.Threshold != nil {
		out["threshold"] = *a.Threshold
	}
	b, _ := json.Marshal(out)
	return string(b)
}

// alarmSeries returns the evaluation period and the values per period start
// of the alarm metric (and of the threshold metric for band alarms).
func (e *Engine) alarmSeries(account string, a Alarm, now time.Time) (time.Duration, map[int64]float64, map[int64]float64, string, error) {
	if len(a.Metrics) == 0 {
		period := time.Duration(a.Period) * time.Second
		stat := a.Statistic + a.ExtendedStatistic
		end := alignedEnd(now, period)
		start := end.Add(-time.Duration(a.EvaluationPeriods) * period)
		ms := &MetricStat{Metric: model.NewMetricID(a.Namespace, a.MetricName, a.Dimensions), Period: period, Stat: stat, Unit: a.Unit}
		s, err := e.evalMetricStat(account, ms, start, end)
		if err != nil {
			return 0, nil, nil, "", err
		}
		return period, toMap(s), nil, stat, nil
	}

	period := time.Duration(0)
	var mainID string
	queries := make([]DataQuery, 0, len(a.Metrics))
	for _, q := range a.Metrics {
		dq := DataQuery{ID: q.ID, Label: q.Label, Expression: q.Expression, ReturnData: true, Period: time.Duration(q.Period) * time.Second}
		if ms := q.MetricStat; ms != nil {
			p := time.Duration(ms.Period) * time.Second
			dq.MetricStat = &MetricStat{Metric: model.NewMetricID(ms.Metric.Namespace, ms.Metric.MetricName, ms.Metric.Dimensions), Period: p, Stat: ms.Stat, Unit: ms.Unit}
			if period == 0 || p < period {
				period = p
			}
		}
		if q.returnsData() && q.ID != a.ThresholdMetricID {
			mainID = q.ID
			if q.Period != 0 {
				period = time.Duration(q.Period) * time.Second
			} else if q.MetricStat != nil {
				period = time.Duration(q.MetricStat.Period) * time.Second
			}
		}
		queries = append(queries, dq)
	}
	if period == 0 {
		period = time.Minute
	}
	end := alignedEnd(now, period)
	start := end.Add(-time.Duration(a.EvaluationPeriods) * period)
	results, err := e.GetMetricData(account, queries, start, end, true)
	if err != nil {
		return 0, nil, nil, "", err
	}
	var values, thresholds map[int64]float64
	for _, r := range results {
		s := metricmath.Series{}
		for i, t := range r.Timestamps {
			s.Times = append(s.Times, t.Unix())
			s.Values = append(s.Values, r.Values[i])
		}
		switch r.ID {
		case mainID:
			values = toMap(s)
		case a.ThresholdMetricID:
			thresholds = toMap(s)
		}
	}
	return period, values, thresholds, "", nil
}

func alignedEnd(now time.Time, period time.Duration) time.Time {
	ps := int64(period / time.Second)
	if ps <= 0 {
		ps = 60
	}
	u := now.Unix()
	return time.Unix(u-mod(u, ps), 0).UTC()
}

func toMap(s metricmath.Series) map[int64]float64 {
	out := make(map[int64]float64, len(s.Times))
	for i, t := range s.Times {
		out[t] = s.Values[i]
	}
	return out
}
