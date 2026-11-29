package eval

import (
	"encoding/json"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// Condition is a GrowthBook / MongoDB-style targeting condition, decoded from
// JSON. Keys are attribute paths ("country", "user.plan") or the logical
// operators $and, $or, $nor, $not and $savedGroup; values are literals
// (equality) or operator objects ({"$in": ["FR", "DE"]}).
type Condition = map[string]any

// Attributes are the evaluation context of one user/request.
type Attributes = map[string]any

// SavedGroups are reusable targeting groups referenced by $inGroup,
// $notInGroup and $savedGroup. A group is either a bare list of values, a
// {"type":"list","attributeKey":"id","values":[...]} object, or a
// {"type":"condition","condition":{...}} object.
type SavedGroups = map[string]any

// tri is a three-valued result: a condition that uses an operator OpenFlags
// does not know evaluates to unknown, which fails at the top level but is
// not negated by $not / $nor.
type tri int8

const (
	triFalse tri = iota
	triTrue
	triUnknown
)

func triOf(b bool) tri {
	if b {
		return triTrue
	}
	return triFalse
}

func (t tri) not() tri {
	switch t {
	case triTrue:
		return triFalse
	case triFalse:
		return triTrue
	default:
		return triUnknown
	}
}

// conditionOperators are keys valid on a condition but not on a value.
var conditionOperators = map[string]bool{"$or": true, "$nor": true, "$and": true, "$savedGroup": true}

type condCtx struct {
	groups  SavedGroups
	visited map[string]bool
}

// EvalCondition reports whether attrs match cond. Unknown operators and
// malformed conditions never match.
func EvalCondition(attrs Attributes, cond Condition, groups SavedGroups) bool {
	ctx := &condCtx{groups: groups, visited: map[string]bool{}}
	return evalCond(attrs, cond, ctx) == triTrue
}

func evalCond(obj any, cond map[string]any, ctx *condCtx) tri {
	result := triTrue
	for k, v := range cond {
		var r tri
		switch k {
		case "$or":
			r = evalOr(obj, toConditions(v), ctx)
		case "$nor":
			r = evalOr(obj, toConditions(v), ctx).not()
		case "$and":
			r = evalAnd(obj, toConditions(v), ctx)
		case "$not":
			m, ok := v.(map[string]any)
			if !ok {
				return triFalse
			}
			r = evalCond(obj, m, ctx).not()
		case "$savedGroup":
			r = evalSavedGroup(obj, v, ctx)
		default:
			r = evalValue(v, getPath(obj, k), ctx, false)
		}
		if r == triFalse {
			return triFalse
		}
		if r == triUnknown {
			result = triUnknown
		}
	}
	return result
}

func toConditions(v any) []map[string]any {
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(list))
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		} else {
			out = append(out, map[string]any{"$or": []any{}, "$and": []any{false}})
		}
	}
	return out
}

func evalOr(obj any, conds []map[string]any, ctx *condCtx) tri {
	if len(conds) == 0 {
		return triTrue
	}
	result := triFalse
	for _, c := range conds {
		r := evalCond(obj, c, ctx)
		if r == triTrue {
			return triTrue
		}
		if r == triUnknown {
			result = triUnknown
		}
	}
	return result
}

func evalAnd(obj any, conds []map[string]any, ctx *condCtx) tri {
	result := triTrue
	for _, c := range conds {
		r := evalCond(obj, c, ctx)
		if r == triFalse {
			return triFalse
		}
		if r == triUnknown {
			result = triUnknown
		}
	}
	return result
}

// getPath resolves a dotted path in obj; missing values are nil.
func getPath(obj any, path string) any {
	current := obj
	for _, part := range strings.Split(path, ".") {
		switch node := current.(type) {
		case map[string]any:
			next, ok := node[part]
			if !ok {
				return nil
			}
			current = next
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(node) || strconv.Itoa(i) != part {
				return nil
			}
			current = node[i]
		default:
			return nil
		}
	}
	return current
}

func evalSavedGroup(obj any, ref any, ctx *condCtx) tri {
	m, ok := ref.(map[string]any)
	if !ok {
		return triFalse
	}
	id, ok := m["id"].(string)
	if !ok || ctx.visited[id] {
		return triFalse
	}
	attrOverride, hasOverride := m["attributeKey"]
	if hasOverride {
		if _, isString := attrOverride.(string); !isString {
			return triFalse
		}
	}
	entry, ok := ctx.groups[id].(map[string]any)
	if !ok {
		return triFalse
	}
	switch entry["type"] {
	case "list":
		key, _ := entry["attributeKey"].(string)
		if s, ok := attrOverride.(string); ok {
			key = s
		}
		values, ok := entry["values"].([]any)
		if key == "" || !ok {
			return triFalse
		}
		return triOf(isIn(getPath(obj, key), values, false))
	case "condition":
		cond, ok := entry["condition"].(map[string]any)
		if !ok {
			return triFalse
		}
		visited := make(map[string]bool, len(ctx.visited)+1)
		for k := range ctx.visited {
			visited[k] = true
		}
		visited[id] = true
		return evalCond(obj, cond, &condCtx{groups: ctx.groups, visited: visited})
	case "remote":
		ids, _ := getPath(obj, "$remoteGroupIds").([]any)
		for _, g := range ids {
			if g == id {
				return triTrue
			}
		}
		return triFalse
	default:
		return triUnknown
	}
}

