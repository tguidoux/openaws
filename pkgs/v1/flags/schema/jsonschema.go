package schema

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// ValidateJSONSchema validates content against a JSON Schema (the subset
// used by AppConfig JSON_SCHEMA validators: type, enum, const, required,
// properties, additionalProperties, items, minItems/maxItems,
// minLength/maxLength, pattern, minimum/maximum, exclusiveMinimum/Maximum,
// allOf/anyOf/oneOf/not). Unsupported keywords are ignored.
func ValidateJSONSchema(schemaJSON string, content []byte) error {
	var s map[string]any
	if err := json.Unmarshal([]byte(schemaJSON), &s); err != nil {
		return fmt.Errorf("invalid JSON schema: %w", err)
	}
	var doc any
	if err := json.Unmarshal(content, &doc); err != nil {
		return fmt.Errorf("content is not valid JSON: %w", err)
	}
	if problems := validateNode(s, doc, "$"); len(problems) > 0 {
		return &ValidationError{Problems: problems}
	}
	return nil
}

// CheckJSONSchema reports whether schemaJSON is a parsable JSON schema.
func CheckJSONSchema(schemaJSON string) error {
	var s map[string]any
	if err := json.Unmarshal([]byte(schemaJSON), &s); err != nil {
		return fmt.Errorf("invalid JSON schema: %w", err)
	}
	return nil
}

func validateNode(s map[string]any, v any, path string) []string {
	var problems []string
	add := func(format string, args ...any) {
		problems = append(problems, path+": "+fmt.Sprintf(format, args...))
	}

	if t, ok := s["type"]; ok && !matchesType(t, v) {
		add("must be of type %v", t)
		return problems
	}
	if enum, ok := s["enum"].([]any); ok && !containsJSON(enum, v) {
		add("must be one of %s", mustJSON(enum))
	}
	if c, ok := s["const"]; ok && mustJSON(c) != mustJSON(v) {
		add("must equal %s", mustJSON(c))
	}

	switch val := v.(type) {
	case map[string]any:
		for _, r := range toStrings(s["required"]) {
			if _, ok := val[r]; !ok {
				add("missing required property %q", r)
			}
		}
		props, _ := s["properties"].(map[string]any)
		for _, k := range sortedKeys(val) {
			if ps, ok := props[k].(map[string]any); ok {
				problems = append(problems, validateNode(ps, val[k], path+"."+k)...)
				continue
			}
			switch ap := s["additionalProperties"].(type) {
			case bool:
				if !ap {
					add("property %q is not allowed", k)
				}
			case map[string]any:
				problems = append(problems, validateNode(ap, val[k], path+"."+k)...)
			}
		}
	case []any:
		if n, ok := number(s["minItems"]); ok && float64(len(val)) < n {
			add("must have at least %g items", n)
		}
		if n, ok := number(s["maxItems"]); ok && float64(len(val)) > n {
			add("must have at most %g items", n)
		}
		if items, ok := s["items"].(map[string]any); ok {
			for i, item := range val {
				problems = append(problems, validateNode(items, item, fmt.Sprintf("%s[%d]", path, i))...)
			}
		}
	case string:
		length := float64(utf8.RuneCountInString(val))
		if n, ok := number(s["minLength"]); ok && length < n {
			add("must be at least %g characters", n)
		}
		if n, ok := number(s["maxLength"]); ok && length > n {
			add("must be at most %g characters", n)
		}
		if p, ok := s["pattern"].(string); ok {
			if re, err := regexp.Compile(p); err == nil && !re.MatchString(val) {
				add("must match pattern %q", p)
			}
		}
	case float64:
		if n, ok := number(s["minimum"]); ok && val < n {
			add("must be >= %g", n)
		}
		if n, ok := number(s["maximum"]); ok && val > n {
			add("must be <= %g", n)
		}
		if n, ok := number(s["exclusiveMinimum"]); ok && val <= n {
			add("must be > %g", n)
		}
		if n, ok := number(s["exclusiveMaximum"]); ok && val >= n {
			add("must be < %g", n)
		}
	}

	for _, sub := range subSchemas(s["allOf"]) {
		problems = append(problems, validateNode(sub, v, path)...)
	}
	if subs := subSchemas(s["anyOf"]); len(subs) > 0 {
		ok := false
		for _, sub := range subs {
			if len(validateNode(sub, v, path)) == 0 {
				ok = true
				break
			}
		}
		if !ok {
			add("must match at least one schema in anyOf")
		}
	}
	if subs := subSchemas(s["oneOf"]); len(subs) > 0 {
		matches := 0
		for _, sub := range subs {
			if len(validateNode(sub, v, path)) == 0 {
				matches++
			}
		}
		if matches != 1 {
			add("must match exactly one schema in oneOf (matched %d)", matches)
		}
	}
	if not, ok := s["not"].(map[string]any); ok && len(validateNode(not, v, path)) == 0 {
		add("must not match the schema in not")
	}
	return problems
}

