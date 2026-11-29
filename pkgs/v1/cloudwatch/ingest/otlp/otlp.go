// Package otlp converts OpenTelemetry (OTLP) metrics to OpenCloudWatch data
// points. It is used by both OTLP/HTTP (/v1/metrics, protobuf or JSON) and
// OTLP/gRPC (MetricsService/Export).
//
// Mapping:
//   - namespace: the configured namespace, followed by "/<service.name>" when
//     the resource has one (e.g. "OTLP/checkout"), unless a
//     "cloudwatch.namespace" resource or point attribute overrides it;
//   - dimensions: resource attributes listed in ResourceDimensions plus every
//     data point attribute;
//   - gauge -> one sample per point; sum -> counter (cumulative sums are
//     converted to deltas) or gauge (non-monotonic sums);
//   - histogram / exponential histogram -> count, sum, min, max and a
//     percentile sketch built from the buckets; summary -> statistic set.
package otlp

import (
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	collectorpb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/ingest/cumulative"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/sketch"
)

// DefaultResourceDimensions are the resource attributes kept as dimensions.
var DefaultResourceDimensions = []string{
	"service.name", "service.namespace", "service.instance.id", "service.version",
	"deployment.environment", "deployment.environment.name",
	"host.name", "k8s.namespace.name", "k8s.pod.name", "k8s.deployment.name", "k8s.node.name",
	"container.name", "cloud.region", "cloud.availability_zone",
}

// Converter turns OTLP metrics into data points.
type Converter struct {
	// Namespace is the namespace prefix (default "OTLP").
	Namespace string
	// ResourceDimensions lists the resource attributes that become dimensions.
	ResourceDimensions []string
	// Cumulative converts cumulative sums and histograms to deltas.
	Cumulative *cumulative.Tracker
}

// DecodeProto parses an ExportMetricsServiceRequest in protobuf form.
func DecodeProto(body []byte) (*collectorpb.ExportMetricsServiceRequest, error) {
	req := &collectorpb.ExportMetricsServiceRequest{}
	if err := proto.Unmarshal(body, req); err != nil {
		return nil, fmt.Errorf("invalid OTLP protobuf payload: %w", err)
	}
	return req, nil
}

