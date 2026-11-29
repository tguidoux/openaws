package cloudwatch

import (
	"encoding/base64"
	"fmt"
	"sort"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
)

// DimensionFilter matches metrics that have dimension Name (with Value, when set).
type DimensionFilter struct {
	Name  string
	Value *string
}

// ListFilter selects metrics (CloudWatch ListMetrics semantics: a metric
// matches when it has every filtered dimension; extra dimensions are allowed).
type ListFilter struct {
	Namespace  string
	MetricName string
	Dimensions []DimensionFilter
	// ActiveSince keeps only metrics written since then (RecentlyActive=PT3H).
	ActiveSince time.Time
}

// Matches reports whether a series matches the filter.
func (f ListFilter) Matches(s model.Series) bool {
	if f.Namespace != "" && s.Metric.Namespace != f.Namespace {
		return false
	}
	if f.MetricName != "" && s.Metric.MetricName != f.MetricName {
		return false
	}
	if !f.ActiveSince.IsZero() && s.LastSeen.Before(f.ActiveSince) {
		return false
	}
	for _, df := range f.Dimensions {
		v, ok := s.Metric.Dimension(df.Name)
		if !ok || (df.Value != nil && *df.Value != v) {
			return false
		}
	}
	return true
}

// ListPage is one page of ListMetrics.
type ListPage struct {
	Series    []model.Series
	NextToken string
}

// ListMetrics returns the matching series of an account sorted by namespace,
// name and dimensions, limit per page (500 when <= 0).
func (e *Engine) ListMetrics(account string, f ListFilter, nextToken string, limit int) (ListPage, error) {
	if limit <= 0 {
		limit = 500
	}
	all, err := e.AllSeries(account)
	if err != nil {
		return ListPage{}, err
	}
	matched := make([]model.Series, 0, len(all))
	for _, s := range all {
		if f.Matches(s) {
			matched = append(matched, s)
		}
	}
	SortSeries(matched)
	start := 0
	if nextToken != "" {
		after, err := base64.RawURLEncoding.DecodeString(nextToken)
		if err != nil {
			return ListPage{}, fmt.Errorf("invalid NextToken")
		}
		start = sort.Search(len(matched), func(i int) bool { return matched[i].Metric.Canonical() > string(after) })
	}
	end := start + limit
	page := ListPage{}
	if end < len(matched) {
		page.NextToken = base64.RawURLEncoding.EncodeToString([]byte(matched[end-1].Metric.Canonical()))
	} else {
		end = len(matched)
	}
	page.Series = matched[start:end]
	return page, nil
}

// SortSeries sorts series by their canonical identity.
func SortSeries(s []model.Series) {
	sort.Slice(s, func(i, j int) bool { return s[i].Metric.Canonical() < s[j].Metric.Canonical() })
}

// Namespaces returns the distinct namespaces of an account with their metric counts.
func (e *Engine) Namespaces(account string) (map[string]int, error) {
	all, err := e.AllSeries(account)
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, s := range all {
		out[s.Metric.Namespace]++
	}
	return out, nil
}