func matchesType(t any, v any) bool {
	switch tt := t.(type) {
	case string:
		return matchesSingleType(tt, v)
	case []any:
		for _, item := range tt {
			if s, ok := item.(string); ok && matchesSingleType(s, v) {
				return true
			}
		}
		return false
	}
	return true
}

func matchesSingleType(t string, v any) bool {
	switch t {
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "string":
		_, ok := v.(string)
		return ok
	case "number":
		_, ok := v.(float64)
		return ok
	case "integer":
		f, ok := v.(float64)
		return ok && f == float64(int64(f))
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "null":
		return v == nil
	}
	return true
}

func subSchemas(v any) []map[string]any {
	list, _ := v.([]any)
	out := make([]map[string]any, 0, len(list))
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func toStrings(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, item := range list {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func number(v any) (float64, bool) {
	f, ok := v.(float64)
	return f, ok
}

func containsJSON(list []any, v any) bool {
	target := mustJSON(v)
	for _, item := range list {
		if mustJSON(item) == target {
			return true
		}
	}
	return false
}

// mustJSON encodes v canonically (map keys sorted by encoding/json).
func mustJSON(v any) string {
	data, _ := json.Marshal(v)
	return string(data)
}

// FlagChange describes how one flag changed between two documents.
type FlagChange struct {
	Key    string `json:"key"`
	Change string `json:"change"` // added, removed, modified
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

// DiffDocuments compares two feature-flag documents flag by flag.
func DiffDocuments(before, after *Document) []FlagChange {
	if before == nil {
		before = New()
	}
	if after == nil {
		after = New()
	}
	keys := map[string]bool{}
	for k := range before.Flags {
		keys[k] = true
	}
	for k := range after.Flags {
		keys[k] = true
	}
	var changes []FlagChange
	for _, k := range sortedKeys(keys) {
		b, inBefore := flagSnapshot(before, k)
		a, inAfter := flagSnapshot(after, k)
		switch {
		case !inBefore:
			changes = append(changes, FlagChange{Key: k, Change: "added", After: a})
		case !inAfter:
			changes = append(changes, FlagChange{Key: k, Change: "removed", Before: b})
		case a != b:
			changes = append(changes, FlagChange{Key: k, Change: "modified", Before: b, After: a})
		}
	}
	return changes
}

func flagSnapshot(d *Document, key string) (string, bool) {
	def, ok := d.Flags[key]
	if !ok {
		return "", false
	}
	def.CreatedAt, def.UpdatedAt = "", ""
	data, _ := json.MarshalIndent(map[string]any{"definition": def, "value": d.Values[key]}, "", "  ")
	return string(data), true
}

// DiffLine is one line of a line-based diff.
type DiffLine struct {
	Op   string `json:"op"` // " ", "+", "-"
	Text string `json:"text"`
}

// DiffText returns a line-based diff (LCS) of two texts, for freeform
// configurations. Inputs are capped to keep the quadratic cost bounded.
func DiffText(before, after string) []DiffLine {
	const maxLines = 2000
	a := strings.Split(before, "\n")
	b := strings.Split(after, "\n")
	if len(a) > maxLines || len(b) > maxLines {
		return []DiffLine{{Op: "-", Text: fmt.Sprintf("(%d lines)", len(a))}, {Op: "+", Text: fmt.Sprintf("(%d lines)", len(b))}}
	}
	lcs := make([][]int, len(a)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var out []DiffLine
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			out = append(out, DiffLine{Op: " ", Text: a[i]})
			i++
			j++
		case lcs[i+1][j] >= lcs[i][j+1]:
			out = append(out, DiffLine{Op: "-", Text: a[i]})
			i++
		default:
			out = append(out, DiffLine{Op: "+", Text: b[j]})
			j++
		}
	}
	for ; i < len(a); i++ {
		out = append(out, DiffLine{Op: "-", Text: a[i]})
	}
	for ; j < len(b); j++ {
		out = append(out, DiffLine{Op: "+", Text: b[j]})
	}
	return out
}

// PrettyJSON re-indents JSON content (returned unchanged when invalid).
func PrettyJSON(content []byte) string {
	var v any
	if err := json.Unmarshal(content, &v); err != nil {
		return string(content)
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return string(content)
	}
	return string(data)
}
