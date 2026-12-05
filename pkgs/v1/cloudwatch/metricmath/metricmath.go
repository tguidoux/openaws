// Package metricmath evaluates a subset of CloudWatch metric math
// expressions used by GetMetricData: arithmetic (+ - * / ^), references to other query IDs, scalars, METRICS() /
// METRICS("prefix"), and the functions ABS, CEIL, FLOOR, SQRT, LOG, LOG10,
// EXP, RATE, DIFF, DIFF_TIME, FILL, PERIOD, SUM, AVG, MIN, MAX, STDDEV.
package metricmath

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// Series is a time series aligned on timestamps (unix seconds).
type Series struct {
	ID     string
	Label  string
	Times  []int64
	Values []float64
}

// Value is the result of an expression: a scalar, one series or an array of series.
type Value struct {
	Scalar  *float64
	Series  []Series
	IsArray bool
}

// Env resolves identifiers.
type Env struct {
	// Lookup returns the series of a query ID (in evaluation order).
	Lookup func(id string) (Series, bool)
	// LookupArray, when set, is tried before Lookup and returns the array
	// of series of a query ID that yields several (a Metrics Insights
	// query with GROUP BY). ok=false falls back to Lookup.
	LookupArray func(id string) (series []Series, ok bool, err error)
	// IDs lists the available metric (non-expression) query IDs, for METRICS().
	IDs []string
	// Period is the query period in seconds (PERIOD()).
	Period int64
}

// Eval evaluates an expression and returns one or more series.
func Eval(expr string, env Env) ([]Series, error) {
	toks, err := tokenize(expr)
	if err != nil {
		return nil, err
	}
	p := &parser{toks: toks}
	n, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if p.pos != len(p.toks) {
		return nil, fmt.Errorf("unexpected %q", p.toks[p.pos].s)
	}
	v, err := n.eval(env)
	if err != nil {
		return nil, err
	}
	if v.Scalar != nil {
		return nil, fmt.Errorf("expression evaluates to a scalar, a time series is required")
	}
	return v.Series, nil
}

// ---- tokenizer ----

type tok struct {
	kind byte // 'n' number, 'i' ident, 's' string, or the operator char
	s    string
}

func tokenize(s string) ([]tok, error) {
	var out []tok
	for i := 0; i < len(s); {
		c := rune(s[i])
		switch {
		case unicode.IsSpace(c):
			i++
		case strings.ContainsRune("+-*/^(),", c):
			out = append(out, tok{kind: byte(c), s: string(c)})
			i++
		case c == '"' || c == '\'':
			j := strings.IndexRune(s[i+1:], c)
			if j < 0 {
				return nil, fmt.Errorf("unterminated string")
			}
			out = append(out, tok{kind: 's', s: s[i+1 : i+1+j]})
			i += j + 2
		case unicode.IsDigit(c) || c == '.':
			j := i
			for j < len(s) && (unicode.IsDigit(rune(s[j])) || s[j] == '.' || s[j] == 'e' || s[j] == 'E') {
				j++
			}
			out = append(out, tok{kind: 'n', s: s[i:j]})
			i = j
		case unicode.IsLetter(c) || c == '_':
			j := i
			for j < len(s) && (unicode.IsLetter(rune(s[j])) || unicode.IsDigit(rune(s[j])) || s[j] == '_') {
				j++
			}
			out = append(out, tok{kind: 'i', s: s[i:j]})
			i = j
		default:
			return nil, fmt.Errorf("unexpected character %q", c)
		}
	}
	return out, nil
}

// ---- parser ----

type node interface {
	eval(env Env) (Value, error)
}

type parser struct {
	toks []tok
	pos  int
}

func (p *parser) peek() *tok {
	if p.pos < len(p.toks) {
		return &p.toks[p.pos]
	}
	return nil
}

func (p *parser) parseExpr() (node, error) {
	left, err := p.parseTerm()
	if err != nil {
		return nil, err
	}
	for t := p.peek(); t != nil && (t.kind == '+' || t.kind == '-'); t = p.peek() {
		p.pos++
		right, err := p.parseTerm()
		if err != nil {
			return nil, err
		}
		left = binop{op: t.kind, l: left, r: right}
	}
	return left, nil
}

func (p *parser) parseTerm() (node, error) {
	left, err := p.parsePow()
	if err != nil {
		return nil, err
	}
	for t := p.peek(); t != nil && (t.kind == '*' || t.kind == '/'); t = p.peek() {
		p.pos++
		right, err := p.parsePow()
		if err != nil {
			return nil, err
		}
		left = binop{op: t.kind, l: left, r: right}
	}
	return left, nil
}

func (p *parser) parsePow() (node, error) {
	base, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	if t := p.peek(); t != nil && t.kind == '^' {
		p.pos++
		exp, err := p.parsePow()
		if err != nil {
			return nil, err
		}
		return binop{op: '^', l: base, r: exp}, nil
	}
	return base, nil
}

