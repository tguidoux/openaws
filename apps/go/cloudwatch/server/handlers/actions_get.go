package handlers

import (
	"context"
	"encoding/base64"
	"fmt"
	"strconv"
	"time"

	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/protocol"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
)

// ---- ListMetrics ----

func (h *Handler) listMetrics(ctx context.Context, req *protocol.Request) (any, *protocol.Error) {
	var in protocol.ListMetricsInput
	if e := decode(req, &in); e != nil {
		return nil, e
	}
	if len(in.Dimensions) > 10 {
		return nil, protocol.InvalidParameterValue("The collection Dimensions must not have a size greater than 10.")
	}
	f := cloudwatch.ListFilter{Namespace: in.Namespace, MetricName: in.MetricName}
	for _, d := range in.Dimensions {
		f.Dimensions = append(f.Dimensions, cloudwatch.DimensionFilter{Name: d.Name, Value: d.Value})
	}
	switch in.RecentlyActive {
	case "":
	case "PT3H":
		f.ActiveSince = time.Now().Add(-3 * time.Hour)
	default:
		return nil, protocol.InvalidParameterValue("The value %s for parameter RecentlyActive is invalid; the only valid value is PT3H.", in.RecentlyActive)
	}
	page, err := h.engine.ListMetrics(h.account(ctx), f, in.NextToken, 500)
	if err != nil {
		if in.NextToken != "" {
			return nil, protocol.InvalidNextToken()
		}
		return nil, engineError(err)
	}
	out := &protocol.ListMetricsOutput{Metrics: []protocol.Metric{}, NextToken: page.NextToken}
	for _, s := range page.Series {
		out.Metrics = append(out.Metrics, fromMetric(s.Metric))
	}
	return out, nil
}

// ---- GetMetricData ----

func (h *Handler) getMetricData(ctx context.Context, req *protocol.Request) (any, *protocol.Error) {
	var in protocol.GetMetricDataInput
	if e := decode(req, &in); e != nil {
		return nil, e
	}
	if len(in.MetricDataQueries) == 0 {
		return nil, protocol.MissingParameter("MetricDataQueries")
	}
	if in.StartTime == nil || in.StartTime.IsZero() {
		return nil, protocol.MissingParameter("StartTime")
	}
	if in.EndTime == nil || in.EndTime.IsZero() {
		return nil, protocol.MissingParameter("EndTime")
	}
	ascending := false
	switch in.ScanBy {
	case "", "TimestampDescending":
	case "TimestampAscending":
		ascending = true
	default:
		return nil, protocol.InvalidParameterValue("The value %s for parameter ScanBy is invalid.", in.ScanBy)
	}
	queries := make([]cloudwatch.DataQuery, 0, len(in.MetricDataQueries))
	for i, q := range in.MetricDataQueries {
		if q.ID == "" {
			return nil, protocol.MissingParameter(fmt.Sprintf("MetricDataQueries.member.%d.Id", i+1))
		}
		if !validQueryID(q.ID) {
			return nil, protocol.InvalidParameterValue("The value %s for parameter MetricDataQueries.member.%d.Id is invalid: it must start with a lowercase letter and contain only letters, numbers and underscores.", q.ID, i+1)
		}
		dq := cloudwatch.DataQuery{ID: q.ID, Label: q.Label, Expression: q.Expression,
			ReturnData: q.ReturnData == nil || *q.ReturnData, Period: time.Duration(q.Period) * time.Second}
		if ms := q.MetricStat; ms != nil {
			if ms.Metric.MetricName == "" || ms.Metric.Namespace == "" {
				return nil, protocol.MissingParameter(fmt.Sprintf("MetricDataQueries.member.%d.MetricStat.Metric (Namespace and MetricName)", i+1))
			}
			dq.MetricStat = &cloudwatch.MetricStat{
				Metric: model.NewMetricID(ms.Metric.Namespace, ms.Metric.MetricName, toDimensions(ms.Metric.Dimensions)),
				Period: time.Duration(ms.Period) * time.Second,
				Stat:   ms.Stat,
				Unit:   ms.Unit,
			}
		}
		queries = append(queries, dq)
	}
	results, err := h.engine.GetMetricData(h.account(ctx), queries, in.StartTime.Time, in.EndTime.Time, ascending)
	if err != nil {
		return nil, engineError(err)
	}
	results, next, perr := paginate(results, in.NextToken, in.MaxDatapoints)
	if perr != nil {
		return nil, perr
	}
	out := &protocol.GetMetricDataOutput{MetricDataResults: []protocol.MetricDataResult{}, NextToken: next, Messages: []protocol.MessageData{}}
	for _, r := range results {
		pr := protocol.MetricDataResult{ID: r.ID, Label: r.Label, StatusCode: r.StatusCode, Values: r.Values, Timestamps: []protocol.Timestamp{}}
		if pr.Values == nil {
			pr.Values = []float64{}
		}
		if next != "" {
			pr.StatusCode = "PartialData"
		}
		for _, t := range r.Timestamps {
			pr.Timestamps = append(pr.Timestamps, protocol.Timestamp{Time: t})
		}
		out.MetricDataResults = append(out.MetricDataResults, pr)
	}
	return out, nil
}

