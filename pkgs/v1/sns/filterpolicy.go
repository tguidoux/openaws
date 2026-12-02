package sns

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"sort"
	"strconv"
	"strings"
)

// FilterPolicy is a parsed SNS subscription filter policy. It supports the
// AWS operators: exact string/number/null matching, prefix, suffix,
// equals-ignore-case, anything-but (values, prefix, suffix,
// equals-ignore-case), numeric ranges, exists, cidr, nested keys (MessageBody
// scope) and $or.
type FilterPolicy struct {
	root policyNode
}

// policyNode is an object of the policy: every key must match (AND); $or
// alternatives add OR branches.
type policyNode struct {
	keys map[string]keyRule
	ors  [][]policyNode
}

// keyRule is either a list of conditions (OR) or a nested object.
type keyRule struct {
	conditions []condition
	nested     *policyNode
}

type condKind int

const (
	condString condKind = iota
	condNumber
	condNull
	condPrefix
	condSuffix
	condEqualsIgnoreCase
	condAnythingBut
	condNumeric
	condExists
	condCIDR
)

type numericBound struct {
	op    string
	value float64
}

type condition struct {
	kind     condKind
	str      string
	num      float64
	exists   bool
	numeric  []numericBound
	prefix   netip.Prefix
	butStrs  []string
	butNums  []float64
	butInner *condition // anything-but with prefix/suffix/equals-ignore-case
}

const maxFilterPolicyBytes = 256 * 1024

// ParseFilterPolicy parses a filter policy document.
func ParseFilterPolicy(doc string) (*FilterPolicy, error) {
	if len(doc) > maxFilterPolicyBytes {
		return nil, errors.New("filter policy is too large")
	}
	var raw map[string]any
	dec := json.NewDecoder(strings.NewReader(doc))
	dec.UseNumber()
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("failed to parse JSON: %v", err)
	}
	node, err := parseNode(raw, 0)
	if err != nil {
		return nil, err
	}
	if len(node.keys) == 0 && len(node.ors) == 0 {
		return nil, errors.New("filter policy must not be empty")
	}
	return &FilterPolicy{root: node}, nil
}

func parseNode(raw map[string]any, depth int) (policyNode, error) {
	if depth > 5 {
		return policyNode{}, errors.New("filter policy is nested too deeply")
	}
	node := policyNode{keys: map[string]keyRule{}}
	for k, v := range raw {
		if k == "$or" {
			alts, ok := v.([]any)
			if !ok || len(alts) < 2 {
				return node, errors.New("$or must be an array of at least two objects")
			}
			var branch []policyNode
			for _, a := range alts {
				m, ok := a.(map[string]any)
				if !ok {
					return node, errors.New("$or must be an array of objects")
				}
				n, err := parseNode(m, depth+1)
				if err != nil {
					return node, err
				}
				branch = append(branch, n)
			}
			node.ors = append(node.ors, branch)
			continue
		}
		switch val := v.(type) {
		case map[string]any:
			n, err := parseNode(val, depth+1)
			if err != nil {
				return node, err
			}
			node.keys[k] = keyRule{nested: &n}
		case []any:
			if len(val) == 0 {
				return node, fmt.Errorf("empty array for key %q", k)
			}
			var conds []condition
			for _, c := range val {
				cond, err := parseCondition(c)
				if err != nil {
					return node, fmt.Errorf("key %q: %v", k, err)
				}
				conds = append(conds, cond)
			}
			node.keys[k] = keyRule{conditions: conds}
		default:
			return node, fmt.Errorf("value of key %q must be an array or an object", k)
		}
	}
	return node, nil
}

func number(v any) (float64, bool) {
	switch n := v.(type) {
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case float64:
		return n, true
	}
	return 0, false
}

func parseCondition(c any) (condition, error) {
	switch v := c.(type) {
	case string:
		return condition{kind: condString, str: v}, nil
	case nil:
		return condition{kind: condNull}, nil
	case json.Number:
		f, _ := v.Float64()
		return condition{kind: condNumber, num: f}, nil
	case bool:
		return condition{}, errors.New("boolean values are not supported")
	case map[string]any:
		if len(v) != 1 {
			return condition{}, errors.New("an operator object must have exactly one key")
		}
		for op, arg := range v {
			return parseOperator(op, arg)
		}
	}
	return condition{}, errors.New("unsupported condition")
}

