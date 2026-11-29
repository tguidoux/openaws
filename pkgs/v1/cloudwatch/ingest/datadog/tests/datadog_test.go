package tests

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/ingest/datadog"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/sketch"
)

var conv = datadog.Converter{Namespace: "Datadog"}

func TestV1Series(t *testing.T) {
	body := `{"series":[{"metric":"system.load.1","points":[[1700000000,0.5],[1700000010.5,1]],"type":"gauge",
	  "host":"web-1","tags":["env:prod","cloudwatch.namespace:Sys"]},
	  {"metric":"requests","points":[[1700000000,3]],"type":"count","tags":["env:prod"]}]}`
	out, err := conv.V1Series([]byte(body))
	require.NoError(t, err)
	require.Len(t, out, 3)
	assert.Equal(t, "Sys", out[0].Metric.Namespace)
	assert.Equal(t, "system.load.1", out[0].Metric.MetricName)
	assert.Equal(t, []model.Dimension{{Name: "env", Value: "prod"}, {Name: "host", Value: "web-1"}}, out[0].Metric.Dimensions)
	assert.Equal(t, time.Unix(1700000010, 5e8).UTC(), out[1].Timestamp)
	assert.Equal(t, "Datadog", out[2].Metric.Namespace)
	assert.Equal(t, model.KindCounter, out[2].Kind)
	assert.Equal(t, 3.0, out[2].Agg.Sum)
}

func TestV2SeriesJSON(t *testing.T) {
	body := `{"series":[{"metric":"api.rate","type":2,"unit":"request","points":[{"timestamp":1700000000,"value":4.5}],
	  "resources":[{"name":"h1","type":"host"},{"name":"c1","type":"container"}],"tags":["svc:api"]}]}`
	out, err := conv.V2SeriesJSON([]byte(body))
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "Count", out[0].Unit)
	assert.Equal(t, []model.Dimension{{Name: "container", Value: "c1"}, {Name: "host", Value: "h1"}, {Name: "svc", Value: "api"}}, out[0].Metric.Dimensions)
}

func msg(fields ...[]byte) []byte {
	var b []byte
	for _, f := range fields {
		b = append(b, f...)
	}
	return b
}

func str(num protowire.Number, s string) []byte {
	b := protowire.AppendTag(nil, num, protowire.BytesType)
	return protowire.AppendString(b, s)
}

func sub(num protowire.Number, m []byte) []byte {
	b := protowire.AppendTag(nil, num, protowire.BytesType)
	return protowire.AppendBytes(b, m)
}

func varint(num protowire.Number, v uint64) []byte {
	b := protowire.AppendTag(nil, num, protowire.VarintType)
	return protowire.AppendVarint(b, v)
}

func double(num protowire.Number, v float64) []byte {
	b := protowire.AppendTag(nil, num, protowire.Fixed64Type)
	return protowire.AppendFixed64(b, math.Float64bits(v))
}

func TestV2SeriesProto(t *testing.T) {
	series := msg(
		sub(1, msg(str(1, "host"), str(2, "h1"))),
		str(2, "jvm.heap"),
		str(3, "env:dev"),
		sub(4, msg(double(1, 42), varint(2, 1700000000))),
		sub(4, msg(double(1, 43), varint(2, 1700000010))),
		varint(5, 3),
		str(6, "byte"),
	)
	out, err := conv.V2SeriesProto(sub(1, series))
	require.NoError(t, err)
	require.Len(t, out, 2)
	assert.Equal(t, "jvm.heap", out[0].Metric.MetricName)
	assert.Equal(t, "Bytes", out[0].Unit)
	assert.Equal(t, 43.0, out[1].Agg.Last)
	v, _ := out[0].Metric.Dimension("host")
	assert.Equal(t, "h1", v)
}

func TestSketches(t *testing.T) {
	// Values 1 (x3) and 100 (x1), keyed with the Datadog agent mapping.
	var keys, counts []byte
	keys = protowire.AppendVarint(keys, protowire.EncodeZigZag(int64(sketch.Key(1))))
	keys = protowire.AppendVarint(keys, protowire.EncodeZigZag(int64(sketch.Key(100))))
	counts = protowire.AppendVarint(counts, 3)
	counts = protowire.AppendVarint(counts, 1)
	dog := msg(varint(1, 1700000000), varint(2, 4), double(3, 1), double(4, 100), double(5, 25.75), double(6, 103),
		sub(7, keys), sub(8, counts))
	sk := msg(str(1, "latency"), str(2, "h1"), str(4, "env:prod"), sub(7, dog))
	out, err := conv.Sketches(sub(1, sk))
	require.NoError(t, err)
	require.Len(t, out, 1)
	a := out[0].Agg
	assert.Equal(t, 4.0, a.Count)
	assert.Equal(t, 103.0, a.Sum)
	p50, ok := a.Percentile(0.5)
	require.True(t, ok)
	assert.InEpsilon(t, 1.0, p50, 0.01)
	p99, _ := a.Percentile(0.99)
	assert.InEpsilon(t, 100.0, p99, 0.01)
}

func TestDistributionPoints(t *testing.T) {
	body := `{"series":[{"metric":"dist","host":"h","points":[[1700000000,[1,2,3,4]]],"tags":["a:b"]}]}`
	out, err := conv.DistributionPoints([]byte(body))
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, 4.0, out[0].Agg.Count)
	assert.Equal(t, 10.0, out[0].Agg.Sum)
}

func TestInvalidPayloads(t *testing.T) {
	_, err := conv.V1Series([]byte(`{`))
	assert.Error(t, err)
	_, err = conv.V1Series([]byte(`{"series":[{"metric":"m","points":[[1]]}]}`))
	assert.Error(t, err)
	_, err = conv.V2SeriesProto([]byte{0xff, 0xff})
	assert.Error(t, err)
}

func TestRatesWithIntervalBecomeCounts(t *testing.T) {
	body := `{"series":[{"metric":"dogstatsd.count","type":2,"interval":10,"points":[{"timestamp":1700000000,"value":0.5}]}]}`
	out, err := conv.V2SeriesJSON([]byte(body))
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, 5.0, out[0].Agg.Sum)
	assert.Equal(t, model.KindCounter, out[0].Kind)
	assert.Equal(t, "Count", out[0].Unit)

	out, err = conv.V1Series([]byte(`{"series":[{"metric":"r","type":"rate","points":[[1700000000,2]]}]}`))
	require.NoError(t, err)
	assert.Equal(t, 2.0, out[0].Agg.Sum, "without an interval a rate stays a per-second gauge")
	assert.Equal(t, "Count/Second", out[0].Unit)
}
