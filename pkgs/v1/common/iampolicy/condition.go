package iampolicy

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// Context holds the request context keys (aws:username, aws:SourceIp,
// sqs:..., aws:ResourceTag/env, ...). Keys are case-insensitive, like AWS
// global condition keys; values are always strings (numbers, dates and
// booleans are parsed by the condition operator).
type Context map[string][]string

// Set stores a single-valued key.
func (c Context) Set(key, value string) { c[strings.ToLower(key)] = []string{value} }

// SetMulti stores a multivalued key (aws:TagKeys, ...).
func (c Context) SetMulti(key string, values []string) { c[strings.ToLower(key)] = values }

// Get returns the values of key (nil when absent).
func (c Context) Get(key string) []string { return c[strings.ToLower(key)] }

// Has reports whether key is present.
func (c Context) Has(key string) bool {
	_, ok := c[strings.ToLower(key)]
	return ok
}

// operator kinds.
type opKind int

const (
	opString opKind = iota
	opNumeric
	opDate
	opBool
	opBinary
	opIP
	opARN
	opNull
)

type operator struct {
	kind       opKind
	negate     bool
	ignoreCase bool
	like       bool
	cmp        string // "eq", "lt", "lte", "gt", "gte"
}

var operators = map[string]operator{
	"StringEquals":              {kind: opString, cmp: "eq"},
	"StringNotEquals":           {kind: opString, cmp: "eq", negate: true},
	"StringEqualsIgnoreCase":    {kind: opString, cmp: "eq", ignoreCase: true},
	"StringNotEqualsIgnoreCase": {kind: opString, cmp: "eq", ignoreCase: true, negate: true},
	"StringLike":                {kind: opString, cmp: "eq", like: true},
	"StringNotLike":             {kind: opString, cmp: "eq", like: true, negate: true},
	"NumericEquals":             {kind: opNumeric, cmp: "eq"},
	"NumericNotEquals":          {kind: opNumeric, cmp: "eq", negate: true},
	"NumericLessThan":           {kind: opNumeric, cmp: "lt"},
	"NumericLessThanEquals":     {kind: opNumeric, cmp: "lte"},
	"NumericGreaterThan":        {kind: opNumeric, cmp: "gt"},
	"NumericGreaterThanEquals":  {kind: opNumeric, cmp: "gte"},
	"DateEquals":                {kind: opDate, cmp: "eq"},
	"DateNotEquals":             {kind: opDate, cmp: "eq", negate: true},
	"DateLessThan":              {kind: opDate, cmp: "lt"},
	"DateLessThanEquals":        {kind: opDate, cmp: "lte"},
	"DateGreaterThan":           {kind: opDate, cmp: "gt"},
	"DateGreaterThanEquals":     {kind: opDate, cmp: "gte"},
	"Bool":                      {kind: opBool, cmp: "eq"},
	"BinaryEquals":              {kind: opBinary, cmp: "eq"},
	"IpAddress":                 {kind: opIP, cmp: "eq"},
	"NotIpAddress":              {kind: opIP, cmp: "eq", negate: true},
	"ArnEquals":                 {kind: opARN, cmp: "eq"},
	"ArnLike":                   {kind: opARN, cmp: "eq", like: true},
	"ArnNotEquals":              {kind: opARN, cmp: "eq", negate: true},
	"ArnNotLike":                {kind: opARN, cmp: "eq", like: true, negate: true},
	"Null":                      {kind: opNull},
}

// set qualifiers.
const (
	setNone = iota
	setForAnyValue
	setForAllValues
)

// parseOperator splits "ForAnyValue:StringLikeIfExists" into its parts.
func parseOperator(name string) (op operator, set int, ifExists bool, err error) {
	switch {
	case strings.HasPrefix(name, "ForAnyValue:"):
		set, name = setForAnyValue, strings.TrimPrefix(name, "ForAnyValue:")
	case strings.HasPrefix(name, "ForAllValues:"):
		set, name = setForAllValues, strings.TrimPrefix(name, "ForAllValues:")
	}
	if strings.HasSuffix(name, "IfExists") && name != "IfExists" {
		ifExists, name = true, strings.TrimSuffix(name, "IfExists")
	}
	op, ok := operators[name]
	if !ok || (op.kind == opNull && (ifExists || set != setNone)) {
		return op, set, ifExists, fmt.Errorf("unknown condition operator %q", name)
	}
	return op, set, ifExists, nil
}

