// Package insights parses CloudWatch Metrics Insights queries:
//
//	SELECT FUNCTION(metricName)
//	FROM namespace | SCHEMA(namespace[, labelKey ...])
//	[ WHERE labelKey OPERATOR 'labelValue' [ AND ... ] ]
//	[ GROUP BY labelKey [ , ... ] ]
//	[ ORDER BY FUNCTION() [ DESC | ASC ] ]
//	[ LIMIT number ]
//
// FUNCTION is AVG, COUNT, MAX, MIN or SUM; OPERATOR is = or != (and LIKE /
// NOT LIKE with % wildcards, an openaws extension). Keywords are case
// insensitive; identifiers are case sensitive and may be double-quoted (with
// backslash escapes); label values are single-quoted. The engine evaluates
// the parsed Query (pkgs/v1/cloudwatch).
package insights

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// MaxLimit is the maximum number of time series a query returns.
const MaxLimit = 500

// Functions maps a Metrics Insights function to the CloudWatch statistic it
// computes per period.
var Functions = map[string]string{
	"AVG":   "Average",
	"COUNT": "SampleCount",
	"MAX":   "Maximum",
	"MIN":   "Minimum",
	"SUM":   "Sum",
}

// Condition is one WHERE condition.
type Condition struct {
	Key string
	// Op is "=", "!=", "LIKE" or "NOT LIKE".
	Op    string
	Value string
	// CurrentAccount is true for CURRENT_ACCOUNT_ID() (Value is then empty).
	CurrentAccount bool
}

// Query is a parsed Metrics Insights query.
type Query struct {
	Function   string // AVG, COUNT, MAX, MIN, SUM
	MetricName string
	Namespace  string
	// Schema is true for FROM SCHEMA(...): only metrics with exactly the
	// SchemaKeys dimensions match.
	Schema     bool
	SchemaKeys []string
	Where      []Condition
	GroupBy    []string
	// OrderBy is the ORDER BY function ("" when absent).
	OrderBy   string
	OrderDesc bool
	// Limit is the LIMIT (0 when absent).
	Limit int
}

// IsQuery reports whether a GetMetricData expression is a Metrics Insights
// query (it starts with SELECT).
func IsQuery(expr string) bool {
	s := strings.TrimSpace(expr)
	return len(s) >= 6 && strings.EqualFold(s[:6], "SELECT") && (len(s) == 6 || !isIdentChar(rune(s[6])))
}

// Parse parses a Metrics Insights query.
func Parse(src string) (*Query, error) {
	toks, err := tokenize(src)
	if err != nil {
		return nil, err
	}
	p := &parser{toks: toks}
	q, err := p.query()
	if err != nil {
		return nil, err
	}
	if !p.done() {
		return nil, fmt.Errorf("unexpected %q", p.peek().text)
	}
	return q, nil
}

// ---- tokenizer ----

type tokKind int

const (
	tEnd    tokKind = iota - 1
	tIdent          // bare identifier or keyword
	tQuoted         // "double quoted" identifier
	tString         // 'single quoted' value
	tNumber
	tPunct // ( ) , = !=
)

type token struct {
	kind tokKind
	text string
}

