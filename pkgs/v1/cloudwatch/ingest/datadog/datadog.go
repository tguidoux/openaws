// Package datadog converts Datadog metric intake payloads (what the Datadog
// agent, DogStatsD forwarders, the OpenTelemetry Datadog exporter and the
// Datadog API clients send) to OpenCloudWatch data points:
//
//   - POST /api/v1/series                JSON
//   - POST /api/v2/series                JSON or protobuf (agent MetricPayload)
//   - POST /api/v1/distribution_points   JSON
//   - POST /api/beta/sketches            protobuf (agent SketchPayload)
//
// Tags become dimensions ("key:value"; bare tags get the value "true"), the
// host becomes the "host" dimension, and the namespace is the configured one
// unless a "cloudwatch.namespace:<ns>" tag overrides it.
package datadog

import (
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/ingest/pb"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/sketch"
	"google.golang.org/protobuf/encoding/protowire"
)

// Datadog metric types (v2 enum values and v1 names).
const (
	typeCount = 1
	typeRate  = 2
	typeGauge = 3
)

// Converter turns Datadog payloads into data points.
type Converter struct {
	// Namespace is assigned to every metric without a namespace override tag.
	Namespace string
}

func (c Converter) metric(name, host, device string, tags []string, resources [][2]string) model.MetricID {
	b := model.NewDimensionBuilder()
	for _, t := range tags {
		b.AddTag(t)
	}
	for _, r := range resources {
		b.Add(r[0], r[1])
	}
	if host != "" {
		b.Add("host", host)
	}
	if device != "" {
		b.Add("device", device)
	}
	dims, _ := b.Dimensions()
	return model.NewMetricID(b.Namespace(c.Namespace), model.TruncateName(name), dims)
}

func kindOf(t int) string {
	if t == typeCount {
		return model.KindCounter
	}
	return model.KindGauge
}

// rateValue converts a Datadog rate (per second over `interval` seconds) to
// the count it represents, so rates are stored like counts: as increments
// whose CloudWatch Sum is the total over the period. Without an interval
// the value is kept as a per-second gauge.
func rateValue(t int, v float64, interval int64) (float64, string, string) {
	if t == typeRate && interval > 0 {
		return v * float64(interval), model.KindCounter, "Count"
	}
	return v, kindOf(t), ""
}

func unitOf(t int, unit string) string {
	u := model.NormalizeUnit(unit)
	if t == typeRate && u == model.UnitNone {
		return "Count/Second"
	}
	return u
}

func orUnit(preferred, fallback string) string {
	if preferred != "" && (fallback == model.UnitNone || fallback == "Count/Second") {
		return preferred
	}
	return fallback
}

func ts(sec float64) time.Time {
	s, frac := math.Modf(sec)
	return time.Unix(int64(s), int64(frac*1e9)).UTC()
}

// ---- /api/v1/series ----

type v1Payload struct {
	Series []struct {
		Metric   string          `json:"metric"`
		Points   [][]json.Number `json:"points"`
		Type     string          `json:"type"`
		Interval int64           `json:"interval"`
		Host     string          `json:"host"`
		Device   string          `json:"device"`
		Tags     []string        `json:"tags"`
		Unit     string          `json:"unit"`
	} `json:"series"`
}

func v1Type(s string) int {
	switch s {
	case "count":
		return typeCount
	case "rate":
		return typeRate
	default:
		return typeGauge
	}
}

// V1Series converts a /api/v1/series JSON body.
func (c Converter) V1Series(body []byte) ([]model.Datum, error) {
	var p v1Payload
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, fmt.Errorf("invalid /api/v1/series payload: %w", err)
	}
	var out []model.Datum
	for _, s := range p.Series {
		if s.Metric == "" {
			continue
		}
		typ := v1Type(s.Type)
		m := c.metric(s.Metric, s.Host, s.Device, s.Tags, nil)
		for _, pt := range s.Points {
			if len(pt) != 2 {
				return nil, fmt.Errorf("series %q: each point must be [timestamp, value]", s.Metric)
			}
			t, err1 := pt[0].Float64()
			v, err2 := pt[1].Float64()
			if err1 != nil || err2 != nil {
				return nil, fmt.Errorf("series %q: invalid point", s.Metric)
			}
			at := ts(t)
			val, kind, unit := rateValue(typ, v, s.Interval)
			out = append(out, model.Datum{Metric: m, Timestamp: at, Unit: orUnit(unit, unitOf(typ, s.Unit)), Kind: kind, Agg: model.SingleValue(val, at)})
		}
	}
	return out, nil
}

