// Package promrw converts Prometheus remote_write v1 requests
// (prometheus.WriteRequest, snappy-compressed protobuf) to OpenCloudWatch
// data points.
//
// Every sample is stored as a gauge-like value under MetricName = __name__
// and Dimensions = the other labels. The namespace is the configured one
// unless a "cloudwatch_namespace" label overrides it. Counters are stored as
// sent (cumulative) because remote_write carries no type information for
// most senders; use the Prometheus query API's rate()/increase() to read them.
// Native histograms are not supported (their samples are skipped).
package promrw

import (
	"fmt"
	"math"
	"time"

	"github.com/klauspost/compress/snappy"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/ingest/pb"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
)

// staleNaN is the Prometheus staleness marker.
const staleNaN uint64 = 0x7ff0000000000002

// Converter turns remote_write requests into data points.
type Converter struct {
	// Namespace is assigned to every metric without a cloudwatch_namespace label.
	Namespace string
}

// Decompress snappy-decodes a remote_write body (block format).
func Decompress(body []byte) ([]byte, error) {
	out, err := snappy.Decode(nil, body)
	if err != nil {
		return nil, fmt.Errorf("invalid snappy payload: %w", err)
	}
	return out, nil
}

// Result is the outcome of a conversion.
type Result struct {
	Data    []model.Datum
	Skipped int
}

// Convert converts an uncompressed WriteRequest protobuf.
func (c Converter) Convert(msg []byte) (Result, error) {
	var res Result
	err := pb.Each(msg, func(f pb.Field) error {
		if f.Num != 1 { // timeseries
			return nil
		}
		return c.timeseries(f.Bytes, &res)
	})
	if err != nil {
		return Result{}, fmt.Errorf("invalid remote_write payload: %w", err)
	}
	return res, nil
}

func (c Converter) timeseries(msg []byte, res *Result) error {
	b := model.NewDimensionBuilder()
	var name string
	type sample struct {
		v  float64
		t  int64
		ok bool
	}
	var samples []sample
	histograms := 0
	err := pb.Each(msg, func(f pb.Field) error {
		switch f.Num {
		case 1: // Label
			var k, v string
			if err := pb.Each(f.Bytes, func(lf pb.Field) error {
				if lf.Num == 1 {
					k = lf.String()
				} else if lf.Num == 2 {
					v = lf.String()
				}
				return nil
			}); err != nil {
				return err
			}
			if k == "__name__" {
				name = v
			} else if v != "" {
				b.Add(k, v)
			}
		case 2: // Sample
			var s sample
			if err := pb.Each(f.Bytes, func(sf pb.Field) error {
				if sf.Num == 1 {
					s.v, s.ok = sf.Double(), sf.Fixed64 != staleNaN
				} else if sf.Num == 2 {
					s.t = sf.Int64()
				}
				return nil
			}); err != nil {
				return err
			}
			samples = append(samples, s)
		case 4: // Histogram (native)
			histograms++
		}
		return nil
	})
	if err != nil {
		return err
	}
	res.Skipped += histograms
	if name == "" {
		res.Skipped += len(samples)
		return nil
	}
	dims, _ := b.Dimensions()
	m := model.NewMetricID(b.Namespace(c.Namespace), model.TruncateName(name), dims)
	for _, s := range samples {
		if !s.ok || math.IsNaN(s.v) || math.IsInf(s.v, 0) {
			res.Skipped++
			continue
		}
		at := time.UnixMilli(s.t).UTC()
		res.Data = append(res.Data, model.Datum{Metric: m, Timestamp: at, Unit: model.UnitNone, Agg: model.SingleValue(s.v, at)})
	}
	return nil
}
