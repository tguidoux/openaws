package handlers

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	cwmetrics "github.com/tguidoux/openaws/apps/go/cloudwatch/server/metrics"
	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/protocol"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
)

// PutMetricData limits (CloudWatch quotas).
const (
	maxMetricData   = 1000
	maxValuesPerPut = 150
	maxValueAbs     = 1e108 // ~2^360
)

func toDimensions(in []protocol.Dimension) []model.Dimension {
	out := make([]model.Dimension, len(in))
	for i, d := range in {
		out[i] = model.Dimension{Name: d.Name, Value: d.Value}
	}
	return out
}

func fromMetric(m model.MetricID) protocol.Metric {
	out := protocol.Metric{Namespace: m.Namespace, MetricName: m.MetricName, Dimensions: []protocol.Dimension{}}
	for _, d := range m.Dimensions {
		out.Dimensions = append(out.Dimensions, protocol.Dimension{Name: d.Name, Value: d.Value})
	}
	return out
}

func validNamespace(ns string) bool {
	if ns == "" || len(ns) > model.MaxNameLength || strings.HasPrefix(ns, ":") {
		return false
	}
	// AWS/ namespaces are reserved for AWS services.
	return !strings.HasPrefix(ns, "AWS/")
}

func validateDimensions(dims []protocol.Dimension, member string) *protocol.Error {
	if len(dims) > model.MaxDimensions {
		return protocol.InvalidParameterValue("The collection %s.Dimensions must not have a size greater than %d.", member, model.MaxDimensions)
	}
	seen := map[string]bool{}
	for j, d := range dims {
		if d.Name == "" || len(d.Name) > model.MaxNameLength {
			return protocol.InvalidParameterValue("The parameter %s.Dimensions.member.%d.Name must be between 1 and %d characters.", member, j+1, model.MaxNameLength)
		}
		if d.Value == "" || len(d.Value) > model.MaxDimensionLength {
			return protocol.InvalidParameterValue("The parameter %s.Dimensions.member.%d.Value must be between 1 and %d characters.", member, j+1, model.MaxDimensionLength)
		}
		if seen[d.Name] {
			return protocol.InvalidParameterValue("The collection %s.Dimensions must not contain duplicate dimension names.", member)
		}
		seen[d.Name] = true
	}
	return nil
}

func validValue(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && math.Abs(v) <= maxValueAbs
}

func (h *Handler) putMetricData(ctx context.Context, req *protocol.Request) (any, *protocol.Error) {
	var in protocol.PutMetricDataInput
	if e := decode(req, &in); e != nil {
		return nil, e
	}
	if in.Namespace == "" {
		return nil, protocol.MissingParameter("Namespace")
	}
	if !validNamespace(in.Namespace) {
		return nil, protocol.InvalidParameterValue("The value %s for parameter Namespace is invalid.", in.Namespace)
	}
	data := in.MetricData
	for _, e := range in.EntityMetricData {
		data = append(data, e.MetricData...)
	}
	if len(data) == 0 {
		return nil, protocol.MissingParameter("MetricData")
	}
	if len(data) > maxMetricData {
		return nil, protocol.InvalidParameterValue("The collection MetricData must not have a size greater than %d.", maxMetricData)
	}
	now := time.Now().UTC()
	datums := make([]model.Datum, 0, len(data))
	for i, d := range data {
		datum, e := convertDatum(in.Namespace, d, fmt.Sprintf("MetricData.member.%d", i+1), now)
		if e != nil {
			return nil, e
		}
		datums = append(datums, datum)
	}
	res, err := h.engine.Put(ctx, h.account(ctx), datums)
	if err != nil {
		return nil, engineError(err)
	}
	cwmetrics.IngestedPoints.WithLabelValues("cloudwatch").Add(float64(res.Accepted))
	cwmetrics.DroppedPoints.WithLabelValues("cloudwatch", "out_of_range").Add(float64(res.Dropped))
	return nil, nil
}

