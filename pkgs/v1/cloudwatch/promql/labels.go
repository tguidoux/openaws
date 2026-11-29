package promql

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
)

var (
	inf = math.Inf(1)
	nan = math.NaN()
)

// NameLabel is the metric name label.
const NameLabel = "__name__"

// Label is a name/value pair.
type Label struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Labels is a label set sorted by name.
type Labels []Label

// NewLabels builds a sorted label set from a map, skipping empty values.
func NewLabels(m map[string]string) Labels {
	out := make(Labels, 0, len(m))
	for k, v := range m {
		if v != "" {
			out = append(out, Label{k, v})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Get returns the value of a label ("" when missing).
func (ls Labels) Get(name string) string {
	for _, l := range ls {
		if l.Name == name {
			return l.Value
		}
	}
	return ""
}

// Map returns the labels as a map.
func (ls Labels) Map() map[string]string {
	m := make(map[string]string, len(ls))
	for _, l := range ls {
		m[l.Name] = l.Value
	}
	return m
}

// Key returns a unique string for the label set.
func (ls Labels) Key() string {
	var b strings.Builder
	for _, l := range ls {
		b.WriteString(l.Name)
		b.WriteByte(0xff)
		b.WriteString(l.Value)
		b.WriteByte(0xfe)
	}
	return b.String()
}

// without returns the labels without the given names.
func (ls Labels) without(names ...string) Labels {
	drop := make(map[string]bool, len(names))
	for _, n := range names {
		drop[n] = true
	}
	out := make(Labels, 0, len(ls))
	for _, l := range ls {
		if !drop[l.Name] {
			out = append(out, l)
		}
	}
	return out
}

// only returns the labels with the given names.
func (ls Labels) only(names ...string) Labels {
	keep := make(map[string]bool, len(names))
	for _, n := range names {
		keep[n] = true
	}
	out := make(Labels, 0, len(names))
	for _, l := range ls {
		if keep[l.Name] {
			out = append(out, l)
		}
	}
	return out
}

func (ls Labels) dropName() Labels { return ls.without(NameLabel) }

// Matcher matches a label value.
type Matcher struct {
	Type  MatchType
	Name  string
	Value string
	re    *regexp.Regexp
}

// NewMatcher builds a matcher; regular expressions are fully anchored.
func NewMatcher(t MatchType, name, value string) (*Matcher, error) {
	m := &Matcher{Type: t, Name: name, Value: value}
	if t == MatchRegexp || t == MatchNotRegexp {
		re, err := regexp.Compile("^(?:" + value + ")$")
		if err != nil {
			return nil, fmt.Errorf("invalid regular expression %q: %w", value, err)
		}
		m.re = re
	}
	return m, nil
}

func mustMatcher(t MatchType, name, value string) *Matcher {
	m, err := NewMatcher(t, name, value)
	if err != nil {
		panic(err)
	}
	return m
}

// Matches reports whether a label value matches.
func (m *Matcher) Matches(v string) bool {
	switch m.Type {
	case MatchEqual:
		return v == m.Value
	case MatchNotEqual:
		return v != m.Value
	case MatchRegexp:
		return m.re.MatchString(v)
	default:
		return !m.re.MatchString(v)
	}
}

// MatchLabels reports whether every matcher matches the label set.
func MatchLabels(ms []*Matcher, ls Labels) bool {
	for _, m := range ms {
		if !m.Matches(ls.Get(m.Name)) {
			return false
		}
	}
	return true
}

// ParseSelector parses a series selector (match[] parameter).
func ParseSelector(s string) ([]*Matcher, error) {
	n, err := Parse(s)
	if err != nil {
		return nil, err
	}
	vs, ok := n.(*vectorSel)
	if !ok {
		return nil, fmt.Errorf("%q is not a series selector", s)
	}
	return vs.matchers, nil
}

// SanitizeLabelName maps a CloudWatch name to a valid Prometheus label name.
func SanitizeLabelName(s string) string { return sanitize(s, false) }

// SanitizeMetricName maps a CloudWatch metric name to a valid Prometheus metric name.
func SanitizeMetricName(s string) string { return sanitize(s, true) }

func sanitize(s string, allowColon bool) string {
	if s == "" {
		return "_"
	}
	b := []byte(s)
	for i, c := range b {
		ok := c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || (allowColon && c == ':')
		if !ok {
			b[i] = '_'
		}
	}
	if s[0] >= '0' && s[0] <= '9' {
		return "_" + string(b)
	}
	return string(b)
}
