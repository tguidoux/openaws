// Package promql implements the subset of PromQL needed to read OpenCloudWatch
// metrics from Grafana and other Prometheus clients:
//
//   - selectors with =, !=, =~, !~ matchers, range selectors and offset;
//   - arithmetic (+ - * / % ^), comparison (== != > < >= <=, with bool) and
//     set (and, or, unless) operators with on()/ignoring() one-to-one matching;
//   - aggregations sum, avg, min, max, count, group, stddev, stdvar, topk,
//     bottomk, quantile with by()/without();
//   - functions rate, irate, increase, delta, idelta, resets, changes,
//     *_over_time, abs, ceil, floor, round, sqrt, exp, ln, log2, log10,
//     clamp, clamp_min, clamp_max, sgn, time, timestamp, vector, scalar,
//     sort, sort_desc, absent.
//
// Every OpenCloudWatch metric is exposed with __name__ = the metric name
// (invalid characters replaced by "_"), cloudwatch_namespace = the namespace,
// and one label per dimension.
package promql

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// ---- AST ----

// Node is a parsed expression.
type Node interface{ node() }

type numberLit struct{ v float64 }

type stringLit struct{ s string }

// MatchType is a label matcher operator.
type MatchType int

// Matcher operators.
const (
	MatchEqual MatchType = iota
	MatchNotEqual
	MatchRegexp
	MatchNotRegexp
)

type vectorSel struct {
	matchers []*Matcher
	offset   time.Duration
}

type matrixSel struct {
	vs  *vectorSel
	rng time.Duration
}

type call struct {
	fn   string
	args []Node
}

type aggregate struct {
	op       string
	param    Node
	grouping []string
	without  bool
	expr     Node
}

type binary struct {
	op         string
	lhs, rhs   Node
	returnBool bool
	on         bool
	matching   []string
	hasMatch   bool
}

type unary struct{ expr Node }

func (numberLit) node()  {}
func (stringLit) node()  {}
func (*vectorSel) node() {}
func (*matrixSel) node() {}
func (*call) node()      {}
func (*aggregate) node() {}
func (*binary) node()    {}
func (*unary) node()     {}

// ---- lexer ----

type tokKind int

const (
	tEOF tokKind = iota
	tIdent
	tNumber
	tString
	tDuration
	tOp
)

type token struct {
	kind tokKind
	s    string
}

func isIdentStart(r rune) bool { return r == '_' || r == ':' || unicode.IsLetter(r) }
func isIdentChar(r rune) bool  { return isIdentStart(r) || unicode.IsDigit(r) }

func lex(input string) ([]token, error) {
	var out []token
	rs := []rune(input)
	for i := 0; i < len(rs); {
		r := rs[i]
		switch {
		case unicode.IsSpace(r):
			i++
		case r == '#':
			for i < len(rs) && rs[i] != '\n' {
				i++
			}
		case r == '"' || r == '\'' || r == '`':
			j := i + 1
			for j < len(rs) && rs[j] != r {
				if rs[j] == '\\' && r != '`' {
					j++
				}
				j++
			}
			if j >= len(rs) {
				return nil, fmt.Errorf("unterminated string")
			}
			raw := string(rs[i : j+1])
			var s string
			var err error
			switch r {
			case '`':
				s = raw[1 : len(raw)-1]
			case '\'':
				s, err = strconv.Unquote(`"` + strings.ReplaceAll(raw[1:len(raw)-1], `"`, `\"`) + `"`)
			default:
				s, err = strconv.Unquote(raw)
			}
			if err != nil {
				return nil, fmt.Errorf("invalid string %s", raw)
			}
			out = append(out, token{tString, s})
			i = j + 1
		case unicode.IsDigit(r) || (r == '.' && i+1 < len(rs) && unicode.IsDigit(rs[i+1])):
			j := i
			for j < len(rs) && (unicode.IsDigit(rs[j]) || unicode.IsLetter(rs[j]) || rs[j] == '.' ||
				((rs[j] == '+' || rs[j] == '-') && j > i && (rs[j-1] == 'e' || rs[j-1] == 'E') && !strings.ContainsAny(string(rs[i:j]), "smhdwy"))) {
				j++
			}
			s := string(rs[i:j])
			if _, err := strconv.ParseFloat(s, 64); err == nil {
				out = append(out, token{tNumber, s})
			} else if _, err := parseDuration(s); err == nil {
				out = append(out, token{tDuration, s})
			} else {
				return nil, fmt.Errorf("invalid number or duration %q", s)
			}
			i = j
		case isIdentStart(r):
			j := i
			for j < len(rs) && isIdentChar(rs[j]) {
				j++
			}
			out = append(out, token{tIdent, string(rs[i:j])})
			i = j
		default:
			two := ""
			if i+1 < len(rs) {
				two = string(rs[i : i+2])
			}
			switch two {
			case "==", "!=", "<=", ">=", "=~", "!~":
				out = append(out, token{tOp, two})
				i += 2
				continue
			}
			if strings.ContainsRune("+-*/%^<>=(){}[],", r) {
				out = append(out, token{tOp, string(r)})
				i++
				continue
			}
			return nil, fmt.Errorf("unexpected character %q", r)
		}
	}
	return append(out, token{kind: tEOF}), nil
}