func (p *parser) parseUnary() (node, error) {
	if t := p.peek(); t != nil && t.kind == '-' {
		p.pos++
		n, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		zero := 0.0
		return binop{op: '-', l: scalar{v: zero}, r: n}, nil
	}
	return p.parsePrimary()
}

func (p *parser) parsePrimary() (node, error) {
	t := p.peek()
	if t == nil {
		return nil, fmt.Errorf("unexpected end of expression")
	}
	p.pos++
	switch t.kind {
	case 'n':
		v, err := strconv.ParseFloat(t.s, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid number %q", t.s)
		}
		return scalar{v: v}, nil
	case 's':
		return str{s: t.s}, nil
	case '(':
		n, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if nt := p.peek(); nt == nil || nt.kind != ')' {
			return nil, fmt.Errorf("missing )")
		}
		p.pos++
		return n, nil
	case 'i':
		if nt := p.peek(); nt != nil && nt.kind == '(' {
			p.pos++
			var args []node
			if at := p.peek(); at != nil && at.kind == ')' {
				p.pos++
				return call{name: strings.ToUpper(t.s), args: args}, nil
			}
			for {
				a, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				args = append(args, a)
				nt := p.peek()
				if nt == nil {
					return nil, fmt.Errorf("missing )")
				}
				p.pos++
				if nt.kind == ')' {
					break
				}
				if nt.kind != ',' {
					return nil, fmt.Errorf("unexpected %q", nt.s)
				}
			}
			return call{name: strings.ToUpper(t.s), args: args}, nil
		}
		return ref{id: t.s}, nil
	}
	return nil, fmt.Errorf("unexpected %q", t.s)
}

// ---- nodes ----

type scalar struct{ v float64 }

func (s scalar) eval(Env) (Value, error) { v := s.v; return Value{Scalar: &v}, nil }

type str struct{ s string }

func (s str) eval(Env) (Value, error) { return Value{}, fmt.Errorf("unexpected string %q", s.s) }

type ref struct{ id string }

func (r ref) eval(env Env) (Value, error) {
	if env.LookupArray != nil {
		arr, ok, err := env.LookupArray(r.id)
		if err != nil {
			return Value{}, err
		}
		if ok {
			return Value{Series: arr, IsArray: true}, nil
		}
	}
	s, ok := env.Lookup(r.id)
	if !ok {
		return Value{}, fmt.Errorf("unknown metric or expression id %q", r.id)
	}
	return Value{Series: []Series{s}}, nil
}

type binop struct {
	op   byte
	l, r node
}

func apply(op byte, a, b float64) float64 {
	switch op {
	case '+':
		return a + b
	case '-':
		return a - b
	case '*':
		return a * b
	case '/':
		return a / b
	default:
		return math.Pow(a, b)
	}
}

func (b binop) eval(env Env) (Value, error) {
	l, err := b.l.eval(env)
	if err != nil {
		return Value{}, err
	}
	r, err := b.r.eval(env)
	if err != nil {
		return Value{}, err
	}
	switch {
	case l.Scalar != nil && r.Scalar != nil:
		v := apply(b.op, *l.Scalar, *r.Scalar)
		return Value{Scalar: &v}, nil
	case l.Scalar != nil:
		return mapSeries(r, func(x float64) float64 { return apply(b.op, *l.Scalar, x) }), nil
	case r.Scalar != nil:
		return mapSeries(l, func(x float64) float64 { return apply(b.op, x, *r.Scalar) }), nil
	}
	if len(l.Series) == 1 && len(r.Series) == 1 {
		return Value{Series: []Series{join(l.Series[0], r.Series[0], b.op)}}, nil
	}
	if len(r.Series) == 1 {
		out := Value{IsArray: true}
		for _, s := range l.Series {
			out.Series = append(out.Series, join(s, r.Series[0], b.op))
		}
		return out, nil
	}
	if len(l.Series) == 1 {
		out := Value{IsArray: true}
		for _, s := range r.Series {
			out.Series = append(out.Series, join(l.Series[0], s, b.op))
		}
		return out, nil
	}
	return Value{}, fmt.Errorf("cannot combine two arrays of time series")
}

func mapSeries(v Value, f func(float64) float64) Value {
	out := Value{IsArray: v.IsArray}
	for _, s := range v.Series {
		n := Series{ID: s.ID, Label: s.Label, Times: s.Times, Values: make([]float64, len(s.Values))}
		for i, x := range s.Values {
			n.Values[i] = f(x)
		}
		out.Series = append(out.Series, n)
	}
	return out
}

// join combines two series on their common timestamps.
func join(a, b Series, op byte) Series {
	bv := make(map[int64]float64, len(b.Times))
	for i, t := range b.Times {
		bv[t] = b.Values[i]
	}
	out := Series{ID: a.ID, Label: a.Label}
	for i, t := range a.Times {
		if y, ok := bv[t]; ok {
			out.Times = append(out.Times, t)
			out.Values = append(out.Values, apply(op, a.Values[i], y))
		}
	}
	return out
}

