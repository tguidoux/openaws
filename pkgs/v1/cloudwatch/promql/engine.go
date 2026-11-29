package promql

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"
)

// Point is one sample.
type Point struct {
	T int64 // unix milliseconds
	V float64
}

// Series is a labelled list of samples sorted by time.
type Series struct {
	Labels Labels
	Points []Point
}

// Storage provides series to the evaluator.
type Storage interface {
	// Select returns every series matching all matchers with its samples in
	// [mint, maxt] (unix milliseconds).
	Select(ctx context.Context, matchers []*Matcher, mint, maxt int64) ([]Series, error)
}

// Engine evaluates PromQL.
type Engine struct {
	// LookbackDelta is how far back an instant selector looks for a sample (default 5m).
	LookbackDelta time.Duration
	// MaxSamples bounds the samples loaded per query (default 5M).
	MaxSamples int
	// MaxSteps bounds the steps of a range query (default 11000, like Prometheus).
	MaxSteps int
}

// ValueType is the type of a query result.
type ValueType string

// Result types.
const (
	ValueScalar ValueType = "scalar"
	ValueVector ValueType = "vector"
	ValueMatrix ValueType = "matrix"
	ValueString ValueType = "string"
)

// Result is a query result.
type Result struct {
	Type ValueType
	// Matrix is set for range queries and range-vector instant queries.
	Matrix []Series
	// Vector is set for instant vector queries (one point per series).
	Vector []Series
	Scalar Point
	String string
}

// ErrBadQuery wraps parse and type errors.
type ErrBadQuery struct{ Err error }

func (e ErrBadQuery) Error() string { return e.Err.Error() }

func (e *Engine) lookback() int64 {
	if e.LookbackDelta <= 0 {
		return (5 * time.Minute).Milliseconds()
	}
	return e.LookbackDelta.Milliseconds()
}

// value is an intermediate result at one step: vector, scalarVal or matrixVal.
type value any

type vector []sample // instant vector at one step
type sample struct {
	labels Labels
	v      float64
}

type scalarVal float64

type matrixVal []Series // range vector at one step

// evaluator evaluates one query over steps.
type evaluator struct {
	e      *Engine
	ctx    context.Context
	st     Storage
	start  int64
	end    int64
	step   int64
	cache  map[*vectorSel][]Series
	loaded int
}

func (ev *evaluator) steps() []int64 {
	var out []int64
	for t := ev.start; t <= ev.end; t += ev.step {
		out = append(out, t)
		if ev.step == 0 {
			break
		}
	}
	return out
}

// InstantQuery evaluates an expression at time ts.
func (e *Engine) InstantQuery(ctx context.Context, st Storage, query string, ts time.Time) (Result, error) {
	n, err := Parse(query)
	if err != nil {
		return Result{}, ErrBadQuery{err}
	}
	t := ts.UnixMilli()
	ev := &evaluator{e: e, ctx: ctx, st: st, start: t, end: t, step: 0, cache: map[*vectorSel][]Series{}}
	if ms, ok := n.(*matrixSel); ok {
		series, err := ev.load(ms.vs, t-ms.rng.Milliseconds(), t)
		if err != nil {
			return Result{}, err
		}
		var out []Series
		for _, s := range series {
			pts := window(s.Points, t-ms.vs.offset.Milliseconds()-ms.rng.Milliseconds(), t-ms.vs.offset.Milliseconds())
			if len(pts) > 0 {
				out = append(out, Series{Labels: s.Labels, Points: pts})
			}
		}
		return Result{Type: ValueMatrix, Matrix: out}, nil
	}
	if s, ok := n.(stringLit); ok {
		return Result{Type: ValueString, String: s.s, Scalar: Point{T: t}}, nil
	}
	v, err := ev.eval(n, t)
	if err != nil {
		return Result{}, err
	}
	switch x := v.(type) {
	case scalarVal:
		return Result{Type: ValueScalar, Scalar: Point{T: t, V: float64(x)}}, nil
	case vector:
		out := make([]Series, 0, len(x))
		for _, s := range x {
			out = append(out, Series{Labels: s.labels, Points: []Point{{T: t, V: s.v}}})
		}
		return Result{Type: ValueVector, Vector: out}, nil
	}
	return Result{}, ErrBadQuery{fmt.Errorf("unexpected result type")}
}