func parseOperator(op string, arg any) (condition, error) {
	switch op {
	case "prefix", "suffix", "equals-ignore-case":
		s, ok := arg.(string)
		if !ok {
			return condition{}, fmt.Errorf("%s must be a string", op)
		}
		kind := map[string]condKind{"prefix": condPrefix, "suffix": condSuffix, "equals-ignore-case": condEqualsIgnoreCase}[op]
		return condition{kind: kind, str: s}, nil
	case "exists":
		b, ok := arg.(bool)
		if !ok {
			return condition{}, errors.New("exists must be true or false")
		}
		return condition{kind: condExists, exists: b}, nil
	case "cidr":
		s, ok := arg.(string)
		if !ok {
			return condition{}, errors.New("cidr must be a string")
		}
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return condition{}, fmt.Errorf("invalid cidr %q", s)
		}
		return condition{kind: condCIDR, prefix: p.Masked()}, nil
	case "numeric":
		list, ok := arg.([]any)
		if !ok || len(list) == 0 || len(list)%2 != 0 || len(list) > 4 {
			return condition{}, errors.New("numeric must be [op, value] or [op, value, op, value]")
		}
		c := condition{kind: condNumeric}
		for i := 0; i < len(list); i += 2 {
			o, ok := list[i].(string)
			if !ok {
				return condition{}, errors.New("numeric operator must be a string")
			}
			switch o {
			case "=", "<", "<=", ">", ">=":
			default:
				return condition{}, fmt.Errorf("unknown numeric operator %q", o)
			}
			n, ok := number(list[i+1])
			if !ok {
				return condition{}, errors.New("numeric value must be a number")
			}
			c.numeric = append(c.numeric, numericBound{op: o, value: n})
		}
		if len(c.numeric) == 2 {
			lower, upper := c.numeric[0].op, c.numeric[1].op
			if (lower != ">" && lower != ">=") || (upper != "<" && upper != "<=") || c.numeric[0].value > c.numeric[1].value {
				return condition{}, errors.New("numeric range must be [>|>=, low, <|<=, high]")
			}
		}
		return c, nil
	case "anything-but":
		c := condition{kind: condAnythingBut}
		switch v := arg.(type) {
		case string:
			c.butStrs = []string{v}
		case json.Number:
			f, _ := v.Float64()
			c.butNums = []float64{f}
		case []any:
			for _, item := range v {
				switch iv := item.(type) {
				case string:
					c.butStrs = append(c.butStrs, iv)
				case json.Number:
					f, _ := iv.Float64()
					c.butNums = append(c.butNums, f)
				default:
					return condition{}, errors.New("anything-but list must contain strings or numbers")
				}
			}
		case map[string]any:
			if len(v) != 1 {
				return condition{}, errors.New("anything-but operator object must have exactly one key")
			}
			for innerOp, innerArg := range v {
				if innerOp != "prefix" && innerOp != "suffix" && innerOp != "equals-ignore-case" {
					return condition{}, fmt.Errorf("anything-but does not support %q", innerOp)
				}
				inner, err := parseOperator(innerOp, innerArg)
				if err != nil {
					return condition{}, err
				}
				c.butInner = &inner
			}
		default:
			return condition{}, errors.New("invalid anything-but value")
		}
		return c, nil
	}
	return condition{}, fmt.Errorf("unrecognized operator %q", op)
}

// fieldValues are the values of one key in a message: present reports
// whether the key exists at all.
type fieldValues struct {
	present bool
	values  []any // string, float64, bool or nil
}

// MatchAttributes evaluates the policy against message attributes
// (FilterPolicyScope MessageAttributes).
func (f *FilterPolicy) MatchAttributes(attrs map[string]MessageAttribute) bool {
	return f.root.match(func(key string) (fieldValues, *policyNode) {
		a, ok := attrs[key]
		if !ok {
			return fieldValues{}, nil
		}
		fv := fieldValues{present: true}
		switch {
		case strings.HasPrefix(a.DataType, "String.Array"):
			var arr []any
			if err := json.Unmarshal([]byte(a.StringValue), &arr); err == nil {
				fv.values = arr
			}
		case strings.HasPrefix(a.DataType, "Number"):
			if n, err := strconv.ParseFloat(a.StringValue, 64); err == nil {
				fv.values = []any{n}
			}
		case strings.HasPrefix(a.DataType, "String"):
			fv.values = []any{a.StringValue}
		}
		return fv, nil
	})
}

