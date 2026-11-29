// Package model holds the OpenCloudWatch data model shared by every intake
// (CloudWatch PutMetricData, Datadog, OTLP, Prometheus remote_write, StatsD)
// and every reader (CloudWatch Get*, Prometheus query API, Web UI).
//
// A metric is identified by Namespace + MetricName + Dimensions, exactly like
// CloudWatch. Every datum is normalized into an Agg (count, sum, min, max,
// last value and an optional percentile sketch), which merges losslessly for
// everything except percentiles (relative accuracy ~1%).
package model

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/sketch"
)

// AWS limits enforced by PutMetricData and applied (by truncation) to the
// other intakes so every stored metric stays readable through the CloudWatch API.
const (
	MaxDimensions      = 30
	MaxNameLength      = 255
	MaxDimensionLength = 1024
)

// NamespaceOverrideKey is the tag/attribute key that overrides the namespace
// an intake assigns (Datadog tag "cloudwatch.namespace:Foo", OTLP attribute
// "cloudwatch.namespace"). Prometheus label names cannot contain dots, so
// remote_write and the Prometheus query API use PromNamespaceLabel instead.
const (
	NamespaceOverrideKey = "cloudwatch.namespace"
	PromNamespaceLabel   = "cloudwatch_namespace"
)

// Dimension is a name/value pair that is part of a metric's identity.
type Dimension struct {
	Name  string `json:"Name"`
	Value string `json:"Value"`
}

// MetricID identifies a metric: namespace, name and dimensions sorted by name.
type MetricID struct {
	Namespace  string      `json:"Namespace"`
	MetricName string      `json:"MetricName"`
	Dimensions []Dimension `json:"Dimensions,omitempty"`
}

// NewMetricID builds a MetricID with dimensions sorted by name. Duplicate
// names keep the last value.
func NewMetricID(namespace, name string, dims []Dimension) MetricID {
	return MetricID{Namespace: namespace, MetricName: name, Dimensions: NormalizeDimensions(dims)}
}

