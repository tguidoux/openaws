package model

import (
	"sort"
	"strings"
)

// DimensionBuilder collects tags/attributes/labels from an intake and turns
// them into CloudWatch dimensions: values of repeated keys are joined with
// ",", empty values become "true" (CloudWatch requires a non-empty value),
// names and values are truncated to the CloudWatch limits, and the namespace
// override key is extracted instead of becoming a dimension.
type DimensionBuilder struct {
	values    map[string][]string
	namespace string
}

// NewDimensionBuilder creates an empty builder.
func NewDimensionBuilder() *DimensionBuilder {
	return &DimensionBuilder{values: map[string][]string{}}
}

// Add records one key/value pair. Empty keys are ignored.
func (b *DimensionBuilder) Add(key, value string) {
	if key == "" {
		return
	}
	if key == NamespaceOverrideKey || key == PromNamespaceLabel {
		b.namespace = value
		return
	}
	b.values[key] = append(b.values[key], value)
}

// AddTag records a Datadog-style "key:value" tag ("key" alone means "key:true").
func (b *DimensionBuilder) AddTag(tag string) {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return
	}
	if i := strings.IndexByte(tag, ':'); i > 0 {
		b.Add(tag[:i], tag[i+1:])
		return
	}
	b.Add(tag, "")
}

// Namespace returns the namespace override, or fallback when none was set.
func (b *DimensionBuilder) Namespace(fallback string) string {
	if b.namespace != "" {
		return truncate(b.namespace, MaxNameLength)
	}
	return fallback
}

// Dimensions returns the sorted dimensions, keeping at most MaxDimensions
// (by name order). truncated reports whether some were dropped.
func (b *DimensionBuilder) Dimensions() (dims []Dimension, truncated bool) {
	if len(b.values) == 0 {
		return nil, false
	}
	names := make([]string, 0, len(b.values))
	for n := range b.values {
		names = append(names, n)
	}
	sort.Strings(names)
	if len(names) > MaxDimensions {
		names, truncated = names[:MaxDimensions], true
	}
	dims = make([]Dimension, 0, len(names))
	for _, n := range names {
		vals := b.values[n]
		sort.Strings(vals)
		vals = dedupe(vals)
		v := strings.Join(vals, ",")
		if v == "" {
			v = "true"
		}
		dims = append(dims, Dimension{Name: truncate(n, MaxNameLength), Value: truncate(v, MaxDimensionLength)})
	}
	return dims, truncated
}

func dedupe(sorted []string) []string {
	out := sorted[:0]
	for i, s := range sorted {
		if i == 0 || s != sorted[i-1] {
			out = append(out, s)
		}
	}
	return out
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// TruncateName shortens a metric name to the CloudWatch limit.
func TruncateName(s string) string { return truncate(s, MaxNameLength) }