// evalValue evaluates one attribute value against a condition value.
func evalValue(cond any, value any, ctx *condCtx, insensitive bool) tri {
	switch c := cond.(type) {
	case string, float64, bool, json.Number:
		if getType(value) != getType(c) {
			return triFalse
		}
		if insensitive {
			if s, ok := c.(string); ok {
				return triOf(strings.EqualFold(value.(string), s))
			}
		}
		return triOf(strictEqual(value, c))
	case nil:
		return triOf(value == nil)
	case []any:
		if getType(value) != "array" {
			return triFalse
		}
		return triOf(reflect.DeepEqual(value, c))
	case map[string]any:
		if !isOperatorObject(c) {
			if getType(value) != "object" {
				return triFalse
			}
			return triOf(reflect.DeepEqual(value, c))
		}
		result := triTrue
		for op, expected := range c {
			r := evalOperator(op, value, expected, ctx)
			if r == triFalse {
				return triFalse
			}
			if r == triUnknown {
				result = triUnknown
			}
		}
		return result
	default:
		return triFalse
	}
}

func isOperatorObject(m map[string]any) bool {
	for k := range m {
		if !strings.HasPrefix(k, "$") {
			return false
		}
	}
	return true
}

func getType(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case []any:
		return "array"
	case string:
		return "string"
	case float64, json.Number, int, int64:
		return "number"
	case bool:
		return "boolean"
	case map[string]any:
		return "object"
	default:
		return "unknown"
	}
}

// strictEqual is JavaScript's === on decoded JSON: primitives compare by
// value, arrays and objects are never equal.
func strictEqual(a, b any) bool {
	if fa, ok := toFloat(a); ok {
		fb, ok := toFloat(b)
		return ok && fa == fb
	}
	switch av := a.(type) {
	case string:
		bv, ok := b.(string)
		return ok && av == bv
	case bool:
		bv, ok := b.(bool)
		return ok && av == bv
	case nil:
		return b == nil
	}
	return false
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

func truthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case string:
		return t != ""
	default:
		if f, ok := toFloat(v); ok {
			return f != 0
		}
		return true
	}
}

func isIn(actual any, expected []any, insensitive bool) bool {
	eq := strictEqual
	if insensitive {
		eq = func(a, b any) bool {
			as, aok := a.(string)
			bs, bok := b.(string)
			if aok && bok {
				return strings.EqualFold(as, bs)
			}
			return strictEqual(a, b)
		}
	}
	if list, ok := actual.([]any); ok {
		for _, el := range list {
			for _, exp := range expected {
				if eq(el, exp) {
					return true
				}
			}
		}
		return false
	}
	for _, exp := range expected {
		if eq(actual, exp) {
			return true
		}
	}
	return false
}

func groupValues(entry any, exists bool) ([]any, bool) {
	if !exists {
		return []any{}, true
	}
	switch e := entry.(type) {
	case []any:
		return e, true
	case map[string]any:
		if e["type"] == "list" {
			v, ok := e["values"].([]any)
			return v, ok
		}
	}
	return nil, false
}

func isNewGroupType(entry any) bool {
	m, ok := entry.(map[string]any)
	return ok && m["type"] != "list" && m["type"] != "condition"
}

func isOrderable(actual, expected any) bool {
	ta := getType(actual)
	return (ta == "number" || ta == "string") && ta == getType(expected)
}

func compareOrdered(op string, actual, expected any) bool {
	var cmp int
	if fa, ok := toFloat(actual); ok {
		fb, _ := toFloat(expected)
		switch {
		case fa < fb:
			cmp = -1
		case fa > fb:
			cmp = 1
		}
	} else {
		cmp = strings.Compare(actual.(string), expected.(string))
	}
	switch op {
	case "$lt", "$vlt":
		return cmp < 0
	case "$lte", "$vlte":
		return cmp <= 0
	case "$gt", "$vgt":
		return cmp > 0
	case "$gte", "$vgte":
		return cmp >= 0
	case "$veq":
		return cmp == 0
	case "$vne":
		return cmp != 0
	}
	return false
}