// RangeQuery evaluates an expression at every step in [start, end].
func (e *Engine) RangeQuery(ctx context.Context, st Storage, query string, start, end time.Time, step time.Duration) (Result, error) {
	n, err := Parse(query)
	if err != nil {
		return Result{}, ErrBadQuery{err}
	}
	if step <= 0 {
		return Result{}, ErrBadQuery{fmt.Errorf("zero or negative query resolution step widths are not accepted")}
	}
	if end.Before(start) {
		return Result{}, ErrBadQuery{fmt.Errorf("end timestamp must not be before start time")}
	}
	maxSteps := e.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 11000
	}
	if int(end.Sub(start)/step) > maxSteps {
		return Result{}, ErrBadQuery{fmt.Errorf("exceeded maximum resolution of %d points per timeseries", maxSteps)}
	}
	if _, ok := n.(*matrixSel); ok {
		return Result{}, ErrBadQuery{fmt.Errorf("invalid expression type \"range vector\" for range query, must be Scalar or instant Vector")}
	}
	ev := &evaluator{e: e, ctx: ctx, st: st, start: start.UnixMilli(), end: end.UnixMilli(), step: step.Milliseconds(), cache: map[*vectorSel][]Series{}}
	bySeries := map[string]*Series{}
	var order []string
	for _, t := range ev.steps() {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		v, err := ev.eval(n, t)
		if err != nil {
			return Result{}, err
		}
		switch x := v.(type) {
		case scalarVal:
			s := bySeries[""]
			if s == nil {
				s = &Series{}
				bySeries[""] = s
				order = append(order, "")
			}
			s.Points = append(s.Points, Point{T: t, V: float64(x)})
		case vector:
			for _, smp := range x {
				k := smp.labels.Key()
				s := bySeries[k]
				if s == nil {
					s = &Series{Labels: smp.labels}
					bySeries[k] = s
					order = append(order, k)
				}
				s.Points = append(s.Points, Point{T: t, V: smp.v})
			}
		}
	}
	out := make([]Series, 0, len(order))
	for _, k := range order {
		out = append(out, *bySeries[k])
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Labels.Key() < out[j].Labels.Key() })
	return Result{Type: ValueMatrix, Matrix: out}, nil
}

// load fetches (once per query) every series of a selector over the whole
// evaluation range plus the given window.
func (ev *evaluator) load(vs *vectorSel, mint, maxt int64) ([]Series, error) {
	if s, ok := ev.cache[vs]; ok {
		return s, nil
	}
	off := vs.offset.Milliseconds()
	lo := mint - off
	if ev.start-(maxt-mint)-off < lo {
		lo = ev.start - (maxt - mint) - off
	}
	hi := ev.end - off
	series, err := ev.st.Select(ev.ctx, vs.matchers, lo, hi)
	if err != nil {
		return nil, err
	}
	max := ev.e.MaxSamples
	if max <= 0 {
		max = 5_000_000
	}
	for _, s := range series {
		ev.loaded += len(s.Points)
	}
	if ev.loaded > max {
		return nil, fmt.Errorf("query processing would load too many samples into memory")
	}
	ev.cache[vs] = series
	return series, nil
}

// window returns the points with mint < T <= maxt.
func window(pts []Point, mint, maxt int64) []Point {
	lo := sort.Search(len(pts), func(i int) bool { return pts[i].T > mint })
	hi := sort.Search(len(pts), func(i int) bool { return pts[i].T > maxt })
	return pts[lo:hi]
}

func (ev *evaluator) eval(n Node, t int64) (value, error) {
	switch x := n.(type) {
	case numberLit:
		return scalarVal(x.v), nil
	case stringLit:
		return nil, ErrBadQuery{fmt.Errorf("string literals are only allowed as function arguments")}
	case *unary:
		v, err := ev.eval(x.expr, t)
		if err != nil {
			return nil, err
		}
		switch y := v.(type) {
		case scalarVal:
			return -y, nil
		case vector:
			out := make(vector, len(y))
			for i, s := range y {
				out[i] = sample{labels: s.labels.dropName(), v: -s.v}
			}
			return out, nil
		}
	case *vectorSel:
		series, err := ev.load(x, ev.start-ev.e.lookback(), ev.end)
		if err != nil {
			return nil, err
		}
		ts := t - x.offset.Milliseconds()
		out := make(vector, 0, len(series))
		for _, s := range series {
			pts := window(s.Points, ts-ev.e.lookback(), ts)
			if len(pts) > 0 {
				out = append(out, sample{labels: s.Labels, v: pts[len(pts)-1].V})
			}
		}
		return out, nil
	case *matrixSel:
		series, err := ev.load(x.vs, ev.start-x.rng.Milliseconds(), ev.end)
		if err != nil {
			return nil, err
		}
		ts := t - x.vs.offset.Milliseconds()
		out := make(matrixVal, 0, len(series))
		for _, s := range series {
			pts := window(s.Points, ts-x.rng.Milliseconds(), ts)
			if len(pts) > 0 {
				out = append(out, Series{Labels: s.Labels, Points: pts})
			}
		}
		return out, nil
	case *call:
		return ev.evalCall(x, t)
	case *aggregate:
		return ev.evalAggregate(x, t)
	case *binary:
		return ev.evalBinary(x, t)
	}
	return nil, ErrBadQuery{fmt.Errorf("unsupported expression")}
}