// parseDuration parses Prometheus durations: 1y2w3d4h5m6s7ms.
func parseDuration(s string) (time.Duration, error) {
	if s == "" {
		return 0, fmt.Errorf("empty duration")
	}
	units := map[string]time.Duration{"ms": time.Millisecond, "s": time.Second, "m": time.Minute, "h": time.Hour,
		"d": 24 * time.Hour, "w": 7 * 24 * time.Hour, "y": 365 * 24 * time.Hour}
	var total time.Duration
	for len(s) > 0 {
		j := 0
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		if j == 0 {
			return 0, fmt.Errorf("invalid duration")
		}
		n, _ := strconv.ParseInt(s[:j], 10, 64)
		s = s[j:]
		k := 0
		for k < len(s) && unicode.IsLetter(rune(s[k])) {
			k++
		}
		u, ok := units[s[:k]]
		if !ok {
			return 0, fmt.Errorf("invalid duration unit %q", s[:k])
		}
		total += time.Duration(n) * u
		s = s[k:]
	}
	return total, nil
}

// ParseDuration parses a Prometheus duration or a number of seconds.
func ParseDuration(s string) (time.Duration, error) {
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return time.Duration(f * float64(time.Second)), nil
	}
	return parseDuration(s)
}

// ---- parser ----

type parser struct {
	toks  []token
	pos   int
	depth int
}

// maxDepth bounds expression nesting (protects the stack from hostile queries).
const maxDepth = 256

// maxQueryLength bounds the size of a query.
const maxQueryLength = 64 << 10

// Parse parses a PromQL expression.
func Parse(input string) (Node, error) {
	if len(input) > maxQueryLength {
		return nil, fmt.Errorf("query is longer than %d bytes", maxQueryLength)
	}
	toks, err := lex(input)
	if err != nil {
		return nil, err
	}
	p := &parser{toks: toks}
	n, err := p.parseBinary(0)
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tEOF {
		return nil, fmt.Errorf("unexpected %q", p.peek().s)
	}
	return n, nil
}

func (p *parser) peek() token { return p.toks[p.pos] }
func (p *parser) next() token { t := p.toks[p.pos]; p.pos++; return t }

func (p *parser) expectOp(s string) error {
	if t := p.next(); t.kind != tOp || t.s != s {
		return fmt.Errorf("expected %q, got %q", s, t.s)
	}
	return nil
}

var precedence = map[string]int{
	"or": 1, "and": 2, "unless": 2,
	"==": 3, "!=": 3, "<": 3, ">": 3, "<=": 3, ">=": 3,
	"+": 4, "-": 4, "*": 5, "/": 5, "%": 5, "atan2": 5, "^": 6,
}

func (p *parser) binaryOp() (string, bool) {
	t := p.peek()
	if t.kind == tOp || t.kind == tIdent {
		if _, ok := precedence[t.s]; ok {
			return t.s, true
		}
	}
	return "", false
}

