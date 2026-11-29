package iampolicy

import (
	"strings"
)

// WildcardMatch reports whether value matches pattern, where "*" matches any
// sequence of characters (including none) and "?" matches any single
// character. It is the matching used by the Action, Resource and StringLike
// elements.
func WildcardMatch(pattern, value string) bool {
	p, v := []rune(pattern), []rune(value)
	pi, vi := 0, 0
	star, mark := -1, 0
	for vi < len(v) {
		switch {
		case pi < len(p) && (p[pi] == '?' || p[pi] == v[vi]):
			pi++
			vi++
		case pi < len(p) && p[pi] == '*':
			star, mark = pi, vi
			pi++
		case star >= 0:
			pi = star + 1
			mark++
			vi = mark
		default:
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}

// matchAction compares an action pattern ("sqs:Send*", "*") with an action
// ("sqs:SendMessage"). Actions are case-insensitive.
func matchAction(pattern, action string) bool {
	return WildcardMatch(strings.ToLower(pattern), strings.ToLower(action))
}

// MatchARN matches an ARN pattern against an ARN component by component, so
// "*" in one component never spans a ':' of another component (except in the
// final resource part, which may itself contain ':').
func MatchARN(pattern, arn string) bool {
	if pattern == "*" {
		return true
	}
	pp := strings.SplitN(pattern, ":", 6)
	ap := strings.SplitN(arn, ":", 6)
	if len(pp) != 6 || len(ap) != 6 {
		return WildcardMatch(pattern, arn)
	}
	for i := range pp {
		if !WildcardMatch(pp[i], ap[i]) {
			return false
		}
	}
	return true
}

// substitute replaces policy variables (${aws:username}, ${aws:PrincipalTag/x},
// ${key, 'default'}, ${*}, ${?}, ${$}) in s. It reports false when a variable
// has no value and no default; AWS then treats the element as not matching.
func substitute(s string, ctx Context) (string, bool) {
	if !strings.Contains(s, "${") {
		return s, true
	}
	var b strings.Builder
	for {
		start := strings.Index(s, "${")
		if start < 0 {
			b.WriteString(s)
			return b.String(), true
		}
		end := strings.Index(s[start:], "}")
		if end < 0 {
			b.WriteString(s)
			return b.String(), true
		}
		end += start
		b.WriteString(s[:start])
		expr := strings.TrimSpace(s[start+2 : end])
		switch expr {
		case "*", "?", "$":
			b.WriteString(expr)
		default:
			key, def, hasDefault := strings.Cut(expr, ",")
			key = strings.TrimSpace(key)
			if vals := ctx.Get(key); len(vals) > 0 {
				b.WriteString(vals[0])
			} else if hasDefault {
				b.WriteString(strings.Trim(strings.TrimSpace(def), "'"))
			} else {
				return "", false
			}
		}
		s = s[end+1:]
	}
}