type call struct {
	name string
	args []node
}

func (c call) eval(env Env) (Value, error) {
	switch c.name {
	case "METRICS":
		prefix := ""
		if len(c.args) == 1 {
			s, ok := c.args[0].(str)
			if !ok {
				return Value{}, fmt.Errorf("METRICS() takes a string argument")
			}
			prefix = s.s
		}
		out := Value{IsArray: true}
		for _, id := range env.IDs {
			if strings.HasPrefix(id, prefix) {
				if s, ok := env.Lookup(id); ok {
					out.Series = append(out.Series, s)
				}
			}
		}
		return out, nil
	case "PERIOD":
		v := float64(env.Period)
		return Value{Scalar: &v}, nil
	}
	if len(c.args) == 0 {
		return Value{}, fmt.Errorf("%s() requires an argument", c.name)
	}
	arg, err := c.args[0].eval(env)
	if err != nil {
		return Value{}, err
	}
	if f, ok := unary[c.name]; ok {
		if arg.Scalar != nil {
			v := f(*arg.Scalar)
			return Value{Scalar: &v}, nil
		}
		return mapSeries(arg, f), nil
	}
	switch c.name {
	case "SUM", "AVG", "MIN", "MAX", "STDDEV":
		if arg.Scalar != nil {
			return arg, nil
		}
		return reduce(c.name, arg), nil
	case "RATE", "DIFF", "DIFF_TIME":
		out := Value{IsArray: arg.IsArray}
		for _, s := range arg.Series {
			out.Series = append(out.Series, deriv(c.name, s))
		}
		return out, nil
	case "FILL":
		if len(c.args) != 2 {
			return Value{}, fmt.Errorf("FILL() takes 2 arguments")
		}
		fv, err := c.args[1].eval(env)
		if err != nil {
			return Value{}, err
		}
		if fv.Scalar == nil {
			return Value{}, fmt.Errorf("FILL() second argument must be a number")
		}
		return fill(arg, *fv.Scalar, env.Period), nil
	}
	return Value{}, fmt.Errorf("unsupported function %s", c.name)
}

var unary = map[string]func(float64) float64{
	"ABS": math.Abs, "CEIL": math.Ceil, "FLOOR": math.Floor, "SQRT": math.Sqrt,
	"LOG": math.Log, "LOG10": math.Log10, "EXP": math.Exp,
}

// reduce combines an array of series into one, per timestamp.
func reduce(fn string, v Value) Value {
	byT := map[int64][]float64{}
	for _, s := range v.Series {
		for i, t := range s.Times {
			byT[t] = append(byT[t], s.Values[i])
		}
	}
	times := make([]int64, 0, len(byT))
	for t := range byT {
		times = append(times, t)
	}
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	out := Series{Times: times, Values: make([]float64, len(times))}
	for i, t := range times {
		out.Values[i] = reduceValues(fn, byT[t])
	}
	return Value{Series: []Series{out}}
}

func reduceValues(fn string, xs []float64) float64 {
	sum, mn, mx := 0.0, math.Inf(1), math.Inf(-1)
	for _, x := range xs {
		sum += x
		mn = math.Min(mn, x)
		mx = math.Max(mx, x)
	}
	switch fn {
	case "SUM":
		return sum
	case "AVG":
		return sum / float64(len(xs))
	case "MIN":
		return mn
	case "MAX":
		return mx
	}
	mean := sum / float64(len(xs))
	var ss float64
	for _, x := range xs {
		ss += (x - mean) * (x - mean)
	}
	return math.Sqrt(ss / float64(len(xs)))
}

func deriv(fn string, s Series) Series {
	out := Series{ID: s.ID, Label: s.Label}
	for i := 1; i < len(s.Times); i++ {
		dt := float64(s.Times[i] - s.Times[i-1])
		var v float64
		switch fn {
		case "RATE":
			v = (s.Values[i] - s.Values[i-1]) / dt
		case "DIFF":
			v = s.Values[i] - s.Values[i-1]
		default:
			v = dt
		}
		out.Times = append(out.Times, s.Times[i])
		out.Values = append(out.Values, v)
	}
	return out
}

func fill(v Value, with float64, period int64) Value {
	if period <= 0 {
		return v
	}
	out := Value{IsArray: v.IsArray}
	for _, s := range v.Series {
		if len(s.Times) == 0 {
			out.Series = append(out.Series, s)
			continue
		}
		have := make(map[int64]float64, len(s.Times))
		for i, t := range s.Times {
			have[t] = s.Values[i]
		}
		n := Series{ID: s.ID, Label: s.Label}
		for t := s.Times[0]; t <= s.Times[len(s.Times)-1]; t += period {
			x, ok := have[t]
			if !ok {
				x = with
			}
			n.Times = append(n.Times, t)
			n.Values = append(n.Values, x)
		}
		out.Series = append(out.Series, n)
	}
	return out
}