// NormalizeDimensions sorts dimensions by name and removes duplicates (the
// last occurrence wins). It returns nil for an empty list.
func NormalizeDimensions(dims []Dimension) []Dimension {
	if len(dims) == 0 {
		return nil
	}
	byName := make(map[string]string, len(dims))
	for _, d := range dims {
		byName[d.Name] = d.Value
	}
	out := make([]Dimension, 0, len(byName))
	for n, v := range byName {
		out = append(out, Dimension{Name: n, Value: v})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Canonical returns the canonical string form of the metric identity.
func (m MetricID) Canonical() string {
	var b strings.Builder
	b.WriteString(m.Namespace)
	b.WriteByte(0x1f)
	b.WriteString(m.MetricName)
	for _, d := range m.Dimensions {
		b.WriteByte(0x1e)
		b.WriteString(d.Name)
		b.WriteByte(0x1f)
		b.WriteString(d.Value)
	}
	return b.String()
}

// Hash returns a stable 16-byte hex identifier of the metric.
func (m MetricID) Hash() string {
	sum := sha256.Sum256([]byte(m.Canonical()))
	return hex.EncodeToString(sum[:16])
}

// Dimension returns the value of the named dimension.
func (m MetricID) Dimension(name string) (string, bool) {
	for _, d := range m.Dimensions {
		if d.Name == name {
			return d.Value, true
		}
	}
	return "", false
}

// Equal reports whether two metric identities are the same.
func (m MetricID) Equal(o MetricID) bool { return m.Canonical() == o.Canonical() }

// Datum is one normalized data point ready to be stored.
type Datum struct {
	Metric    MetricID
	Timestamp time.Time
	// Unit is a CloudWatch standard unit ("None" when unknown).
	Unit string
	// Kind tells readers how to interpret the samples (KindGauge or KindCounter).
	Kind string
	Agg  Agg
}

// Series kinds. Counters are always stored as per-interval increments
// (deltas), so the CloudWatch Sum statistic is the increase over the period;
// cumulative counters (OTLP cumulative sums, Prometheus counters) are
// converted by the intakes.
const (
	KindGauge   = ""
	KindCounter = "counter"
)

// Agg is a mergeable aggregate of samples.
type Agg struct {
	Count float64
	Sum   float64
	Min   float64
	Max   float64
	// Last is the most recent sample (by LastT, unix milliseconds). The
	// Prometheus query API reads it as the sample value.
	Last  float64
	LastT int64
	// Sketch holds the distribution for percentiles (nil for statistic sets).
	Sketch *sketch.Sketch
}

// SingleValue returns the aggregate of one sample observed at t.
func SingleValue(v float64, t time.Time) Agg {
	s := sketch.New()
	s.Add(v, 1)
	return Agg{Count: 1, Sum: v, Min: v, Max: v, Last: v, LastT: t.UnixMilli(), Sketch: s}
}

// WeightedValues returns the aggregate of values with matching counts (the
// CloudWatch Values/Counts form). A nil counts slice means 1 per value.
func WeightedValues(values, counts []float64, t time.Time) Agg {
	a := Agg{LastT: t.UnixMilli(), Sketch: sketch.New()}
	for i, v := range values {
		c := 1.0
		if counts != nil {
			c = counts[i]
		}
		if c <= 0 {
			continue
		}
		if a.Count == 0 || v < a.Min {
			a.Min = v
		}
		if a.Count == 0 || v > a.Max {
			a.Max = v
		}
		a.Count += c
		a.Sum += v * c
		a.Sketch.Add(v, c)
	}
	if a.Count > 0 {
		a.Last = a.Sum / a.Count
	}
	return a
}

// StatisticSet returns the aggregate of pre-aggregated statistics (no
// percentiles are available).
func StatisticSet(count, sum, min, max float64, t time.Time) Agg {
	last := 0.0
	if count > 0 {
		last = sum / count
	}
	return Agg{Count: count, Sum: sum, Min: min, Max: max, Last: last, LastT: t.UnixMilli()}
}

// Empty reports whether the aggregate holds no samples.
func (a Agg) Empty() bool { return a.Count <= 0 }

// Merge returns the combination of a and o.
func (a Agg) Merge(o Agg) Agg {
	if o.Empty() {
		return a
	}
	if a.Empty() {
		return o.clone()
	}
	out := Agg{
		Count: a.Count + o.Count,
		Sum:   a.Sum + o.Sum,
		Min:   minf(a.Min, o.Min),
		Max:   maxf(a.Max, o.Max),
		Last:  a.Last,
		LastT: a.LastT,
	}
	if o.LastT >= a.LastT {
		out.Last, out.LastT = o.Last, o.LastT
	}
	switch {
	case a.Sketch != nil && o.Sketch != nil:
		out.Sketch = a.Sketch.Clone()
		out.Sketch.Merge(o.Sketch)
	case a.Sketch != nil:
		out.Sketch = a.Sketch.Clone()
	case o.Sketch != nil:
		out.Sketch = o.Sketch.Clone()
	}
	return out
}

func (a Agg) clone() Agg {
	if a.Sketch != nil {
		a.Sketch = a.Sketch.Clone()
	}
	return a
}

// Average returns Sum/Count.
func (a Agg) Average() float64 {
	if a.Count == 0 {
		return 0
	}
	return a.Sum / a.Count
}

// Percentile returns the q-th quantile (0..1) and whether it is available.
func (a Agg) Percentile(q float64) (float64, bool) {
	if a.Sketch == nil || a.Sketch.Count() == 0 {
		return 0, false
	}
	v := a.Sketch.Quantile(q)
	// The sketch is approximate: never report values outside the exact range.
	return clamp(v, a.Min, a.Max), true
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func minf(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func maxf(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

// Series is the stored record of a metric (one per account + MetricID).
type Series struct {
	ID     string   `json:"id"`
	Metric MetricID `json:"metric"`
	Unit   string   `json:"unit,omitempty"`
	Kind   string   `json:"kind,omitempty"`
	// FirstSeen and LastSeen are the wall-clock times of the first and last write.
	FirstSeen time.Time `json:"firstSeen"`
	LastSeen  time.Time `json:"lastSeen"`
	// MinTS and MaxTS bound the timestamps of the stored data points.
	MinTS time.Time `json:"minTs"`
	MaxTS time.Time `json:"maxTs"`
	// Purged maps a storage tier name to the first chunk start (unix seconds)
	// not yet removed by retention.
	Purged map[string]int64 `json:"purged,omitempty"`
}