func isIdentChar(r rune) bool {
	return r == '_' || r == '.' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func tokenize(s string) ([]token, error) {
	var out []token
	rs := []rune(s)
	for i := 0; i < len(rs); {
		c := rs[i]
		switch {
		case unicode.IsSpace(c):
			i++
		case c == '(' || c == ')' || c == ',' || c == '=':
			out = append(out, token{tPunct, string(c)})
			i++
		case c == '!' && i+1 < len(rs) && rs[i+1] == '=':
			out = append(out, token{tPunct, "!="})
			i += 2
		case c == '"' || c == '\'':
			var b strings.Builder
			j := i + 1
			closed := false
			for j < len(rs) {
				if rs[j] == '\\' && j+1 < len(rs) {
					b.WriteRune(rs[j+1])
					j += 2
					continue
				}
				if rs[j] == c {
					closed = true
					break
				}
				b.WriteRune(rs[j])
				j++
			}
			if !closed {
				return nil, fmt.Errorf("unterminated quoted string at position %d", i+1)
			}
			kind := tQuoted
			if c == '\'' {
				kind = tString
			}
			out = append(out, token{kind, b.String()})
			i = j + 1
		case isIdentChar(c):
			j := i
			for j < len(rs) && isIdentChar(rs[j]) {
				j++
			}
			text := string(rs[i:j])
			kind := tIdent
			if _, err := strconv.Atoi(text); err == nil {
				kind = tNumber
			}
			out = append(out, token{kind, text})
			i = j
		default:
			return nil, fmt.Errorf("unexpected character %q at position %d", c, i+1)
		}
	}
	return out, nil
}

// ---- parser ----

type parser struct {
	toks []token
	pos  int
}

func (p *parser) done() bool { return p.pos >= len(p.toks) }

func (p *parser) peek() token {
	if p.done() {
		return token{kind: tEnd, text: "end of query"}
	}
	return p.toks[p.pos]
}

func (p *parser) isKeyword(kw string) bool {
	t := p.peek()
	return t.kind == tIdent && strings.EqualFold(t.text, kw)
}

func (p *parser) keyword(kw string) error {
	if !p.isKeyword(kw) {
		return fmt.Errorf("expected %s, found %q", kw, p.peek().text)
	}
	p.pos++
	return nil
}

func (p *parser) isPunct(s string) bool {
	t := p.peek()
	return t.kind == tPunct && t.text == s
}

func (p *parser) punct(s string) error {
	if !p.isPunct(s) {
		return fmt.Errorf("expected %q, found %q", s, p.peek().text)
	}
	p.pos++
	return nil
}

var reserved = map[string]bool{"SELECT": true, "FROM": true, "WHERE": true, "GROUP": true, "BY": true, "ORDER": true,
	"LIMIT": true, "AND": true, "ASC": true, "DESC": true, "SCHEMA": true, "LIKE": true, "NOT": true}

// ident reads a bare (non-reserved) or double-quoted identifier.
func (p *parser) ident(what string) (string, error) {
	t := p.peek()
	switch {
	case t.kind == tQuoted:
		p.pos++
		return t.text, nil
	case t.kind == tIdent && !reserved[strings.ToUpper(t.text)]:
		p.pos++
		return t.text, nil
	}
	return "", fmt.Errorf("expected %s, found %q", what, t.text)
}

func (p *parser) function() (string, error) {
	t := p.peek()
	fn := strings.ToUpper(t.text)
	if t.kind != tIdent || Functions[fn] == "" {
		return "", fmt.Errorf("expected one of AVG, COUNT, MAX, MIN, SUM, found %q", t.text)
	}
	p.pos++
	return fn, nil
}

func (p *parser) query() (*Query, error) {
	q := &Query{}
	var err error
	if err = p.keyword("SELECT"); err != nil {
		return nil, err
	}
	if q.Function, err = p.function(); err != nil {
		return nil, err
	}
	if err = p.punct("("); err != nil {
		return nil, err
	}
	if q.MetricName, err = p.ident("a metric name"); err != nil {
		return nil, err
	}
	if err = p.punct(")"); err != nil {
		return nil, err
	}
	if err = p.keyword("FROM"); err != nil {
		return nil, err
	}
	if err = p.from(q); err != nil {
		return nil, err
	}
	if p.isKeyword("WHERE") {
		p.pos++
		for {
			c, err := p.condition()
			if err != nil {
				return nil, err
			}
			q.Where = append(q.Where, c)
			if !p.isKeyword("AND") {
				break
			}
			p.pos++
		}
	}
	if p.isKeyword("GROUP") {
		p.pos++
		if err = p.keyword("BY"); err != nil {
			return nil, err
		}
		for {
			k, err := p.ident("a label key")
			if err != nil {
				return nil, err
			}
			q.GroupBy = append(q.GroupBy, k)
			if !p.isPunct(",") {
				break
			}
			p.pos++
		}
	}
	if p.isKeyword("ORDER") {
		if err = p.orderBy(q); err != nil {
			return nil, err
		}
	}
	if p.isKeyword("LIMIT") {
		p.pos++
		t := p.peek()
		n, err := strconv.Atoi(t.text)
		if t.kind != tNumber || err != nil {
			return nil, fmt.Errorf("expected a number after LIMIT, found %q", t.text)
		}
		if n < 1 || n > MaxLimit {
			return nil, fmt.Errorf("LIMIT must be between 1 and %d", MaxLimit)
		}
		p.pos++
		q.Limit = n
	}
	return q, nil
}

func (p *parser) from(q *Query) error {
	var err error
	if !p.isKeyword("SCHEMA") {
		q.Namespace, err = p.ident("a namespace")
		return err
	}
	p.pos++
	q.Schema = true
	if err = p.punct("("); err != nil {
		return err
	}
	if q.Namespace, err = p.ident("a namespace"); err != nil {
		return err
	}
	for p.isPunct(",") {
		p.pos++
		k, err := p.ident("a label key")
		if err != nil {
			return err
		}
		q.SchemaKeys = append(q.SchemaKeys, k)
	}
	return p.punct(")")
}

func (p *parser) orderBy(q *Query) error {
	p.pos++
	var err error
	if err = p.keyword("BY"); err != nil {
		return err
	}
	if q.OrderBy, err = p.function(); err != nil {
		return err
	}
	if err = p.punct("("); err != nil {
		return err
	}
	if err = p.punct(")"); err != nil {
		return err
	}
	switch {
	case p.isKeyword("DESC"):
		p.pos++
		q.OrderDesc = true
	case p.isKeyword("ASC"):
		p.pos++
	}
	return nil
}

func (p *parser) condition() (Condition, error) {
	key, err := p.ident("a label key")
	if err != nil {
		return Condition{}, err
	}
	c := Condition{Key: key}
	switch {
	case p.isPunct("="), p.isPunct("!="):
		c.Op = p.peek().text
		p.pos++
	case p.isKeyword("LIKE"):
		c.Op = "LIKE"
		p.pos++
	case p.isKeyword("NOT"):
		p.pos++
		if err := p.keyword("LIKE"); err != nil {
			return c, err
		}
		c.Op = "NOT LIKE"
	default:
		return c, fmt.Errorf("expected =, != or LIKE after %s, found %q", key, p.peek().text)
	}
	t := p.peek()
	switch {
	case t.kind == tString:
		p.pos++
		c.Value = t.text
	case t.kind == tIdent && strings.EqualFold(t.text, "CURRENT_ACCOUNT_ID"):
		p.pos++
		if err := p.punct("("); err != nil {
			return c, err
		}
		if err := p.punct(")"); err != nil {
			return c, err
		}
		c.CurrentAccount = true
	case t.kind == tNumber:
		// Account IDs may be written unquoted (WHERE AWS.AccountId = 123456789012).
		p.pos++
		c.Value = t.text
	default:
		return c, fmt.Errorf("label values must be enclosed in single quotes, found %q", t.text)
	}
	return c, nil
}

// Match reports whether a label value satisfies the condition. present is
// false when the metric does not have the label.
func (c Condition) Match(value string, present bool) bool {
	switch c.Op {
	case "=":
		return present && value == c.Value
	case "!=":
		return !present || value != c.Value
	case "LIKE":
		return present && like(value, c.Value)
	case "NOT LIKE":
		return !present || !like(value, c.Value)
	}
	return false
}

// like matches s against a pattern where % matches any run of characters.
func like(s, pattern string) bool {
	parts := strings.Split(pattern, "%")
	if len(parts) == 1 {
		return s == pattern
	}
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	last := parts[len(parts)-1]
	for _, mid := range parts[1 : len(parts)-1] {
		i := strings.Index(s, mid)
		if i < 0 {
			return false
		}
		s = s[i+len(mid):]
	}
	return len(s) >= len(last) && strings.HasSuffix(s, last)
}