func (p *parser) parseBinary(minPrec int) (Node, error) {
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > maxDepth {
		return nil, fmt.Errorf("expression nested too deeply (max %d)", maxDepth)
	}
	lhs, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for {
		op, ok := p.binaryOp()
		if !ok || precedence[op] <= minPrec-1 || precedence[op] < minPrec {
			return lhs, nil
		}
		p.next()
		b := &binary{op: op}
		if t := p.peek(); t.kind == tIdent && t.s == "bool" {
			p.next()
			b.returnBool = true
		}
		if t := p.peek(); t.kind == tIdent && (t.s == "on" || t.s == "ignoring") {
			p.next()
			b.on, b.hasMatch = t.s == "on", true
			if b.matching, err = p.parseLabelList(); err != nil {
				return nil, err
			}
		}
		if t := p.peek(); t.kind == tIdent && (t.s == "group_left" || t.s == "group_right") {
			return nil, fmt.Errorf("%s is not supported", t.s)
		}
		next := precedence[op] + 1
		if op == "^" {
			next = precedence[op] // right associative
		}
		rhs, err := p.parseBinary(next)
		if err != nil {
			return nil, err
		}
		b.lhs, b.rhs = lhs, rhs
		lhs = b
	}
}

func (p *parser) parseUnary() (Node, error) {
	if t := p.peek(); t.kind == tOp && (t.s == "-" || t.s == "+") {
		p.next()
		n, err := p.parseBinary(precedence["^"])
		if err != nil {
			return nil, err
		}
		if t.s == "-" {
			if num, ok := n.(numberLit); ok {
				return numberLit{-num.v}, nil
			}
			return &unary{expr: n}, nil
		}
		return n, nil
	}
	return p.parsePostfix()
}

func (p *parser) parsePostfix() (Node, error) {
	n, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	for {
		t := p.peek()
		switch {
		case t.kind == tOp && t.s == "[":
			vs, ok := n.(*vectorSel)
			if !ok {
				return nil, fmt.Errorf("ranges are only allowed on vector selectors (subqueries are not supported)")
			}
			p.next()
			d := p.next()
			if d.kind != tDuration && d.kind != tNumber {
				return nil, fmt.Errorf("expected a duration in range selector")
			}
			rng, err := ParseDuration(d.s)
			if err != nil {
				return nil, err
			}
			if pt := p.peek(); pt.kind == tOp && pt.s == ":" {
				return nil, fmt.Errorf("subqueries are not supported")
			}
			if err := p.expectOp("]"); err != nil {
				return nil, err
			}
			n = &matrixSel{vs: vs, rng: rng}
		case t.kind == tIdent && t.s == "offset":
			p.next()
			neg := false
			if pt := p.peek(); pt.kind == tOp && pt.s == "-" {
				p.next()
				neg = true
			}
			d := p.next()
			off, err := ParseDuration(d.s)
			if err != nil {
				return nil, fmt.Errorf("invalid offset: %w", err)
			}
			if neg {
				off = -off
			}
			switch x := n.(type) {
			case *vectorSel:
				x.offset = off
			case *matrixSel:
				x.vs.offset = off
			default:
				return nil, fmt.Errorf("offset is only allowed on selectors")
			}
		default:
			return n, nil
		}
	}
}

var aggregations = map[string]bool{"sum": true, "avg": true, "min": true, "max": true, "count": true, "group": true,
	"stddev": true, "stdvar": true, "topk": true, "bottomk": true, "quantile": true}

func (p *parser) parsePrimary() (Node, error) {
	t := p.next()
	switch t.kind {
	case tNumber:
		v, _ := strconv.ParseFloat(t.s, 64)
		return numberLit{v}, nil
	case tDuration:
		d, _ := parseDuration(t.s)
		return numberLit{d.Seconds()}, nil
	case tString:
		return stringLit{t.s}, nil
	case tOp:
		switch t.s {
		case "(":
			n, err := p.parseBinary(0)
			if err != nil {
				return nil, err
			}
			return n, p.expectOp(")")
		case "{":
			ms, err := p.parseMatchers()
			if err != nil {
				return nil, err
			}
			if !hasNonEmptyMatcher(ms) {
				return nil, fmt.Errorf("vector selector must contain at least one non-empty matcher")
			}
			return &vectorSel{matchers: ms}, nil
		}
	case tIdent:
		if aggregations[t.s] {
			return p.parseAggregate(t.s)
		}
		if nt := p.peek(); nt.kind == tOp && nt.s == "(" {
			return p.parseCall(t.s)
		}
		switch t.s {
		case "inf", "Inf", "+Inf":
			return numberLit{inf}, nil
		case "nan", "NaN":
			return numberLit{nan}, nil
		}
		vs := &vectorSel{matchers: []*Matcher{mustMatcher(MatchEqual, NameLabel, t.s)}}
		if nt := p.peek(); nt.kind == tOp && nt.s == "{" {
			p.next()
			ms, err := p.parseMatchers()
			if err != nil {
				return nil, err
			}
			vs.matchers = append(vs.matchers, ms...)
		}
		return vs, nil
	}
	return nil, fmt.Errorf("unexpected %q", t.s)
}