// MatchBody evaluates the policy against a JSON message body
// (FilterPolicyScope MessageBody). Non-JSON bodies never match.
func (f *FilterPolicy) MatchBody(body string) bool {
	var doc map[string]any
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		return false
	}
	return matchObject(&f.root, doc)
}

func matchObject(n *policyNode, obj map[string]any) bool {
	return n.match(func(key string) (fieldValues, *policyNode) {
		v, ok := obj[key]
		if !ok {
			return fieldValues{}, nil
		}
		fv := fieldValues{present: true}
		if arr, ok := v.([]any); ok {
			fv.values = arr
		} else {
			fv.values = []any{v}
		}
		return fv, nil
	}, func(key string, nested *policyNode) bool {
		v, ok := obj[key]
		if !ok {
			// Nested rules on a missing object only match "exists": false.
			return nested.match(func(string) (fieldValues, *policyNode) { return fieldValues{}, nil })
		}
		switch t := v.(type) {
		case map[string]any:
			return matchObject(nested, t)
		case []any:
			for _, item := range t {
				if m, ok := item.(map[string]any); ok && matchObject(nested, m) {
					return true
				}
			}
		}
		return false
	})
}

// match evaluates the node. lookup returns the values of a key; nestedMatch
// evaluates nested rules (nil means nested rules never match, e.g. for
// message attributes).
func (n *policyNode) match(lookup func(key string) (fieldValues, *policyNode), nestedMatch ...func(string, *policyNode) bool) bool {
	keys := make([]string, 0, len(n.keys))
	for k := range n.keys {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		rule := n.keys[k]
		if rule.nested != nil {
			if len(nestedMatch) == 0 || !nestedMatch[0](k, rule.nested) {
				return false
			}
			continue
		}
		fv, _ := lookup(k)
		if !matchConditions(rule.conditions, fv) {
			return false
		}
	}
	for _, branch := range n.ors {
		ok := false
		for i := range branch {
			if branch[i].match(lookup, nestedMatch...) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func matchConditions(conds []condition, fv fieldValues) bool {
	for _, c := range conds {
		if c.kind == condExists {
			if c.exists == fv.present {
				return true
			}
			continue
		}
		if c.kind == condAnythingBut && !fv.present {
			continue
		}
		for _, v := range fv.values {
			if c.matches(v) {
				return true
			}
		}
	}
	return false
}

func (c *condition) matches(v any) bool {
	switch c.kind {
	case condString:
		s, ok := v.(string)
		return ok && s == c.str
	case condNumber:
		n, ok := v.(float64)
		return ok && floatEqual(n, c.num)
	case condNull:
		return v == nil
	case condPrefix:
		s, ok := v.(string)
		return ok && strings.HasPrefix(s, c.str)
	case condSuffix:
		s, ok := v.(string)
		return ok && strings.HasSuffix(s, c.str)
	case condEqualsIgnoreCase:
		s, ok := v.(string)
		return ok && strings.EqualFold(s, c.str)
	case condNumeric:
		n, ok := v.(float64)
		if !ok {
			return false
		}
		for _, b := range c.numeric {
			if !compare(n, b.op, b.value) {
				return false
			}
		}
		return true
	case condCIDR:
		s, ok := v.(string)
		if !ok {
			return false
		}
		addr, err := netip.ParseAddr(s)
		return err == nil && c.prefix.Contains(addr)
	case condAnythingBut:
		if c.butInner != nil {
			if _, ok := v.(string); !ok {
				return false
			}
			return !c.butInner.matches(v)
		}
		switch t := v.(type) {
		case string:
			for _, s := range c.butStrs {
				if s == t {
					return false
				}
			}
			return true
		case float64:
			for _, n := range c.butNums {
				if floatEqual(n, t) {
					return false
				}
			}
			return true
		}
		return false
	}
	return false
}

func compare(n float64, op string, v float64) bool {
	switch op {
	case "=":
		return floatEqual(n, v)
	case "<":
		return n < v
	case "<=":
		return n <= v
	case ">":
		return n > v
	case ">=":
		return n >= v
	}
	return false
}

func floatEqual(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// subscriptionMatches applies the subscription filter policy to a message.
func subscriptionMatches(s *Subscription, in *PublishInput) bool {
	doc := s.Attributes["FilterPolicy"]
	if doc == "" {
		return true
	}
	fp, err := ParseFilterPolicy(doc)
	if err != nil {
		return false
	}
	if s.Attributes["FilterPolicyScope"] == "MessageBody" {
		return fp.MatchBody(in.Message)
	}
	return fp.MatchAttributes(in.Attributes)
}