func (ev *evaluator) evalVector(n Node, t int64) (vector, error) {
	v, err := ev.eval(n, t)
	if err != nil {
		return nil, err
	}
	vec, ok := v.(vector)
	if !ok {
		return nil, ErrBadQuery{fmt.Errorf("expected instant vector")}
	}
	return vec, nil
}

func (ev *evaluator) evalScalar(n Node, t int64) (float64, error) {
	v, err := ev.eval(n, t)
	if err != nil {
		return 0, err
	}
	s, ok := v.(scalarVal)
	if !ok {
		return 0, ErrBadQuery{fmt.Errorf("expected scalar")}
	}
	return float64(s), nil
}

// ---- aggregations ----

func (ev *evaluator) evalAggregate(a *aggregate, t int64) (value, error) {
	vec, err := ev.evalVector(a.expr, t)
	if err != nil {
		return nil, err
	}
	var param float64
	if a.param != nil {
		if param, err = ev.evalScalar(a.param, t); err != nil {
			return nil, err
		}
	}
	type group struct {
		labels Labels
		vals   []sample
	}
	groups := map[string]*group{}
	var order []string
	for _, s := range vec {
		var gl Labels
		if a.without {
			gl = s.labels.without(append(a.grouping, NameLabel)...)
		} else {
			gl = s.labels.only(a.grouping...)
		}
		k := gl.Key()
		g := groups[k]
		if g == nil {
			g = &group{labels: gl}
			groups[k] = g
			order = append(order, k)
		}
		g.vals = append(g.vals, s)
	}
	var out vector
	for _, k := range order {
		g := groups[k]
		switch a.op {
		case "topk", "bottomk":
			vals := append([]sample(nil), g.vals...)
			sort.SliceStable(vals, func(i, j int) bool {
				if a.op == "topk" {
					return vals[i].v > vals[j].v
				}
				return vals[i].v < vals[j].v
			})
			n := int(param)
			if n > len(vals) {
				n = len(vals)
			}
			out = append(out, vals[:max(n, 0)]...)
			continue
		}
		xs := make([]float64, len(g.vals))
		for i, s := range g.vals {
			xs[i] = s.v
		}
		out = append(out, sample{labels: g.labels, v: aggregateValues(a.op, xs, param)})
	}
	return out, nil
}

func aggregateValues(op string, xs []float64, param float64) float64 {
	switch op {
	case "count":
		return float64(len(xs))
	case "group":
		return 1
	case "quantile":
		return quantile(param, xs)
	}
	sum, mn, mx := 0.0, math.Inf(1), math.Inf(-1)
	for _, x := range xs {
		sum += x
		mn = math.Min(mn, x)
		mx = math.Max(mx, x)
	}
	switch op {
	case "sum":
		return sum
	case "avg":
		return sum / float64(len(xs))
	case "min":
		return mn
	case "max":
		return mx
	}
	mean := sum / float64(len(xs))
	var ss float64
	for _, x := range xs {
		ss += (x - mean) * (x - mean)
	}
	if op == "stdvar" {
		return ss / float64(len(xs))
	}
	return math.Sqrt(ss / float64(len(xs)))
}

