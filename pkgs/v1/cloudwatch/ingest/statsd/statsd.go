// Package statsd parses StatsD / DogStatsD metric lines and aggregates them
// into OpenCloudWatch data points per flush interval (the same model as the
// reference gostatsd backend: counters summed, gauges last value, timers,
// histograms and distributions as full distributions, sets as unique counts).
//
// Line format: <name>:<value>[:<value>...]|<type>[|@<rate>][|#<tag>,<tag>][|T<unix ts>][|c:<container>]
// Types: c (counter), g (gauge, "+N"/"-N" are relative), ms / h / d
// (timer, histogram, distribution), s (set). Events (_e{) and service
// checks (_sc|) are ignored.
package statsd

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
)

// Metric types.
const (
	TypeCounter = "c"
	TypeGauge   = "g"
	TypeTimer   = "ms"
	TypeHisto   = "h"
	TypeDist    = "d"
	TypeSet     = "s"
)

// Sample is one parsed StatsD value.
type Sample struct {
	Name     string
	Type     string
	Value    float64
	Relative bool    // gauge "+N" / "-N"
	SetValue string  // set member
	Rate     float64 // sample rate (0 < rate <= 1)
	Tags     []string
	// Timestamp is the DogStatsD |T timestamp (zero when absent).
	Timestamp time.Time
}

// ErrIgnored is returned for events and service checks.
var ErrIgnored = fmt.Errorf("statsd: event or service check ignored")

// ParseLine parses one line (which may carry several ':'-separated values).
func ParseLine(line string) ([]Sample, error) {
	line = strings.TrimSpace(line)
	if line == "" {
		return nil, nil
	}
	if strings.HasPrefix(line, "_e{") || strings.HasPrefix(line, "_sc|") {
		return nil, ErrIgnored
	}
	parts := strings.Split(line, "|")
	if len(parts) < 2 {
		return nil, fmt.Errorf("statsd: missing type in %q", line)
	}
	nameValues := parts[0]
	colon := strings.IndexByte(nameValues, ':')
	if colon <= 0 {
		return nil, fmt.Errorf("statsd: missing value in %q", line)
	}
	name := nameValues[:colon]
	values := strings.Split(nameValues[colon+1:], ":")
	typ := parts[1]
	switch typ {
	case TypeCounter, TypeGauge, TypeTimer, TypeHisto, TypeDist, TypeSet:
	default:
		return nil, fmt.Errorf("statsd: unknown metric type %q", typ)
	}
	base := Sample{Name: name, Type: typ, Rate: 1}
	for _, p := range parts[2:] {
		switch {
		case strings.HasPrefix(p, "@"):
			r, err := strconv.ParseFloat(p[1:], 64)
			if err != nil || r < 1e-6 || r > 1 {
				return nil, fmt.Errorf("statsd: invalid sample rate %q", p)
			}
			base.Rate = r
		case strings.HasPrefix(p, "#"):
			for _, t := range strings.Split(p[1:], ",") {
				if t != "" {
					base.Tags = append(base.Tags, t)
				}
			}
		case strings.HasPrefix(p, "T"):
			ts, err := strconv.ParseInt(p[1:], 10, 64)
			if err == nil {
				base.Timestamp = time.Unix(ts, 0).UTC()
			}
		}
	}
	out := make([]Sample, 0, len(values))
	for _, v := range values {
		s := base
		if typ == TypeSet {
			s.SetValue = v
			out = append(out, s)
			continue
		}
		if typ == TypeGauge && (strings.HasPrefix(v, "+") || strings.HasPrefix(v, "-")) {
			s.Relative = true
		}
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, fmt.Errorf("statsd: invalid value %q", v)
		}
		s.Value = f
		out = append(out, s)
	}
	return out, nil
}

// maxRememberedGauges bounds the memory used to resolve relative gauge
// updates; past it the remembered values are forgotten (relative updates
// then start from 0, like a restart).
const maxRememberedGauges = 100000

// Aggregator accumulates samples between flushes.
type Aggregator struct {
	namespace string

	mu      sync.Mutex
	entries map[string]*entry
	// gauges remembers the last gauge values so relative updates work across flushes.
	gauges map[string]float64
}

type entry struct {
	metric  model.MetricID
	typ     string
	values  []float64
	weights []float64
	sum     float64
	gauge   float64
	set     map[string]struct{}
	ts      time.Time
}

// NewAggregator creates an aggregator assigning the given namespace (unless a
// "cloudwatch.namespace" tag overrides it).
func NewAggregator(namespace string) *Aggregator {
	return &Aggregator{namespace: namespace, entries: map[string]*entry{}, gauges: map[string]float64{}}
}

// Add records samples.
func (a *Aggregator) Add(samples []Sample) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, s := range samples {
		b := model.NewDimensionBuilder()
		for _, t := range s.Tags {
			b.AddTag(t)
		}
		dims, _ := b.Dimensions()
		m := model.NewMetricID(b.Namespace(a.namespace), model.TruncateName(s.Name), dims)
		key := s.Type + "\x00" + m.Canonical()
		if !s.Timestamp.IsZero() {
			key += "\x00" + strconv.FormatInt(s.Timestamp.Unix(), 10)
		}
		e := a.entries[key]
		if e == nil {
			e = &entry{metric: m, typ: s.Type, ts: s.Timestamp}
			a.entries[key] = e
			if s.Type == TypeGauge {
				e.gauge = a.gauges[m.Canonical()]
			}
		}
		switch s.Type {
		case TypeCounter:
			e.sum += s.Value / s.Rate
		case TypeGauge:
			if s.Relative {
				e.gauge += s.Value
			} else {
				e.gauge = s.Value
			}
			if len(a.gauges) >= maxRememberedGauges {
				a.gauges = map[string]float64{}
			}
			a.gauges[m.Canonical()] = e.gauge
		case TypeSet:
			if e.set == nil {
				e.set = map[string]struct{}{}
			}
			e.set[s.SetValue] = struct{}{}
		default:
			e.values = append(e.values, s.Value)
			e.weights = append(e.weights, 1/s.Rate)
		}
	}
}

// Flush returns the aggregated data points (stamped now unless the samples
// carried a timestamp) and resets the aggregator.
func (a *Aggregator) Flush(now time.Time) []model.Datum {
	a.mu.Lock()
	entries := a.entries
	a.entries = map[string]*entry{}
	a.mu.Unlock()
	out := make([]model.Datum, 0, len(entries))
	for _, e := range entries {
		at := now.UTC()
		if !e.ts.IsZero() {
			at = e.ts
		}
		d := model.Datum{Metric: e.metric, Timestamp: at, Unit: model.UnitNone}
		switch e.typ {
		case TypeCounter:
			d.Kind = model.KindCounter
			d.Unit = "Count"
			d.Agg = model.SingleValue(e.sum, at)
		case TypeGauge:
			d.Agg = model.SingleValue(e.gauge, at)
		case TypeSet:
			d.Unit = "Count"
			d.Agg = model.SingleValue(float64(len(e.set)), at)
		case TypeTimer:
			d.Unit = "Milliseconds"
			d.Agg = model.WeightedValues(e.values, e.weights, at)
		default:
			d.Agg = model.WeightedValues(e.values, e.weights, at)
		}
		out = append(out, d)
	}
	return out
}
