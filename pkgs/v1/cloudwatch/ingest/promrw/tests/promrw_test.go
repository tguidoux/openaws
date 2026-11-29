package tests

import (
	"math"
	"testing"

	"github.com/klauspost/compress/snappy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/ingest/promrw"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
)

func label(k, v string) []byte {
	var m []byte
	m = protowire.AppendTag(m, 1, protowire.BytesType)
	m = protowire.AppendString(m, k)
	m = protowire.AppendTag(m, 2, protowire.BytesType)
	m = protowire.AppendString(m, v)
	b := protowire.AppendTag(nil, 1, protowire.BytesType)
	return protowire.AppendBytes(b, m)
}

func sample(v float64, ts int64) []byte {
	var m []byte
	m = protowire.AppendTag(m, 1, protowire.Fixed64Type)
	m = protowire.AppendFixed64(m, math.Float64bits(v))
	m = protowire.AppendTag(m, 2, protowire.VarintType)
	m = protowire.AppendVarint(m, uint64(ts))
	b := protowire.AppendTag(nil, 2, protowire.BytesType)
	return protowire.AppendBytes(b, m)
}

func writeRequest(series ...[]byte) []byte {
	var out []byte
	for _, s := range series {
		out = protowire.AppendTag(out, 1, protowire.BytesType)
		out = protowire.AppendBytes(out, s)
	}
	return out
}

func cat(parts ...[]byte) []byte {
	var b []byte
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}

func TestConvert(t *testing.T) {
	stale := math.Float64frombits(0x7ff0000000000002)
	req := writeRequest(
		cat(label("__name__", "http_requests_total"), label("job", "api"), label("code", "200"), sample(10, 1700000000000), sample(stale, 1700000015000)),
		cat(label("__name__", "up"), label("cloudwatch_namespace", "Infra"), sample(1, 1700000000000)),
		cat(label("job", "noname"), sample(1, 1700000000000)),
	)
	body, err := promrw.Decompress(snappy.Encode(nil, req))
	require.NoError(t, err)
	res, err := promrw.Converter{Namespace: "Prometheus"}.Convert(body)
	require.NoError(t, err)
	require.Len(t, res.Data, 2)
	assert.Equal(t, 2, res.Skipped)
	assert.Equal(t, "Prometheus", res.Data[0].Metric.Namespace)
	assert.Equal(t, []model.Dimension{{Name: "code", Value: "200"}, {Name: "job", Value: "api"}}, res.Data[0].Metric.Dimensions)
	assert.Equal(t, int64(1700000000), res.Data[0].Timestamp.Unix())
	assert.Equal(t, "Infra", res.Data[1].Metric.Namespace)

	_, err = promrw.Decompress([]byte("not snappy"))
	assert.Error(t, err)
}
