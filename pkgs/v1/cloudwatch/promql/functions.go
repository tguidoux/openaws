package promql

import (
	"fmt"
	"math"
	"sort"
)

// functions lists the supported functions and whether their first argument
// is a range vector.
var functions = map[string]bool{
	"rate": true, "irate": true, "increase": true, "delta": true, "idelta": true, "resets": true, "changes": true,
	"avg_over_time": true, "sum_over_time": true, "min_over_time": true, "max_over_time": true,
	"count_over_time": true, "last_over_time": true, "stddev_over_time": true, "stdvar_over_time": true,
	"quantile_over_time": true, "present_over_time": true,
	"abs": false, "ceil": false, "floor": false, "round": false, "sqrt": false, "exp": false, "ln": false,
	"log2": false, "log10": false, "sgn": false, "clamp": false, "clamp_min": false, "clamp_max": false,
	"time": false, "timestamp": false, "vector": false, "scalar": false, "sort": false, "sort_desc": false,
	"absent": false, "label_replace": false,
}

var mathFuncs = map[string]func(float64) float64{
	"abs": math.Abs, "ceil": math.Ceil, "floor": math.Floor, "sqrt": math.Sqrt, "exp": math.Exp,
	"ln": math.Log, "log2": math.Log2, "log10": math.Log10,
	"sgn": func(x float64) float64 {
		switch {
		case x > 0:
			return 1
		case x < 0:
			return -1
		}
		return x
	},
}

func (ev *evaluator) evalCall(c *call, t int64) (value, error) {
	if functions[c.fn] {
		return ev.evalRangeFunc(c, t)
	}
	if f, ok := mathFuncs[c.fn]; ok {
		if len(c.args) != 1 {
			return nil, ErrBadQuery{fmt.Errorf("%s takes 1 argument", c.fn)}
		}
		vec, err := ev.evalVector(c.args[0], t)
		if err != nil {
			return nil, err
		}
		return mapVector(vec, f), nil
	}
	switch c.fn {
	case "time":
		return scalarVal(float64(t) / 1000), nil
	case "vector":
		if len(c.args) != 1 {
			return nil, ErrBadQuery{fmt.Errorf("vector takes 1 argument")}
		}
		v, err := ev.evalScalar(c.args[0], t)
		if err != nil {
			return nil, err
		}
		return vector{{labels: Labels{}, v: v}}, nil
	case "scalar":
		if len(c.args) != 1 {
			return nil, ErrBadQuery{fmt.Errorf("scalar takes 1 argument")}
		}
		vec, err := ev.evalVector(c.args[0], t)
		if err != nil {
			return nil, err
		}
		if len(vec) != 1 {
			return scalarVal(math.NaN()), nil
		}
		return scalarVal(vec[0].v), nil
	case "timestamp":
		vs, ok := c.args[0].(*vectorSel)
		if !ok || len(c.args) != 1 {
			return nil, ErrBadQuery{fmt.Errorf("timestamp takes 1 vector selector")}
		}
		series, err := ev.load(vs, ev.start-ev.e.lookback(), ev.end)
		if err != nil {
			return nil, err
		}
		ts := t - vs.offset.Milliseconds()
		var out vector
		for _, s := range series {
			pts := window(s.Points, ts-ev.e.lookback(), ts)
			if len(pts) > 0 {
				out = append(out, sample{labels: s.Labels.dropName(), v: float64(pts[len(pts)-1].T) / 1000})
			}
		}
		return out, nil
	case "round":
		vec, err := ev.evalVector(c.args[0], t)
		if err != nil {
			return nil, err
		}
		to := 1.0
		if len(c.args) == 2 {
			if to, err = ev.evalScalar(c.args[1], t); err != nil {
				return nil, err
			}
		}
		return mapVector(vec, func(x float64) float64 { return math.Floor(x/to+0.5) * to }), nil
	case "clamp", "clamp_min", "clamp_max":
		want := map[string]int{"clamp": 3, "clamp_min": 2, "clamp_max": 2}[c.fn]
		if len(c.args) != want {
			return nil, ErrBadQuery{fmt.Errorf("%s takes %d arguments", c.fn, want)}
		}
		vec, err := ev.evalVector(c.args[0], t)
		if err != nil {
			return nil, err
		}
		a, err := ev.evalScalar(c.args[1], t)
		if err != nil {
			return nil, err
		}
		lo, hi := math.Inf(-1), math.Inf(1)
		switch c.fn {
		case "clamp":
			b, err := ev.evalScalar(c.args[2], t)
			if err != nil {
				return nil, err
			}
			lo, hi = a, b
		case "clamp_min":
			lo = a
		default:
			hi = a
		}
		return mapVector(vec, func(x float64) float64 { return math.Max(lo, math.Min(hi, x)) }), nil
	case "sort", "sort_desc":
		vec, err := ev.evalVector(c.args[0], t)
		if err != nil {
			return nil, err
		}
		out := append(vector(nil), vec...)
		sort.SliceStable(out, func(i, j int) bool {
			if c.fn == "sort" {
				return out[i].v < out[j].v
			}
			return out[i].v > out[j].v
		})
		return out, nil
	case "absent":
		vec, err := ev.evalVector(c.args[0], t)
		if err != nil {
			return nil, err
		}
		if len(vec) > 0 {
			return vector{}, nil
		}
		lbls := map[string]string{}
		if vs, ok := c.args[0].(*vectorSel); ok {
			for _, m := range vs.matchers {
				if m.Type == MatchEqual && m.Name != NameLabel {
					lbls[m.Name] = m.Value
				}
			}
		}
		return vector{{labels: NewLabels(lbls), v: 1}}, nil
	case "label_replace":
		return ev.labelReplace(c, t)
	}
	return nil, ErrBadQuery{fmt.Errorf("unsupported function %q", c.fn)}
}