func evalOperator(op string, actual, expected any, ctx *condCtx) tri {
	switch op {
	case "$veq", "$vne", "$vgt", "$vgte", "$vlt", "$vlte":
		if !isOrderable(actual, expected) {
			return triOf(op == "$vne")
		}
		return triOf(compareOrdered(op, PaddedVersion(actual), PaddedVersion(expected)))
	case "$eq":
		return triOf(strictEqual(actual, expected))
	case "$ne":
		return triOf(!strictEqual(actual, expected))
	case "$lt", "$lte", "$gt", "$gte":
		if !isOrderable(actual, expected) {
			return triFalse
		}
		return triOf(compareOrdered(op, actual, expected))
	case "$exists":
		if truthy(expected) {
			return triOf(actual != nil)
		}
		return triOf(actual == nil)
	case "$in", "$ini", "$nin", "$nini":
		list, ok := expected.([]any)
		if !ok {
			return triFalse
		}
		in := isIn(actual, list, op == "$ini" || op == "$nini")
		if op == "$nin" || op == "$nini" {
			return triOf(!in)
		}
		return triOf(in)
	case "$inGroup", "$notInGroup":
		id, _ := expected.(string)
		entry, exists := ctx.groups[id]
		if isNewGroupType(entry) {
			return triUnknown
		}
		values, ok := groupValues(entry, exists)
		if !ok {
			return triFalse
		}
		in := isIn(actual, values, false)
		if op == "$notInGroup" {
			return triOf(!in)
		}
		return triOf(in)
	case "$not":
		return evalValue(expected, actual, ctx, false).not()
	case "$size":
		list, ok := actual.([]any)
		if !ok {
			return triFalse
		}
		return evalValue(expected, float64(len(list)), ctx, false)
	case "$elemMatch":
		return elemMatch(actual, expected, ctx)
	case "$all", "$alli":
		exp, ok := expected.([]any)
		if !ok {
			return triFalse
		}
		act, ok := actual.([]any)
		if !ok {
			return triFalse
		}
		return isInAll(act, exp, ctx, op == "$alli")
	case "$regex", "$regexi":
		s, ok := actual.(string)
		if !ok {
			return triFalse
		}
		pattern, ok := expected.(string)
		if !ok {
			return triFalse
		}
		re := compileRegex(pattern, op == "$regexi")
		if re == nil {
			return triFalse
		}
		return triOf(re.MatchString(s))
	case "$type":
		return triOf(getType(actual) == expected)
	default:
		if conditionOperators[op] {
			return triFalse
		}
		return triUnknown
	}
}

func elemMatch(actual, expected any, ctx *condCtx) tri {
	list, ok := actual.([]any)
	if !ok {
		return triFalse
	}
	expMap, _ := expected.(map[string]any)
	useValue := expMap != nil && isOperatorObject(expMap)
	if useValue {
		for k := range expMap {
			if conditionOperators[k] {
				useValue = false
				break
			}
		}
	}
	result := triFalse
	for _, el := range list {
		if el == nil {
			continue
		}
		var r tri
		if useValue {
			r = evalValue(expected, el, ctx, false)
		} else {
			r = evalCond(el, expMap, ctx)
		}
		if r == triTrue {
			return triTrue
		}
		if r == triUnknown {
			result = triUnknown
		}
	}
	return result
}

func isInAll(actual, expected []any, ctx *condCtx, insensitive bool) tri {
	result := triTrue
	for _, exp := range expected {
		passed := triFalse
		for _, a := range actual {
			r := evalValue(exp, a, ctx, insensitive)
			if r == triTrue {
				passed = triTrue
				break
			}
			if r == triUnknown {
				passed = triUnknown
			}
		}
		if passed == triFalse {
			return triFalse
		}
		if passed == triUnknown {
			result = triUnknown
		}
	}
	return result
}

var (
	regexCache        sync.Map
	versionSeparators = regexp.MustCompile(`[-.]`)
)

// compileRegex compiles a (JavaScript-flavoured) regex with RE2, caching the
// result. Patterns RE2 cannot compile (lookarounds, backreferences) return
// nil and never match.
func compileRegex(pattern string, insensitive bool) *regexp.Regexp {
	key := pattern
	if insensitive {
		key = "(?i)" + pattern
	}
	if v, ok := regexCache.Load(key); ok {
		re, _ := v.(*regexp.Regexp)
		return re
	}
	re, err := regexp.Compile(key)
	if err != nil {
		re = nil
	}
	regexCache.Store(key, re)
	return re
}

// PaddedVersion normalises a semantic version so plain string comparison
// orders versions correctly: "v1.2.3-rc.1+build" -> "    1-    2-    3-rc-    1".
// A release sorts after its pre-releases ("1.0.0" > "1.0.0-beta").
func PaddedVersion(input any) string {
	var version string
	switch v := input.(type) {
	case string:
		version = v
	default:
		if f, ok := toFloat(v); ok {
			version = formatJSNumber(f)
		}
	}
	if version == "" {
		version = "0"
	}
	version = strings.TrimPrefix(version, "v")
	if i := strings.IndexByte(version, '+'); i >= 0 {
		version = version[:i]
	}
	parts := versionSeparators.Split(version, -1)
	if len(parts) == 3 {
		parts = append(parts, "~")
	}
	for i, p := range parts {
		if isDigits(p) && len(p) < 5 {
			parts[i] = strings.Repeat(" ", 5-len(p)) + p
		}
	}
	return strings.Join(parts, "-")
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