func convertDatum(namespace string, d protocol.MetricDatum, member string, now time.Time) (model.Datum, *protocol.Error) {
	if d.MetricName == "" {
		return model.Datum{}, protocol.MissingParameter(member + ".MetricName")
	}
	if len(d.MetricName) > model.MaxNameLength {
		return model.Datum{}, protocol.InvalidParameterValue("The parameter %s.MetricName must be shorter than %d characters.", member, model.MaxNameLength+1)
	}
	if e := validateDimensions(d.Dimensions, member); e != nil {
		return model.Datum{}, e
	}
	unit := d.Unit
	if unit == "" {
		unit = model.UnitNone
	}
	if !model.StandardUnits[unit] {
		return model.Datum{}, protocol.InvalidParameterValue("The value %s for parameter %s.Unit is not a valid unit.", unit, member)
	}
	if d.StorageResolution != nil && *d.StorageResolution != 1 && *d.StorageResolution != 60 {
		return model.Datum{}, protocol.InvalidParameterValue("The parameter %s.StorageResolution must be 1 or 60.", member)
	}
	ts := now
	if d.Timestamp != nil && !d.Timestamp.IsZero() {
		ts = d.Timestamp.Time.UTC()
	}
	set := 0
	if d.Value != nil {
		set++
	}
	if d.StatisticValues != nil {
		set++
	}
	if len(d.Values) > 0 {
		set++
	}
	if set == 0 {
		return model.Datum{}, protocol.InvalidParameterCombination("At least one of the parameters %s.Value, %s.StatisticValues or %s.Values must be specified.", member, member, member)
	}
	if set > 1 {
		return model.Datum{}, protocol.InvalidParameterCombination("The parameters %s.Value, %s.StatisticValues and %s.Values are mutually exclusive.", member, member, member)
	}
	agg, e := datumAgg(d, member, ts)
	if e != nil {
		return model.Datum{}, e
	}
	return model.Datum{
		Metric:    model.NewMetricID(namespace, d.MetricName, toDimensions(d.Dimensions)),
		Timestamp: ts,
		Unit:      unit,
		Agg:       agg,
	}, nil
}

func datumAgg(d protocol.MetricDatum, member string, ts time.Time) (model.Agg, *protocol.Error) {
	switch {
	case d.Value != nil:
		if !validValue(*d.Value) {
			return model.Agg{}, protocol.InvalidParameterValue("The value %v for parameter %s.Value is invalid.", *d.Value, member)
		}
		return model.SingleValue(*d.Value, ts), nil
	case d.StatisticValues != nil:
		sv := d.StatisticValues
		if sv.SampleCount == nil || sv.Sum == nil || sv.Minimum == nil || sv.Maximum == nil {
			return model.Agg{}, protocol.MissingParameter(member + ".StatisticValues (SampleCount, Sum, Minimum and Maximum)")
		}
		for _, v := range []float64{*sv.SampleCount, *sv.Sum, *sv.Minimum, *sv.Maximum} {
			if !validValue(v) {
				return model.Agg{}, protocol.InvalidParameterValue("The parameter %s.StatisticValues contains an invalid value.", member)
			}
		}
		if *sv.SampleCount <= 0 || *sv.Minimum > *sv.Maximum {
			return model.Agg{}, protocol.InvalidParameterValue("The parameter %s.StatisticValues is invalid: SampleCount must be positive and Minimum <= Maximum.", member)
		}
		return model.StatisticSet(*sv.SampleCount, *sv.Sum, *sv.Minimum, *sv.Maximum, ts), nil
	}
	if len(d.Values) > maxValuesPerPut {
		return model.Agg{}, protocol.InvalidParameterValue("The collection %s.Values must not have a size greater than %d.", member, maxValuesPerPut)
	}
	if len(d.Counts) > 0 && len(d.Counts) != len(d.Values) {
		return model.Agg{}, protocol.InvalidParameterValue("The parameters %s.Values and %s.Counts must be of the same size.", member, member)
	}
	for _, v := range d.Values {
		if !validValue(v) {
			return model.Agg{}, protocol.InvalidParameterValue("The collection %s.Values contains an invalid value.", member)
		}
	}
	var counts []float64
	if len(d.Counts) > 0 {
		counts = d.Counts
	}
	return model.WeightedValues(d.Values, counts, ts), nil
}