// DecodeJSON parses an ExportMetricsServiceRequest in OTLP/JSON form.
func DecodeJSON(body []byte) (*collectorpb.ExportMetricsServiceRequest, error) {
	req := &collectorpb.ExportMetricsServiceRequest{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(body, req); err != nil {
		return nil, fmt.Errorf("invalid OTLP JSON payload: %w", err)
	}
	return req, nil
}

// Result is the outcome of a conversion.
type Result struct {
	Data []model.Datum
	// Rejected counts data points that could not be converted (for the OTLP
	// partial_success response).
	Rejected int
	Errors   []string
}

func (r *Result) reject(n int, format string, args ...any) {
	r.Rejected += n
	if len(r.Errors) < 5 {
		r.Errors = append(r.Errors, fmt.Sprintf(format, args...))
	}
}

// Convert converts an export request. account scopes the cumulative state.
func (c Converter) Convert(account string, req *collectorpb.ExportMetricsServiceRequest) Result {
	var res Result
	resDims := c.ResourceDimensions
	if resDims == nil {
		resDims = DefaultResourceDimensions
	}
	keep := make(map[string]bool, len(resDims))
	for _, k := range resDims {
		keep[k] = true
	}
	for _, rm := range req.GetResourceMetrics() {
		ns := c.Namespace
		if ns == "" {
			ns = "OTLP"
		}
		var resAttrs [][2]string
		for _, kv := range rm.GetResource().GetAttributes() {
			v := anyString(kv.GetValue())
			switch {
			case kv.GetKey() == model.NamespaceOverrideKey:
				ns = v
				continue
			case kv.GetKey() == "service.name" && v != "" && ns == c.nsOrDefault():
				ns = ns + "/" + v
			}
			if keep[kv.GetKey()] {
				resAttrs = append(resAttrs, [2]string{kv.GetKey(), v})
			}
		}
		for _, sm := range rm.GetScopeMetrics() {
			for _, m := range sm.GetMetrics() {
				c.convertMetric(account, ns, resAttrs, m, &res)
			}
		}
	}
	return res
}

func (c Converter) nsOrDefault() string {
	if c.Namespace == "" {
		return "OTLP"
	}
	return c.Namespace
}

type pointCtx struct {
	metric model.MetricID
	key    string
}

func (c Converter) point(account, ns string, resAttrs [][2]string, name string, attrs []*commonpb.KeyValue) pointCtx {
	b := model.NewDimensionBuilder()
	for _, a := range resAttrs {
		b.Add(a[0], a[1])
	}
	for _, kv := range attrs {
		b.Add(kv.GetKey(), anyString(kv.GetValue()))
	}
	dims, _ := b.Dimensions()
	m := model.NewMetricID(b.Namespace(ns), model.TruncateName(name), dims)
	return pointCtx{metric: m, key: account + "\x00" + m.Canonical()}
}

func nanos(t uint64) time.Time { return time.Unix(0, int64(t)).UTC() }

func (c Converter) convertMetric(account, ns string, resAttrs [][2]string, m *metricspb.Metric, res *Result) {
	unit := model.NormalizeUnit(m.GetUnit())
	name := m.GetName()
	if name == "" {
		res.reject(countPoints(m), "metric without a name")
		return
	}
	switch d := m.GetData().(type) {
	case *metricspb.Metric_Gauge:
		for _, p := range d.Gauge.GetDataPoints() {
			v, ok := numberValue(p)
			if !ok {
				continue
			}
			pc := c.point(account, ns, resAttrs, name, p.GetAttributes())
			at := nanos(p.GetTimeUnixNano())
			res.Data = append(res.Data, model.Datum{Metric: pc.metric, Timestamp: at, Unit: unit, Agg: model.SingleValue(v, at)})
		}
	case *metricspb.Metric_Sum:
		cumul := d.Sum.GetAggregationTemporality() == metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE
		for _, p := range d.Sum.GetDataPoints() {
			v, ok := numberValue(p)
			if !ok {
				continue
			}
			pc := c.point(account, ns, resAttrs, name, p.GetAttributes())
			at := nanos(p.GetTimeUnixNano())
			if !d.Sum.GetIsMonotonic() {
				// Up-down counters are reported as their current value.
				res.Data = append(res.Data, model.Datum{Metric: pc.metric, Timestamp: at, Unit: unit, Agg: model.SingleValue(v, at)})
				continue
			}
			if cumul {
				if c.Cumulative == nil {
					res.reject(1, "cumulative sum %q needs delta conversion", name)
					continue
				}
				deltas, ok := c.Cumulative.Delta(pc.key, int64(p.GetStartTimeUnixNano()), []float64{v})
				if !ok {
					continue
				}
				v = deltas[0]
			}
			res.Data = append(res.Data, model.Datum{Metric: pc.metric, Timestamp: at, Unit: unit, Kind: model.KindCounter, Agg: model.SingleValue(v, at)})
		}
	case *metricspb.Metric_Histogram:
		cumul := d.Histogram.GetAggregationTemporality() == metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE
		for _, p := range d.Histogram.GetDataPoints() {
			pc := c.point(account, ns, resAttrs, name, p.GetAttributes())
			at := nanos(p.GetTimeUnixNano())
			counts := make([]float64, len(p.GetBucketCounts()))
			for i, n := range p.GetBucketCounts() {
				counts[i] = float64(n)
			}
			if len(p.GetExplicitBounds()) > 0 && len(counts) != len(p.GetExplicitBounds())+1 {
				res.reject(1, "histogram %q has %d bucket counts for %d bounds", name, len(counts), len(p.GetExplicitBounds()))
				continue
			}
			count, sum := float64(p.GetCount()), p.GetSum()
			if cumul {
				if c.Cumulative == nil {
					res.reject(1, "cumulative histogram %q needs delta conversion", name)
					continue
				}
				deltas, ok := c.Cumulative.Delta(pc.key, int64(p.GetStartTimeUnixNano()), append([]float64{count, sum}, counts...))
				if !ok {
					continue
				}
				count, sum, counts = deltas[0], deltas[1], deltas[2:]
			}
			agg, ok := histogramAgg(p.GetExplicitBounds(), counts, count, sum, p.Min, p.Max, cumul, at)
			if !ok {
				continue
			}
			res.Data = append(res.Data, model.Datum{Metric: pc.metric, Timestamp: at, Unit: unit, Agg: agg})
		}
	case *metricspb.Metric_ExponentialHistogram:
		cumul := d.ExponentialHistogram.GetAggregationTemporality() == metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE
		for _, p := range d.ExponentialHistogram.GetDataPoints() {
			pc := c.point(account, ns, resAttrs, name, p.GetAttributes())
			at := nanos(p.GetTimeUnixNano())
			values, weights := expBuckets(p)
			count, sum := float64(p.GetCount()), p.GetSum()
			if cumul {
				if c.Cumulative == nil {
					res.reject(1, "cumulative exponential histogram %q needs delta conversion", name)
					continue
				}
				// The bucket layout is part of the stream key: a rescale or a
				// new offset starts a new baseline instead of mixing layouts.
				deltas, ok := c.Cumulative.Delta(pc.key+"\x00"+expLayout(p), int64(p.GetStartTimeUnixNano()), append([]float64{count, sum}, weights...))
				if !ok {
					continue
				}
				count, sum, weights = deltas[0], deltas[1], deltas[2:]
			}
			if count <= 0 {
				continue
			}
			s := sketch.New()
			for i, v := range values {
				s.Add(v, weights[i])
			}
			agg := model.Agg{Count: count, Sum: sum, Sketch: s, LastT: at.UnixMilli(), Last: sum / count}
			agg.Min, agg.Max = boundsFromSketch(s, p.Min, p.Max, cumul)
			res.Data = append(res.Data, model.Datum{Metric: pc.metric, Timestamp: at, Unit: unit, Agg: agg})
		}
	case *metricspb.Metric_Summary:
		for _, p := range d.Summary.GetDataPoints() {
			if p.GetCount() == 0 {
				continue
			}
			pc := c.point(account, ns, resAttrs, name, p.GetAttributes())
			at := nanos(p.GetTimeUnixNano())
			min, max := math.NaN(), math.NaN()
			for _, q := range p.GetQuantileValues() {
				if q.GetQuantile() == 0 {
					min = q.GetValue()
				}
				if q.GetQuantile() == 1 {
					max = q.GetValue()
				}
			}
			avg := p.GetSum() / float64(p.GetCount())
			if math.IsNaN(min) {
				min = avg
			}
			if math.IsNaN(max) {
				max = avg
			}
			res.Data = append(res.Data, model.Datum{Metric: pc.metric, Timestamp: at, Unit: unit,
				Agg: model.StatisticSet(float64(p.GetCount()), p.GetSum(), min, max, at)})
		}
	default:
		res.reject(0, "metric %q has no data", name)
	}
}

func numberValue(p *metricspb.NumberDataPoint) (float64, bool) {
	if p.GetFlags()&uint32(metricspb.DataPointFlags_DATA_POINT_FLAGS_NO_RECORDED_VALUE_MASK) != 0 {
		return 0, false
	}
	var v float64
	switch x := p.GetValue().(type) {
	case *metricspb.NumberDataPoint_AsDouble:
		v = x.AsDouble
	case *metricspb.NumberDataPoint_AsInt:
		v = float64(x.AsInt)
	default:
		return 0, false
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

// histogramAgg builds an aggregate from explicit buckets. Each bucket's
// samples are spread linearly over the bucket (like Prometheus'
// histogram_quantile), the open-ended buckets being closed by the reported
// min/max. Min and max are exact for delta points; for cumulative points
// (whose min/max cover the whole stream) they are bounded by the lowest and
// highest non-empty bucket of the interval.
func histogramAgg(bounds, counts []float64, count, sum float64, minP, maxP *float64, cumul bool, at time.Time) (model.Agg, bool) {
	if count <= 0 {
		return model.Agg{}, false
	}
	lo, hi := math.Inf(-1), math.Inf(1)
	if minP != nil {
		lo = *minP
	}
	if maxP != nil {
		hi = *maxP
	}
	first, last := -1, -1
	for i, n := range counts {
		if n > 0 {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first < 0 {
		return model.Agg{}, false
	}
	minV := math.Max(bucketLow(bounds, first, lo), lo)
	maxV := math.Min(bucketHigh(bounds, last, hi), hi)
	if !cumul {
		if minP != nil {
			minV = *minP
		}
		if maxP != nil {
			maxV = *maxP
		}
	}
	if math.IsInf(minV, 0) || math.IsNaN(minV) {
		minV = bucketHigh(bounds, first, 0)
	}
	if math.IsInf(maxV, 0) || math.IsNaN(maxV) {
		maxV = bucketLow(bounds, last, minV)
	}
	s := sketch.New()
	for i, n := range counts {
		if n <= 0 {
			continue
		}
		bl := math.Max(bucketLow(bounds, i, minV), minV)
		bh := math.Min(bucketHigh(bounds, i, maxV), maxV)
		spread(s, bl, bh, n)
	}
	return model.Agg{Count: count, Sum: sum, Min: minV, Max: maxV, Sketch: s, LastT: at.UnixMilli(), Last: sum / count}, true
}

// bucketLow and bucketHigh return the bounds of explicit bucket i, or
// fallback for an open end.
func bucketLow(bounds []float64, i int, fallback float64) float64 {
	if i == 0 || len(bounds) == 0 {
		return fallback
	}
	return bounds[i-1]
}

func bucketHigh(bounds []float64, i int, fallback float64) float64 {
	if i >= len(bounds) {
		return fallback
	}
	return bounds[i]
}

// spread adds n samples evenly over [lo, hi] (at most 32 distinct values).
func spread(s *sketch.Sketch, lo, hi, n float64) {
	if hi <= lo {
		s.Add(lo, n)
		return
	}
	k := math.Min(32, math.Max(1, math.Ceil(n)))
	for j := 0.0; j < k; j++ {
		s.Add(lo+(hi-lo)*(j+0.5)/k, n/k)
	}
}

// boundsFromSketch returns min/max: the exact values for delta points that
// report them, otherwise the sketch's extreme buckets (cumulative min/max
// cover the whole stream, not the interval).
func boundsFromSketch(s *sketch.Sketch, minP, maxP *float64, cumul bool) (float64, float64) {
	min, max := s.Quantile(0), s.Quantile(1)
	if !cumul {
		if minP != nil {
			min = *minP
		}
		if maxP != nil {
			max = *maxP
		}
	}
	if math.IsNaN(min) {
		min = 0
	}
	if math.IsNaN(max) {
		max = 0
	}
	return min, max
}

// expBuckets returns the representative value and count of every bucket of
// an exponential histogram (zero bucket first, then negative, then positive).
func expBuckets(p *metricspb.ExponentialHistogramDataPoint) (values, weights []float64) {
	base := math.Pow(2, math.Pow(2, -float64(p.GetScale())))
	values = append(values, 0)
	weights = append(weights, float64(p.GetZeroCount()))
	add := func(b *metricspb.ExponentialHistogramDataPoint_Buckets, sign float64) {
		for i, n := range b.GetBucketCounts() {
			idx := float64(int(b.GetOffset()) + i)
			lo, hi := math.Pow(base, idx), math.Pow(base, idx+1)
			values = append(values, sign*math.Sqrt(lo*hi))
			weights = append(weights, float64(n))
		}
	}
	add(p.GetNegative(), -1)
	add(p.GetPositive(), 1)
	return values, weights
}

func expLayout(p *metricspb.ExponentialHistogramDataPoint) string {
	return fmt.Sprintf("%d/%d/%d/%d/%d", p.GetScale(), p.GetNegative().GetOffset(), len(p.GetNegative().GetBucketCounts()),
		p.GetPositive().GetOffset(), len(p.GetPositive().GetBucketCounts()))
}

func countPoints(m *metricspb.Metric) int {
	switch d := m.GetData().(type) {
	case *metricspb.Metric_Gauge:
		return len(d.Gauge.GetDataPoints())
	case *metricspb.Metric_Sum:
		return len(d.Sum.GetDataPoints())
	case *metricspb.Metric_Histogram:
		return len(d.Histogram.GetDataPoints())
	case *metricspb.Metric_ExponentialHistogram:
		return len(d.ExponentialHistogram.GetDataPoints())
	case *metricspb.Metric_Summary:
		return len(d.Summary.GetDataPoints())
	}
	return 0
}

// anyString renders an attribute value as a dimension value.
func anyString(v *commonpb.AnyValue) string {
	switch x := v.GetValue().(type) {
	case *commonpb.AnyValue_StringValue:
		return x.StringValue
	case *commonpb.AnyValue_BoolValue:
		return strconv.FormatBool(x.BoolValue)
	case *commonpb.AnyValue_IntValue:
		return strconv.FormatInt(x.IntValue, 10)
	case *commonpb.AnyValue_DoubleValue:
		return strconv.FormatFloat(x.DoubleValue, 'g', -1, 64)
	case *commonpb.AnyValue_BytesValue:
		return hex.EncodeToString(x.BytesValue)
	case *commonpb.AnyValue_ArrayValue:
		parts := make([]string, 0, len(x.ArrayValue.GetValues()))
		for _, e := range x.ArrayValue.GetValues() {
			parts = append(parts, anyString(e))
		}
		return strings.Join(parts, ",")
	case *commonpb.AnyValue_KvlistValue:
		parts := make([]string, 0, len(x.KvlistValue.GetValues()))
		for _, e := range x.KvlistValue.GetValues() {
			parts = append(parts, e.GetKey()+"="+anyString(e.GetValue()))
		}
		return strings.Join(parts, ",")
	}
	return ""
}
