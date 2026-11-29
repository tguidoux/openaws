package model

import (
	"fmt"
	"strconv"
	"strings"
)

// Standard CloudWatch statistics.
const (
	StatAverage     = "Average"
	StatSum         = "Sum"
	StatMinimum     = "Minimum"
	StatMaximum     = "Maximum"
	StatSampleCount = "SampleCount"
)

// StandardStatistics lists the statistics accepted by GetMetricStatistics' Statistics member.
var StandardStatistics = []string{StatAverage, StatSum, StatMinimum, StatMaximum, StatSampleCount}

// Stat is a parsed CloudWatch statistic: a standard statistic, a percentile
// (p99, p99.9), or a trimmed/winsorized statistic (tm90, tm(10%:90%), wm90,
// tc90, ts90, IQM).
type Stat struct {
	Name string
	kind string  // "std", "p", "tm", "wm", "tc", "ts"
	lo   float64 // lower bound (fraction)
	hi   float64 // upper bound (fraction)
}

// ParseStat parses a CloudWatch statistic name.
func ParseStat(s string) (Stat, error) {
	switch s {
	case StatAverage, StatSum, StatMinimum, StatMaximum, StatSampleCount:
		return Stat{Name: s, kind: "std"}, nil
	case "IQM":
		return Stat{Name: s, kind: "tm", lo: 0.25, hi: 0.75}, nil
	}
	lower := strings.ToLower(s)
	for _, prefix := range []string{"tm", "wm", "tc", "ts", "p"} {
		if !strings.HasPrefix(lower, prefix) {
			continue
		}
		rest := lower[len(prefix):]
		if prefix == "p" {
			v, err := parsePercent(rest)
			if err != nil {
				return Stat{}, fmt.Errorf("invalid statistic %q: %w", s, err)
			}
			return Stat{Name: s, kind: "p", hi: v}, nil
		}
		lo, hi, err := parseRange(rest)
		if err != nil {
			return Stat{}, fmt.Errorf("invalid statistic %q: %w", s, err)
		}
		return Stat{Name: s, kind: prefix, lo: lo, hi: hi}, nil
	}
	return Stat{}, fmt.Errorf("invalid statistic %q", s)
}

func parsePercent(s string) (float64, error) {
	s = strings.TrimSuffix(s, "%")
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v < 0 || v > 100 {
		return 0, fmt.Errorf("percentile must be between 0 and 100")
	}
	return v / 100, nil
}

// parseRange parses "90" (= 0%:90%) or "(10%:90%)".
func parseRange(s string) (float64, float64, error) {
	if !strings.HasPrefix(s, "(") {
		hi, err := parsePercent(s)
		return 0, hi, err
	}
	s = strings.TrimSuffix(strings.TrimPrefix(s, "("), ")")
	parts := strings.Split(s, ":")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("range must look like (10%%:90%%)")
	}
	lo, hi := 0.0, 1.0
	var err error
	if parts[0] != "" {
		if lo, err = parsePercent(parts[0]); err != nil {
			return 0, 0, err
		}
	}
	if parts[1] != "" {
		if hi, err = parsePercent(parts[1]); err != nil {
			return 0, 0, err
		}
	}
	if lo > hi {
		return 0, 0, fmt.Errorf("lower bound above upper bound")
	}
	return lo, hi, nil
}

// IsExtended reports whether the statistic is not one of the five standard ones.
func (s Stat) IsExtended() bool { return s.kind != "std" }

// Compute evaluates the statistic on an aggregate. ok is false when the value
// is not available (no samples, or a percentile on a statistic set).
func (s Stat) Compute(a Agg) (float64, bool) {
	if a.Empty() {
		return 0, false
	}
	switch s.kind {
	case "std":
		switch s.Name {
		case StatAverage:
			return a.Average(), true
		case StatSum:
			return a.Sum, true
		case StatMinimum:
			return a.Min, true
		case StatMaximum:
			return a.Max, true
		default:
			return a.Count, true
		}
	case "p":
		return a.Percentile(s.hi)
	}
	if a.Sketch == nil || a.Sketch.Count() == 0 {
		return 0, false
	}
	lo, _ := a.Percentile(s.lo)
	hi, _ := a.Percentile(s.hi)
	if s.lo == 0 {
		lo = a.Min
	}
	switch s.kind {
	case "tc":
		return a.Sketch.CountBetween(lo, hi), true
	case "ts":
		return a.Sketch.SumBetween(lo, hi), true
	case "tm":
		n := a.Sketch.CountBetween(lo, hi)
		if n == 0 {
			return 0, false
		}
		return a.Sketch.SumBetween(lo, hi) / n, true
	case "wm":
		// Winsorized mean: values outside [lo, hi] are clamped to the bounds.
		below := a.Count * s.lo
		above := a.Count * (1 - s.hi)
		inside := a.Sketch.SumBetween(lo, hi)
		return (inside + below*lo + above*hi) / a.Count, true
	}
	return 0, false
}