func mapVector(vec vector, f func(float64) float64) vector {
	out := make(vector, len(vec))
	for i, s := range vec {
		out[i] = sample{labels: s.labels.dropName(), v: f(s.v)}
	}
	return out
}

func (ev *evaluator) labelReplace(c *call, t int64) (value, error) {
	if len(c.args) != 5 {
		return nil, ErrBadQuery{fmt.Errorf("label_replace takes 5 arguments")}
	}
	vec, err := ev.evalVector(c.args[0], t)
	if err != nil {
		return nil, err
	}
	strs := make([]string, 4)
	for i := range strs {
		s, ok := c.args[i+1].(stringLit)
		if !ok {
			return nil, ErrBadQuery{fmt.Errorf("label_replace arguments 2-5 must be strings")}
		}
		strs[i] = s.s
	}
	dst, repl, src, re := strs[0], strs[1], strs[2], strs[3]
	m, err := NewMatcher(MatchRegexp, src, re)
	if err != nil {
		return nil, ErrBadQuery{err}
	}
	out := make(vector, 0, len(vec))
	for _, s := range vec {
		v := s.labels.Get(src)
		idx := m.re.FindStringSubmatchIndex(v)
		if idx == nil {
			out = append(out, s)
			continue
		}
		res := string(m.re.ExpandString(nil, repl, v, idx))
		lm := s.labels.Map()
		if res == "" {
			delete(lm, dst)
		} else {
			lm[dst] = res
		}
		out = append(out, sample{labels: NewLabels(lm), v: s.v})
	}
	return out, nil
}

