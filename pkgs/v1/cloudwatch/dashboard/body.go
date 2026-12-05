// Package dashboard reads CloudWatch dashboard bodies (the DashboardBody of
// PutDashboard, see "Dashboard Body Structure and Syntax") and evaluates
// their widgets on the OpenCloudWatch engine. A metric widget can mix the
// three query languages of OpenCloudWatch in its "metrics" array:
//
//   - AWS metric rows: [namespace, metricName, dimName, dimValue, ..., {rendering properties}];
//   - metric math and Metrics Insights: [{"expression": "m1 * 100"}],
//     [{"expression": "SELECT AVG(CPU) FROM SCHEMA(App, host) GROUP BY host"}];
//   - PromQL (openaws extension): [{"expression": "rate(http_requests_total[5m])", "queryLanguage": "PromQL"}].
//
// Bodies are never rewritten: the engine stores them byte for byte and this
// package only reads them.
package dashboard

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Body is a parsed dashboard body.
type Body struct {
	Widgets        []Widget   `json:"widgets"`
	Start          string     `json:"start,omitempty"`
	End            string     `json:"end,omitempty"`
	PeriodOverride string     `json:"periodOverride,omitempty"`
	Variables      []Variable `json:"variables,omitempty"`
}

// Widget is one dashboard widget.
type Widget struct {
	Type       string          `json:"type"`
	X          *int            `json:"x,omitempty"`
	Y          *int            `json:"y,omitempty"`
	Width      int             `json:"width,omitempty"`
	Height     int             `json:"height,omitempty"`
	Properties json.RawMessage `json:"properties"`
}

// Variable is a dashboard variable ("property" or "pattern").
type Variable struct {
	Type         string          `json:"type"`
	Property     string          `json:"property,omitempty"`
	Pattern      string          `json:"pattern,omitempty"`
	InputType    string          `json:"inputType,omitempty"`
	ID           string          `json:"id"`
	Label        string          `json:"label,omitempty"`
	DefaultValue string          `json:"defaultValue,omitempty"`
	Visible      *bool           `json:"visible,omitempty"`
	Search       string          `json:"search,omitempty"`
	PopulateFrom string          `json:"populateFrom,omitempty"`
	Values       []VariableValue `json:"values,omitempty"`
}

// VariableValue is one value offered by a variable.
type VariableValue struct {
	Value string `json:"value"`
	Label string `json:"label,omitempty"`
}

// Parse parses a dashboard body. Use cloudwatch.ValidateDashboardBody for
// AWS validation messages.
func Parse(body []byte) (*Body, error) {
	var b Body
	if err := json.Unmarshal(body, &b); err != nil {
		return nil, err
	}
	return &b, nil
}

// MetricProps are the properties of a metric widget.
type MetricProps struct {
	Metrics              []json.RawMessage `json:"metrics"`
	View                 string            `json:"view,omitempty"`
	Stacked              bool              `json:"stacked,omitempty"`
	Region               string            `json:"region,omitempty"`
	Title                string            `json:"title,omitempty"`
	Period               int               `json:"period,omitempty"`
	Stat                 string            `json:"stat,omitempty"`
	Start                string            `json:"start,omitempty"`
	End                  string            `json:"end,omitempty"`
	SetPeriodToTimeRange bool              `json:"setPeriodToTimeRange,omitempty"`
	Sparkline            *bool             `json:"sparkline,omitempty"`
	LiveData             bool              `json:"liveData,omitempty"`
	YAxis                json.RawMessage   `json:"yAxis,omitempty"`
	Annotations          *Annotations      `json:"annotations,omitempty"`
	Legend               json.RawMessage   `json:"legend,omitempty"`
}

// Annotations are the horizontal (thresholds) and vertical annotations of a
// metric widget, plus the alarms whose thresholds are drawn.
type Annotations struct {
	Horizontal []json.RawMessage `json:"horizontal,omitempty"`
	Vertical   []json.RawMessage `json:"vertical,omitempty"`
	Alarms     []string          `json:"alarms,omitempty"`
}

// RenderOptions are the rendering properties of one metrics row (its last item).
type RenderOptions struct {
	ID            string  `json:"id,omitempty"`
	Label         string  `json:"label,omitempty"`
	Color         string  `json:"color,omitempty"`
	Stat          string  `json:"stat,omitempty"`
	Period        int     `json:"period,omitempty"`
	Visible       *bool   `json:"visible,omitempty"`
	YAxis         string  `json:"yAxis,omitempty"`
	Region        string  `json:"region,omitempty"`
	AccountID     string  `json:"accountId,omitempty"`
	Expression    string  `json:"expression,omitempty"`
	QueryLanguage string  `json:"queryLanguage,omitempty"`
	Unit          *string `json:"unit,omitempty"`
}

// QueryLanguagePromQL is the queryLanguage value of PromQL expressions (an
// openaws extension; the AWS console ignores it).
const QueryLanguagePromQL = "PromQL"

// Row is one parsed metrics row: a metric (Namespace, MetricName,
// Dimensions) or an expression (Options.Expression).
type Row struct {
	Namespace  string
	MetricName string
	// Dimensions are name/value pairs in the order of the row.
	Dimensions [][2]string
	Options    RenderOptions
}

// IsExpression reports whether the row is an expression.
func (r Row) IsExpression() bool { return r.Namespace == "" && r.Options.Expression != "" }