func validQueryID(s string) bool {
	if s == "" || s[0] < 'a' || s[0] > 'z' || len(s) > 255 {
		return false
	}
	for _, c := range s {
		if !(c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

// paginate applies MaxDatapoints (default 100,800) across all results. The
// NextToken encodes the number of datapoints already returned.
func paginate(results []cloudwatch.DataResult, token string, max int) ([]cloudwatch.DataResult, string, *protocol.Error) {
	if max <= 0 {
		max = 100800
	}
	skip := 0
	if token != "" {
		b, err := base64.RawURLEncoding.DecodeString(token)
		if err != nil {
			return nil, "", protocol.InvalidNextToken()
		}
		if skip, err = strconv.Atoi(string(b)); err != nil || skip < 0 {
			return nil, "", protocol.InvalidNextToken()
		}
	}
	out := make([]cloudwatch.DataResult, 0, len(results))
	seen, taken, more := 0, 0, false
	for _, r := range results {
		pr := r
		pr.Timestamps, pr.Values = nil, nil
		for i := range r.Timestamps {
			if seen < skip {
				seen++
				continue
			}
			if taken >= max {
				more = true
				break
			}
			pr.Timestamps = append(pr.Timestamps, r.Timestamps[i])
			pr.Values = append(pr.Values, r.Values[i])
			taken++
			seen++
		}
		out = append(out, pr)
	}
	if !more {
		return out, "", nil
	}
	return out, base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(seen))), nil
}

// ---- GetMetricStatistics ----

func (h *Handler) getMetricStatistics(ctx context.Context, req *protocol.Request) (any, *protocol.Error) {
	var in protocol.GetMetricStatisticsInput
	if e := decode(req, &in); e != nil {
		return nil, e
	}
	switch {
	case in.Namespace == "":
		return nil, protocol.MissingParameter("Namespace")
	case in.MetricName == "":
		return nil, protocol.MissingParameter("MetricName")
	case in.StartTime == nil || in.StartTime.IsZero():
		return nil, protocol.MissingParameter("StartTime")
	case in.EndTime == nil || in.EndTime.IsZero():
		return nil, protocol.MissingParameter("EndTime")
	case in.Period == 0:
		return nil, protocol.MissingParameter("Period")
	}
	if in.Unit != "" && !model.StandardUnits[in.Unit] {
		return nil, protocol.InvalidParameterValue("The value %s for parameter Unit is not a valid unit.", in.Unit)
	}
	metric := model.NewMetricID(in.Namespace, in.MetricName, toDimensions(in.Dimensions))
	dps, err := h.engine.GetMetricStatistics(h.account(ctx), metric, in.StartTime.Time, in.EndTime.Time,
		time.Duration(in.Period)*time.Second, in.Statistics, in.ExtendedStatistics, in.Unit)
	if err != nil {
		return nil, engineError(err)
	}
	out := &protocol.GetMetricStatisticsOutput{Label: in.MetricName, Datapoints: []protocol.Datapoint{}}
	for _, dp := range dps {
		pd := protocol.Datapoint{Timestamp: protocol.Timestamp{Time: dp.Timestamp}, Unit: dp.Unit}
		stat := func(name string) *float64 {
			if v, ok := dp.Values[name]; ok {
				return &v
			}
			return nil
		}
		pd.Average, pd.Sum = stat(model.StatAverage), stat(model.StatSum)
		pd.Minimum, pd.Maximum = stat(model.StatMinimum), stat(model.StatMaximum)
		pd.SampleCount = stat(model.StatSampleCount)
		if len(dp.Extended) > 0 {
			pd.ExtendedStatistics = dp.Extended
			for _, name := range in.ExtendedStatistics {
				if v, ok := dp.Extended[name]; ok {
					pd.ExtendedStatisticsXML = append(pd.ExtendedStatisticsXML, protocol.XMLEntry{Key: name, Value: v})
				}
			}
		}
		out.Datapoints = append(out.Datapoints, pd)
	}
	return out, nil
}