func quantile(q float64, xs []float64) float64 {
	if len(xs) == 0 || math.IsNaN(q) {
		return math.NaN()
	}
	if q < 0 {
		return math.Inf(-1)
	}
	if q > 1 {
		return math.Inf(1)
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	rank := q * float64(len(s)-1)
	lo := math.Floor(rank)
	hi := math.Ceil(rank)
	w := rank - lo
	return s[int(lo)]*(1-w) + s[int(hi)]*w
}

// ---- binary operators ----

func isComparison(op string) bool {
	switch op {
	case "==", "!=", ">", "<", ">=", "<=":
		return true
	}
	return false
}

func binop(op string, a, b float64) (float64, bool) {
	switch op {
	case "+":
		return a + b, true
	case "-":
		return a - b, true
	case "*":
		return a * b, true
	case "/":
		return a / b, true
	case "%":
		return math.Mod(a, b), true
	case "^":
		return math.Pow(a, b), true
	case "atan2":
		return math.Atan2(a, b), true
	case "==":
		return a, a == b
	case "!=":
		return a, a != b
	case ">":
		return a, a > b
	case "<":
		return a, a < b
	case ">=":
		return a, a >= b
	case "<=":
		return a, a <= b
	}
	return 0, false
}

func (ev *evaluator) evalBinary(b *binary, t int64) (value, error) {
	lv, err := ev.eval(b.lhs, t)
	if err != nil {
		return nil, err
	}
	rv, err := ev.eval(b.rhs, t)
	if err != nil {
		return nil, err
	}
	switch b.op {
	case "and", "or", "unless":
		l, ok1 := lv.(vector)
		r, ok2 := rv.(vector)
		if !ok1 || !ok2 {
			return nil, ErrBadQuery{fmt.Errorf("set operator %q not allowed in binary scalar expression", b.op)}
		}
		return ev.setOp(b, l, r), nil
	}
	ls, lIsScalar := lv.(scalarVal)
	rs, rIsScalar := rv.(scalarVal)
	switch {
	case lIsScalar && rIsScalar:
		v, keep := binop(b.op, float64(ls), float64(rs))
		if isComparison(b.op) {
			if !b.returnBool {
				return nil, ErrBadQuery{fmt.Errorf("comparisons between scalars must use BOOL modifier")}
			}
			v = boolf(keep)
		}
		return scalarVal(v), nil
	case lIsScalar || rIsScalar:
		var vec vector
		if lIsScalar {
			vec = rv.(vector)
		} else {
			vec = lv.(vector)
		}
		out := make(vector, 0, len(vec))
		for _, s := range vec {
			a, c := s.v, float64(rs)
			if lIsScalar {
				a, c = float64(ls), s.v
			}
			v, keep := binop(b.op, a, c)
			lbls := s.labels
			if !isComparison(b.op) || b.returnBool {
				lbls = lbls.dropName()
			}
			if isComparison(b.op) {
				if b.returnBool {
					v = boolf(keep)
				} else if !keep {
					continue
				} else {
					v = s.v
				}
			}
			out = append(out, sample{labels: lbls, v: v})
		}
		return out, nil
	}
	l, r := lv.(vector), rv.(vector)
	sig := func(ls Labels) string {
		if b.hasMatch && b.on {
			return ls.only(b.matching...).Key()
		}
		return ls.without(append(b.matching, NameLabel)...).Key()
	}
	rightBySig := map[string]sample{}
	for _, s := range r {
		k := sig(s.labels)
		if _, dup := rightBySig[k]; dup {
			return nil, fmt.Errorf("found duplicate series for the match group on the right hand-side of the operation; many-to-many matching not allowed")
		}
		rightBySig[k] = s
	}
	seen := map[string]bool{}
	var out vector
	for _, s := range l {
		k := sig(s.labels)
		rs, ok := rightBySig[k]
		if !ok {
			continue
		}
		if seen[k] {
			return nil, fmt.Errorf("multiple matches for labels: many-to-one matching must be explicit (group_left/group_right)")
		}
		seen[k] = true
		v, keep := binop(b.op, s.v, rs.v)
		lbls := s.labels.dropName()
		if b.hasMatch && b.on {
			lbls = s.labels.only(b.matching...)
		}
		if isComparison(b.op) {
			if b.returnBool {
				v = boolf(keep)
			} else if !keep {
				continue
			} else {
				lbls = s.labels
			}
		}
		out = append(out, sample{labels: lbls, v: v})
	}
	return out, nil
}

func (ev *evaluator) setOp(b *binary, l, r vector) vector {
	sig := func(ls Labels) string {
		if b.hasMatch && b.on {
			return ls.only(b.matching...).Key()
		}
		return ls.without(append(b.matching, NameLabel)...).Key()
	}
	rsigs := map[string]bool{}
	for _, s := range r {
		rsigs[sig(s.labels)] = true
	}
	var out vector
	switch b.op {
	case "and":
		for _, s := range l {
			if rsigs[sig(s.labels)] {
				out = append(out, s)
			}
		}
	case "unless":
		for _, s := range l {
			if !rsigs[sig(s.labels)] {
				out = append(out, s)
			}
		}
	default: // or
		lsigs := map[string]bool{}
		for _, s := range l {
			lsigs[sig(s.labels)] = true
			out = append(out, s)
		}
		for _, s := range r {
			if !lsigs[sig(s.labels)] {
				out = append(out, s)
			}
		}
	}
	return out
}

func boolf(b bool) float64 {
	if b {
		return 1
	}
	return 0
}