func hasNonEmptyMatcher(ms []*Matcher) bool {
	for _, m := range ms {
		if !m.Matches("") {
			return true
		}
	}
	return false
}

func (p *parser) parseMatchers() ([]*Matcher, error) {
	var out []*Matcher
	for {
		t := p.next()
		if t.kind == tOp && t.s == "}" {
			return out, nil
		}
		if t.kind != tIdent && t.kind != tString {
			return nil, fmt.Errorf("expected label name, got %q", t.s)
		}
		op := p.next()
		var mt MatchType
		switch op.s {
		case "=":
			mt = MatchEqual
		case "!=":
			mt = MatchNotEqual
		case "=~":
			mt = MatchRegexp
		case "!~":
			mt = MatchNotRegexp
		default:
			return nil, fmt.Errorf("expected matcher operator, got %q", op.s)
		}
		v := p.next()
		if v.kind != tString {
			return nil, fmt.Errorf("expected string label value, got %q", v.s)
		}
		m, err := NewMatcher(mt, t.s, v.s)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
		if nt := p.peek(); nt.kind == tOp && nt.s == "," {
			p.next()
		}
	}
}

func (p *parser) parseLabelList() ([]string, error) {
	if err := p.expectOp("("); err != nil {
		return nil, err
	}
	var out []string
	for {
		t := p.next()
		if t.kind == tOp && t.s == ")" {
			return out, nil
		}
		if t.kind != tIdent {
			return nil, fmt.Errorf("expected label name, got %q", t.s)
		}
		out = append(out, t.s)
		if nt := p.peek(); nt.kind == tOp && nt.s == "," {
			p.next()
		}
	}
}

func (p *parser) parseArgs() ([]Node, error) {
	if err := p.expectOp("("); err != nil {
		return nil, err
	}
	var args []Node
	if t := p.peek(); t.kind == tOp && t.s == ")" {
		p.next()
		return args, nil
	}
	for {
		a, err := p.parseBinary(0)
		if err != nil {
			return nil, err
		}
		args = append(args, a)
		t := p.next()
		if t.kind == tOp && t.s == ")" {
			return args, nil
		}
		if t.kind != tOp || t.s != "," {
			return nil, fmt.Errorf("expected , or ) in argument list, got %q", t.s)
		}
	}
}

func (p *parser) parseCall(fn string) (Node, error) {
	if _, ok := functions[fn]; !ok {
		return nil, fmt.Errorf("unknown or unsupported function %q", fn)
	}
	args, err := p.parseArgs()
	if err != nil {
		return nil, err
	}
	return &call{fn: fn, args: args}, nil
}

func (p *parser) parseAggregate(op string) (Node, error) {
	a := &aggregate{op: op}
	parseGrouping := func() error {
		t := p.peek()
		if t.kind == tIdent && (t.s == "by" || t.s == "without") {
			p.next()
			a.without = t.s == "without"
			var err error
			a.grouping, err = p.parseLabelList()
			return err
		}
		return nil
	}
	if err := parseGrouping(); err != nil {
		return nil, err
	}
	args, err := p.parseArgs()
	if err != nil {
		return nil, err
	}
	if a.grouping == nil && !a.without {
		if err := parseGrouping(); err != nil {
			return nil, err
		}
	}
	switch op {
	case "topk", "bottomk", "quantile":
		if len(args) != 2 {
			return nil, fmt.Errorf("%s takes 2 arguments", op)
		}
		a.param, a.expr = args[0], args[1]
	default:
		if len(args) != 1 {
			return nil, fmt.Errorf("%s takes 1 argument", op)
		}
		a.expr = args[0]
	}
	return a, nil
}
