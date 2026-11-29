package tests

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	collectorpb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	"google.golang.org/protobuf/proto"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/ingest/cumulative"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/ingest/otlp"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
)

func strAttr(k, v string) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v}}}
}

func request(metrics ...*metricspb.Metric) *collectorpb.ExportMetricsServiceRequest {
	return &collectorpb.ExportMetricsServiceRequest{ResourceMetrics: []*metricspb.ResourceMetrics{{
		Resource:     &resourcepb.Resource{Attributes: []*commonpb.KeyValue{strAttr("service.name", "checkout"), strAttr("telemetry.sdk.name", "go")}},
		ScopeMetrics: []*metricspb.ScopeMetrics{{Metrics: metrics}},
	}}}
}

var t0 = time.Unix(1700000000, 0)

func ns(t time.Time) uint64 { return uint64(t.UnixNano()) }

func TestGaugeAndNamespace(t *testing.T) {
	req := request(&metricspb.Metric{Name: "queue.depth", Unit: "{items}", Data: &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{
		DataPoints: []*metricspb.NumberDataPoint{{TimeUnixNano: ns(t0), Attributes: []*commonpb.KeyValue{strAttr("queue", "a")},
			Value: &metricspb.NumberDataPoint_AsInt{AsInt: 7}}},
	}}})
	res := otlp.Converter{}.Convert("1", req)
	require.Len(t, res.Data, 1)
	d := res.Data[0]
	assert.Equal(t, "OTLP/checkout", d.Metric.Namespace)
	assert.Equal(t, "Count", d.Unit)
	assert.Equal(t, []model.Dimension{{Name: "queue", Value: "a"}, {Name: "service.name", Value: "checkout"}}, d.Metric.Dimensions)
	assert.Equal(t, 7.0, d.Agg.Last)
}

func TestCumulativeSumBecomesDeltas(t *testing.T) {
	tr := cumulative.NewWithClock(0, func() time.Time { return t0 })
	c := otlp.Converter{Namespace: "App", Cumulative: tr}
	sum := func(v float64, at time.Time) *collectorpb.ExportMetricsServiceRequest {
		return request(&metricspb.Metric{Name: "http.requests", Data: &metricspb.Metric_Sum{Sum: &metricspb.Sum{
			IsMonotonic: true, AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE,
			DataPoints: []*metricspb.NumberDataPoint{{StartTimeUnixNano: ns(t0.Add(-time.Hour)), TimeUnixNano: ns(at),
				Value: &metricspb.NumberDataPoint_AsDouble{AsDouble: v}}},
		}}})
	}
	assert.Empty(t, c.Convert("1", sum(100, t0)).Data)
	res := c.Convert("1", sum(130, t0.Add(10*time.Second)))
	require.Len(t, res.Data, 1)
	assert.Equal(t, 30.0, res.Data[0].Agg.Sum)
	assert.Equal(t, model.KindCounter, res.Data[0].Kind)
	assert.Equal(t, "App/checkout", res.Data[0].Metric.Namespace)
}

func TestDeltaHistogram(t *testing.T) {
	min, max := 0.002, 4.0
	req := request(&metricspb.Metric{Name: "latency", Unit: "s", Data: &metricspb.Metric_Histogram{Histogram: &metricspb.Histogram{
		AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_DELTA,
		DataPoints: []*metricspb.HistogramDataPoint{{TimeUnixNano: ns(t0), Count: 100, Sum: proto.Float64(30), Min: &min, Max: &max,
			ExplicitBounds: []float64{0.1, 0.5, 1}, BucketCounts: []uint64{50, 40, 9, 1}}},
	}}})
	res := otlp.Converter{}.Convert("1", req)
	require.Len(t, res.Data, 1)
	a := res.Data[0].Agg
	assert.Equal(t, 100.0, a.Count)
	assert.Equal(t, 0.002, a.Min)
	assert.Equal(t, 4.0, a.Max)
	assert.Equal(t, "Seconds", res.Data[0].Unit)
	p50, ok := a.Percentile(0.5)
	require.True(t, ok)
	assert.InDelta(t, 0.1, p50, 0.01) // rank 50 is the top of bucket [min, 0.1]
	p95, _ := a.Percentile(0.95)
	assert.InDelta(t, 0.75, p95, 0.02) // linear interpolation in bucket (0.5, 1]
}