// ParseMetricProps parses the properties of a metric widget.
func ParseMetricProps(raw json.RawMessage) (*MetricProps, error) {
	var p MetricProps
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// Rows parses the metrics rows, expanding the "." (same value as the
// previous row) and "..." (all remaining values of the previous row)
// shorthands.
func (p *MetricProps) Rows() ([]Row, error) {
	rows := make([]Row, 0, len(p.Metrics))
	var prev []string
	for i, raw := range p.Metrics {
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil, fmt.Errorf("metrics[%d] must be an array", i)
		}
		var strs []string
		var opts RenderOptions
		for j, it := range items {
			var s string
			if err := json.Unmarshal(it, &s); err == nil {
				strs = append(strs, s)
				continue
			}
			if j != len(items)-1 {
				return nil, fmt.Errorf("metrics[%d][%d]: the rendering properties must be the last item", i, j)
			}
			if err := json.Unmarshal(it, &opts); err != nil {
				return nil, fmt.Errorf("metrics[%d]: %v", i, err)
			}
		}
		strs = expandShorthand(strs, prev)
		row := Row{Options: opts}
		if len(strs) > 0 {
			if len(strs) < 2 {
				return nil, fmt.Errorf("metrics[%d] must start with a namespace and a metric name", i)
			}
			row.Namespace, row.MetricName = strs[0], strs[1]
			for k := 2; k+1 < len(strs); k += 2 {
				row.Dimensions = append(row.Dimensions, [2]string{strs[k], strs[k+1]})
			}
			prev = strs
		} else if opts.Expression == "" {
			return nil, fmt.Errorf("metrics[%d] must be a metric or an expression", i)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func expandShorthand(strs, prev []string) []string {
	out := make([]string, 0, len(strs))
	for i, s := range strs {
		switch s {
		case "...":
			if len(out) < len(prev) {
				out = append(out, prev[len(out):]...)
			}
		case ".":
			if i < len(prev) {
				out = append(out, prev[i])
			} else {
				out = append(out, s)
			}
		default:
			out = append(out, s)
		}
	}
	return out
}

// ApplyVariables substitutes variable values into a body: "property"
// variables set the value of their dimension (or the region) in every
// metric row; "pattern" variables replace every match of their pattern in
// every string of the body (so they also apply to PromQL and SQL
// expressions). values maps a variable id to its value; variables without a
// value use their defaultValue.
func ApplyVariables(raw []byte, values map[string]string) ([]byte, error) {
	b, err := Parse(raw)
	if err != nil {
		return nil, err
	}
	if len(b.Variables) == 0 {
		return raw, nil
	}
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	root, _ := doc.(map[string]any)
	widgets, _ := root["widgets"].([]any)
	for _, v := range b.Variables {
		val, ok := values[v.ID]
		if !ok || val == "" {
			val = v.DefaultValue
		}
		if val == "" {
			continue
		}
		switch v.Type {
		case "property":
			for _, w := range widgets {
				applyProperty(w, v.Property, val)
			}
		case "pattern":
			re, err := regexp.Compile(v.Pattern)
			if err != nil {
				return nil, fmt.Errorf("variable %s: invalid pattern: %v", v.ID, err)
			}
			for i, w := range widgets {
				widgets[i] = replaceStrings(w, re, val)
			}
		}
	}
	return json.Marshal(doc)
}

func applyProperty(w any, property, value string) {
	wm, _ := w.(map[string]any)
	props, _ := wm["properties"].(map[string]any)
	if props == nil {
		return
	}
	if property == "region" {
		if _, ok := props["region"]; ok {
			props["region"] = value
		}
		return
	}
	rows, _ := props["metrics"].([]any)
	var prev []any
	for i, r := range rows {
		items, _ := r.([]any)
		// Expand the "." and "..." shorthands first, so a substituted value
		// is not copied from the original previous row.
		expanded := make([]any, 0, len(items))
		strs := 0
		for j, it := range items {
			s, isStr := it.(string)
			switch {
			case isStr && s == "...":
				for k := strs; k < len(prev); k++ {
					expanded = append(expanded, prev[k])
					strs++
				}
			case isStr && s == "." && j < len(prev):
				expanded = append(expanded, prev[j])
				strs++
			case isStr:
				expanded = append(expanded, it)
				strs++
			default:
				expanded = append(expanded, it)
			}
		}
		for k := 2; k+1 < strs; k += 2 {
			if name, _ := expanded[k].(string); name == property {
				expanded[k+1] = value
			}
		}
		rows[i] = expanded
		if strs > 0 {
			prev = expanded[:strs]
		}
	}
}

func replaceStrings(v any, re *regexp.Regexp, val string) any {
	switch t := v.(type) {
	case string:
		return re.ReplaceAllLiteralString(t, val)
	case []any:
		for i := range t {
			t[i] = replaceStrings(t[i], re, val)
		}
		return t
	case map[string]any:
		for k := range t {
			t[k] = replaceStrings(t[k], re, val)
		}
		return t
	}
	return v
}

// relativeRange matches the relative times of a dashboard ("-PT3H", "-P7D").
var relativeRange = regexp.MustCompile(`^-P(?:(\d+)W)?(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)S)?)?$`)

// ParseTime parses a dashboard time: an ISO 8601 relative duration
// ("-PT3H", "-P1D", "-PT15M") relative to now, or an absolute ISO 8601
// timestamp.
func ParseTime(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if m := relativeRange.FindStringSubmatch(strings.ToUpper(s)); m != nil && s != "-P" && s != "-PT" {
		var d time.Duration
		units := []time.Duration{7 * 24 * time.Hour, 24 * time.Hour, time.Hour, time.Minute, time.Second}
		for i, u := range units {
			if m[i+1] != "" {
				n, _ := strconv.Atoi(m[i+1])
				d += time.Duration(n) * u
			}
		}
		if d > 0 {
			return now.Add(-d), nil
		}
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05Z0700", "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid time %q: use an ISO 8601 timestamp or a relative duration such as -PT3H", s)
}