// ---- /api/v2/series JSON ----

type v2Payload struct {
	Series []struct {
		Metric   string   `json:"metric"`
		Type     int      `json:"type"`
		Unit     string   `json:"unit"`
		Interval int64    `json:"interval"`
		Tags     []string `json:"tags"`
		Points   []struct {
			Timestamp int64   `json:"timestamp"`
			Value     float64 `json:"value"`
		} `json:"points"`
		Resources []struct {
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"resources"`
	} `json:"series"`
}

// V2SeriesJSON converts a /api/v2/series JSON body.
func (c Converter) V2SeriesJSON(body []byte) ([]model.Datum, error) {
	var p v2Payload
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, fmt.Errorf("invalid /api/v2/series payload: %w", err)
	}
	var out []model.Datum
	for _, s := range p.Series {
		if s.Metric == "" {
			continue
		}
		host, res := splitResources(func(yield func(typ, name string)) {
			for _, r := range s.Resources {
				yield(r.Type, r.Name)
			}
		})
		m := c.metric(s.Metric, host, "", s.Tags, res)
		for _, pt := range s.Points {
			at := time.Unix(pt.Timestamp, 0).UTC()
			val, kind, unit := rateValue(s.Type, pt.Value, s.Interval)
			out = append(out, model.Datum{Metric: m, Timestamp: at, Unit: orUnit(unit, unitOf(s.Type, s.Unit)), Kind: kind, Agg: model.SingleValue(val, at)})
		}
	}
	return out, nil
}

// splitResources extracts the host resource and turns the others into
// dimension pairs (resource type = dimension name).
func splitResources(each func(yield func(typ, name string))) (host string, res [][2]string) {
	each(func(typ, name string) {
		if typ == "host" {
			host = name
			return
		}
		if typ != "" && name != "" {
			res = append(res, [2]string{typ, name})
		}
	})
	return host, res
}

// ---- /api/v2/series protobuf (MetricPayload) ----

// V2SeriesProto converts a /api/v2/series protobuf body
// (datadog.agentpayload.MetricPayload).
func (c Converter) V2SeriesProto(body []byte) ([]model.Datum, error) {
	var out []model.Datum
	err := pb.Each(body, func(f pb.Field) error {
		if f.Num != 1 {
			return nil
		}
		d, err := c.decodeSeries(f.Bytes)
		out = append(out, d...)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("invalid /api/v2/series protobuf payload: %w", err)
	}
	return out, nil
}

type point struct {
	v float64
	t int64
}

func (c Converter) decodeSeries(msg []byte) ([]model.Datum, error) {
	var (
		name, unit string
		typ        int
		interval   int64
		tags       []string
		points     []point
		resources  [][2]string
	)
	err := pb.Each(msg, func(f pb.Field) error {
		switch f.Num {
		case 1: // Resource
			var r [2]string
			if err := pb.Each(f.Bytes, func(rf pb.Field) error {
				if rf.Num == 1 {
					r[0] = rf.String()
				} else if rf.Num == 2 {
					r[1] = rf.String()
				}
				return nil
			}); err != nil {
				return err
			}
			resources = append(resources, r)
		case 2:
			name = f.String()
		case 3:
			tags = append(tags, f.String())
		case 4: // MetricPoint
			var p point
			if err := pb.Each(f.Bytes, func(pf pb.Field) error {
				if pf.Num == 1 {
					p.v = pf.Double()
				} else if pf.Num == 2 {
					p.t = pf.Int64()
				}
				return nil
			}); err != nil {
				return err
			}
			points = append(points, p)
		case 5:
			typ = int(f.Varint)
		case 6:
			unit = f.String()
		case 8:
			interval = f.Int64()
		}
		return nil
	})
	if err != nil || name == "" {
		return nil, err
	}
	host, res := splitResources(func(yield func(typ, name string)) {
		for _, r := range resources {
			yield(r[0], r[1])
		}
	})
	m := c.metric(name, host, "", tags, res)
	out := make([]model.Datum, 0, len(points))
	for _, p := range points {
		at := time.Unix(p.t, 0).UTC()
		val, kind, u := rateValue(typ, p.v, interval)
		out = append(out, model.Datum{Metric: m, Timestamp: at, Unit: orUnit(u, unitOf(typ, unit)), Kind: kind, Agg: model.SingleValue(val, at)})
	}
	return out, nil
}

// ---- /api/v1/distribution_points ----

type distPayload struct {
	Series []struct {
		Metric string              `json:"metric"`
		Points [][]json.RawMessage `json:"points"`
		Host   string              `json:"host"`
		Tags   []string            `json:"tags"`
	} `json:"series"`
}

// DistributionPoints converts a /api/v1/distribution_points JSON body: each
// point is [timestamp, [values...]].
func (c Converter) DistributionPoints(body []byte) ([]model.Datum, error) {
	var p distPayload
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, fmt.Errorf("invalid /api/v1/distribution_points payload: %w", err)
	}
	var out []model.Datum
	for _, s := range p.Series {
		if s.Metric == "" {
			continue
		}
		m := c.metric(s.Metric, s.Host, "", s.Tags, nil)
		for _, pt := range s.Points {
			if len(pt) != 2 {
				return nil, fmt.Errorf("distribution %q: each point must be [timestamp, [values]]", s.Metric)
			}
			var t float64
			var values []float64
			if err := json.Unmarshal(pt[0], &t); err != nil {
				return nil, fmt.Errorf("distribution %q: invalid timestamp", s.Metric)
			}
			if err := json.Unmarshal(pt[1], &values); err != nil {
				return nil, fmt.Errorf("distribution %q: invalid values", s.Metric)
			}
			if len(values) == 0 {
				continue
			}
			at := ts(t)
			out = append(out, model.Datum{Metric: m, Timestamp: at, Unit: model.UnitNone, Agg: model.WeightedValues(values, nil, at)})
		}
	}
	return out, nil
}

// ---- /api/beta/sketches (SketchPayload) ----

// Sketches converts a /api/beta/sketches protobuf body
// (datadog.agentpayload.SketchPayload). Dogsketch bins use the same key
// mapping as package sketch, so they are imported as-is.
func (c Converter) Sketches(body []byte) ([]model.Datum, error) {
	var out []model.Datum
	err := pb.Each(body, func(f pb.Field) error {
		if f.Num != 1 {
			return nil
		}
		d, err := c.decodeSketch(f.Bytes)
		out = append(out, d...)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("invalid /api/beta/sketches payload: %w", err)
	}
	return out, nil
}

func (c Converter) decodeSketch(msg []byte) ([]model.Datum, error) {
	var (
		name, host string
		tags       []string
		dogs       [][]byte
	)
	err := pb.Each(msg, func(f pb.Field) error {
		switch f.Num {
		case 1:
			name = f.String()
		case 2:
			host = f.String()
		case 4:
			tags = append(tags, f.String())
		case 7:
			dogs = append(dogs, f.Bytes)
		}
		return nil
	})
	if err != nil || name == "" {
		return nil, err
	}
	m := c.metric(name, host, "", tags, nil)
	out := make([]model.Datum, 0, len(dogs))
	for _, d := range dogs {
		agg, at, err := decodeDogsketch(d)
		if err != nil {
			return nil, err
		}
		if agg.Empty() {
			continue
		}
		out = append(out, model.Datum{Metric: m, Timestamp: at, Unit: model.UnitNone, Agg: agg})
	}
	return out, nil
}

func decodeDogsketch(msg []byte) (model.Agg, time.Time, error) {
	var (
		t      int64
		agg    model.Agg
		keys   []uint64
		counts []uint64
	)
	err := pb.Each(msg, func(f pb.Field) error {
		var err error
		switch f.Num {
		case 1:
			t = f.Int64()
		case 2:
			agg.Count = float64(f.Int64())
		case 3:
			agg.Min = f.Double()
		case 4:
			agg.Max = f.Double()
		case 6:
			agg.Sum = f.Double()
		case 7:
			keys, err = pb.Varints(f, keys)
		case 8:
			counts, err = pb.Varints(f, counts)
		}
		return err
	})
	if err != nil {
		return agg, time.Time{}, err
	}
	if len(keys) != len(counts) {
		return agg, time.Time{}, fmt.Errorf("dogsketch has %d keys but %d counts", len(keys), len(counts))
	}
	at := time.Unix(t, 0).UTC()
	agg.Sketch = sketch.New()
	for i, k := range keys {
		agg.Sketch.AddBin(int32(protowire.DecodeZigZag(k)), float64(counts[i]))
	}
	if agg.Count == 0 {
		agg.Count = agg.Sketch.Count()
	}
	if agg.Count > 0 {
		agg.Last = agg.Sum / agg.Count
	}
	agg.LastT = at.UnixMilli()
	return agg, at, nil
}