func TestExponentialHistogramAndSummary(t *testing.T) {
	req := request(
		&metricspb.Metric{Name: "size", Data: &metricspb.Metric_ExponentialHistogram{ExponentialHistogram: &metricspb.ExponentialHistogram{
			AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_DELTA,
			DataPoints: []*metricspb.ExponentialHistogramDataPoint{{TimeUnixNano: ns(t0), Count: 3, Sum: proto.Float64(14), Scale: 0,
				Positive: &metricspb.ExponentialHistogramDataPoint_Buckets{Offset: 1, BucketCounts: []uint64{1, 2}}}},
		}}},
		&metricspb.Metric{Name: "gc", Data: &metricspb.Metric_Summary{Summary: &metricspb.Summary{
			DataPoints: []*metricspb.SummaryDataPoint{{TimeUnixNano: ns(t0), Count: 4, Sum: 8,
				QuantileValues: []*metricspb.SummaryDataPoint_ValueAtQuantile{{Quantile: 0, Value: 1}, {Quantile: 1, Value: 4}}}},
		}}},
	)
	res := otlp.Converter{}.Convert("1", req)
	require.Len(t, res.Data, 2)
	assert.Equal(t, 3.0, res.Data[0].Agg.Count)
	p, _ := res.Data[0].Agg.Percentile(0.9)
	assert.InDelta(t, 5.66, p, 0.2) // bucket (4, 8]
	assert.Equal(t, model.Agg{Count: 4, Sum: 8, Min: 1, Max: 4, Last: 2, LastT: t0.UnixMilli()}, res.Data[1].Agg)
}

func TestDecodeJSON(t *testing.T) {
	body := `{"resourceMetrics":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"svc"}}]},
	 "scopeMetrics":[{"metrics":[{"name":"g","gauge":{"dataPoints":[{"timeUnixNano":"1700000000000000000","asDouble":1.5}]}}]}]}]}`
	req, err := otlp.DecodeJSON([]byte(body))
	require.NoError(t, err)
	res := otlp.Converter{}.Convert("1", req)
	require.Len(t, res.Data, 1)
	assert.Equal(t, 1.5, res.Data[0].Agg.Last)
	_, err = otlp.DecodeProto([]byte{0xff})
	assert.Error(t, err)
}

func TestCumulativeHistogramPercentiles(t *testing.T) {
	// Values 1..100 uniformly, default OTel SDK buckets, cumulative.
	bounds := []float64{0, 5, 10, 25, 50, 75, 100, 250, 500, 750, 1000}
	counts := []uint64{0, 5, 5, 15, 25, 25, 25, 0, 0, 0, 0, 0}
	tr := cumulative.NewWithClock(0, func() time.Time { return t0 })
	c := otlp.Converter{Cumulative: tr}
	point := func(mult uint64, at time.Time) *collectorpb.ExportMetricsServiceRequest {
		cs := make([]uint64, len(counts))
		for i, n := range counts {
			cs[i] = n * mult
		}
		min, max := 1.0, 100.0
		return request(&metricspb.Metric{Name: "latency", Data: &metricspb.Metric_Histogram{Histogram: &metricspb.Histogram{
			AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE,
			DataPoints: []*metricspb.HistogramDataPoint{{StartTimeUnixNano: ns(t0.Add(-time.Hour)), TimeUnixNano: ns(at),
				Count: 100 * mult, Sum: proto.Float64(5050 * float64(mult)), Min: &min, Max: &max, ExplicitBounds: bounds, BucketCounts: cs}},
		}}})
	}
	assert.Empty(t, c.Convert("1", point(1, t0)).Data)
	res := c.Convert("1", point(2, t0.Add(10*time.Second)))
	require.Len(t, res.Data, 1)
	a := res.Data[0].Agg
	assert.Equal(t, 100.0, a.Count)
	assert.Equal(t, 50.5, a.Average())
	p50, _ := a.Percentile(0.5)
	assert.InDelta(t, 50, p50, 2)
	p99, _ := a.Percentile(0.99)
	assert.InDelta(t, 99, p99, 2)
	assert.InDelta(t, 1, a.Min, 1)
	assert.Equal(t, 100.0, a.Max)
}

func TestMalformedHistogramIsRejected(t *testing.T) {
	req := request(&metricspb.Metric{Name: "bad", Data: &metricspb.Metric_Histogram{Histogram: &metricspb.Histogram{
		AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_DELTA,
		DataPoints: []*metricspb.HistogramDataPoint{{TimeUnixNano: ns(t0), Count: 5, Sum: proto.Float64(5),
			ExplicitBounds: []float64{1, 2}, BucketCounts: []uint64{1, 1, 1, 1, 1}}},
	}}})
	res := otlp.Converter{}.Convert("1", req)
	assert.Empty(t, res.Data)
	assert.Equal(t, 1, res.Rejected)
}