func (ev *evaluator) evalRangeFunc(c *call, t int64) (value, error) {
	idx := 0
	var param float64
	if c.fn == "quantile_over_time" {
		if len(c.args) != 2 {
			return nil, ErrBadQuery{fmt.Errorf("quantile_over_time takes 2 arguments")}
		}
		var err error
		if param, err = ev.evalScalar(c.args[0], t); err != nil {
			return nil, err
		}
		idx = 1
	} else if len(c.args) != 1 {
		return nil, ErrBadQuery{fmt.Errorf("%s takes 1 argument", c.fn)}
	}
	ms, ok := c.args[idx].(*matrixSel)
	if !ok {
		return nil, ErrBadQuery{fmt.Errorf("expected type range vector in call to function %q", c.fn)}
	}
	v, err := ev.eval(ms, t)
	if err != nil {
		return nil, err
	}
	mat := v.(matrixVal)
	rng := float64(ms.rng.Milliseconds()) / 1000
	ts := t - ms.vs.offset.Milliseconds()
	out := make(vector, 0, len(mat))
	for _, s := range mat {
		val, ok := rangeValue(c.fn, s.Points, rng, float64(ts)/1000, param)
		if !ok {
			continue
		}
		lbls := s.Labels.dropName()
		if c.fn == "last_over_time" {
			lbls = s.Labels
		}
		out = append(out, sample{labels: lbls, v: val})
	}
	return out, nil
}

func rangeValue(fn string, pts []Point, rng, evalT, param float64) (float64, bool) {
	n := len(pts)
	switch fn {
	case "rate", "increase", "delta":
		if n < 2 {
			return 0, false
		}
		return extrapolatedDelta(pts, rng, evalT, fn != "delta", fn == "rate")
	case "irate", "idelta":
		if n < 2 {
			return 0, false
		}
		a, b := pts[n-2], pts[n-1]
		d := b.V - a.V
		if fn == "irate" {
			if d < 0 {
				d = b.V
			}
			dt := float64(b.T-a.T) / 1000
			if dt == 0 {
				return 0, false
			}
			return d / dt, true
		}
		return d, true
	case "resets", "changes":
		cnt := 0
		for i := 1; i < n; i++ {
			if (fn == "resets" && pts[i].V < pts[i-1].V) || (fn == "changes" && pts[i].V != pts[i-1].V) {
				cnt++
			}
		}
		return float64(cnt), true
	case "count_over_time":
		return float64(n), true
	case "present_over_time":
		return 1, true
	case "last_over_time":
		return pts[n-1].V, true
	case "quantile_over_time":
		xs := make([]float64, n)
		for i, p := range pts {
			xs[i] = p.V
		}
		return quantile(param, xs), true
	}
	xs := make([]float64, n)
	for i, p := range pts {
		xs[i] = p.V
	}
	op := map[string]string{"avg_over_time": "avg", "sum_over_time": "sum", "min_over_time": "min",
		"max_over_time": "max", "stddev_over_time": "stddev", "stdvar_over_time": "stdvar"}[fn]
	return aggregateValues(op, xs, 0), true
}

// extrapolatedDelta implements Prometheus' rate/increase/delta extrapolation.
func extrapolatedDelta(pts []Point, rng, evalT float64, isCounter, isRate bool) (float64, bool) {
	first, last := pts[0], pts[len(pts)-1]
	result := last.V - first.V
	if isCounter {
		prev := first.V
		for _, p := range pts[1:] {
			if p.V < prev {
				result += prev
			}
			prev = p.V
		}
	}
	rangeStart := evalT - rng
	rangeEnd := evalT
	firstT := float64(first.T) / 1000
	lastT := float64(last.T) / 1000
	durationToStart := firstT - rangeStart
	durationToEnd := rangeEnd - lastT
	sampled := lastT - firstT
	if sampled <= 0 {
		return 0, false
	}
	avgInterval := sampled / float64(len(pts)-1)
	if isCounter && result > 0 && first.V >= 0 {
		durationToZero := sampled * (first.V / result)
		if durationToZero < durationToStart {
			durationToStart = durationToZero
		}
	}
	threshold := avgInterval * 1.1
	extrapolate := sampled
	if durationToStart < threshold {
		extrapolate += durationToStart
	} else {
		extrapolate += avgInterval / 2
	}
	if durationToEnd < threshold {
		extrapolate += durationToEnd
	} else {
		extrapolate += avgInterval / 2
	}
	result *= extrapolate / sampled
	if isRate {
		result /= rng
	}
	return result, true
}