// evalCondition evaluates a Condition block: every operator and every key
// must match (AND); the values of one key are alternatives (OR).
func evalCondition(c Condition, ctx Context) bool {
	for name, keys := range c {
		op, set, ifExists, err := parseOperator(name)
		if err != nil {
			return false
		}
		for key, policyValues := range keys {
			if !evalKey(op, set, ifExists, key, policyValues, ctx) {
				return false
			}
		}
	}
	return true
}

func evalKey(op operator, set int, ifExists bool, key string, policyValues Values, ctx Context) bool {
	requestValues, present := ctx[strings.ToLower(key)]
	if op.kind == opNull {
		want := len(policyValues) > 0 && strings.EqualFold(policyValues[0], "true")
		return want == (!present || len(requestValues) == 0)
	}

	// Policy values may themselves contain policy variables.
	expanded := make([]string, 0, len(policyValues))
	for _, v := range policyValues {
		if s, ok := substitute(v, ctx); ok {
			expanded = append(expanded, s)
		}
	}

	// valueMatches applies the operator (including negation) to one request value.
	valueMatches := func(rv string) bool { return anyMatch(op, rv, expanded) != op.negate }
	switch set {
	case setForAllValues:
		// Every request value must match (vacuously true when absent).
		for _, rv := range requestValues {
			if !valueMatches(rv) {
				return false
			}
		}
		return true
	case setForAnyValue:
		// At least one request value must match (false when absent).
		for _, rv := range requestValues {
			if valueMatches(rv) {
				return true
			}
		}
		return false
	}

	if !present || len(requestValues) == 0 {
		// Missing keys: IfExists makes the condition true; negated
		// operators match (nothing equals the policy values).
		return ifExists || op.negate
	}
	matched := false
	for _, rv := range requestValues {
		if anyMatch(op, rv, expanded) {
			matched = true
			break
		}
	}
	return matched != op.negate
}

// anyMatch reports whether value matches one of the policy values with the
// operator's comparison (ignoring negation).
func anyMatch(op operator, value string, policyValues []string) bool {
	for _, pv := range policyValues {
		if compare(op, value, pv) {
			return true
		}
	}
	return false
}

func compare(op operator, value, pv string) bool {
	switch op.kind {
	case opString:
		switch {
		case op.like:
			return WildcardMatch(pv, value)
		case op.ignoreCase:
			return strings.EqualFold(value, pv)
		default:
			return value == pv
		}
	case opARN:
		if op.like {
			return MatchARN(pv, value)
		}
		return value == pv
	case opBool:
		return strings.EqualFold(value, pv)
	case opBinary:
		a, err1 := base64.StdEncoding.DecodeString(value)
		b, err2 := base64.StdEncoding.DecodeString(pv)
		return err1 == nil && err2 == nil && bytes.Equal(a, b)
	case opNumeric:
		a, err1 := strconv.ParseFloat(value, 64)
		b, err2 := strconv.ParseFloat(pv, 64)
		return err1 == nil && err2 == nil && cmpOrdered(op.cmp, a, b)
	case opDate:
		a, ok1 := parseDate(value)
		b, ok2 := parseDate(pv)
		return ok1 && ok2 && cmpOrdered(op.cmp, float64(a.UnixNano()), float64(b.UnixNano()))
	case opIP:
		ip := net.ParseIP(value)
		if ip == nil {
			return false
		}
		if !strings.Contains(pv, "/") {
			return ip.Equal(net.ParseIP(pv))
		}
		_, network, err := net.ParseCIDR(pv)
		return err == nil && network.Contains(ip)
	}
	return false
}

func cmpOrdered(cmp string, a, b float64) bool {
	switch cmp {
	case "lt":
		return a < b
	case "lte":
		return a <= b
	case "gt":
		return a > b
	case "gte":
		return a >= b
	default:
		return a == b
	}
}

// parseDate accepts ISO 8601 dates/times and epoch seconds, like AWS.
func parseDate(s string) (time.Time, bool) {
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.Unix(n, 0), true
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05Z0700", "2006-01-02T15:04Z", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
