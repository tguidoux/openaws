package ui

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/promql"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

type namespaceRow struct {
	Name    string
	Metrics int
	Series  int
	Last    string
}

func (s *server) index(w http.ResponseWriter, r *http.Request) {
	account, accounts := s.account(r)
	p := &page{Page: &sharedui.Page{Title: "Namespaces", Nav: "home"}, Account: account, Accounts: accounts}
	all, err := s.opts.Engine.AllSeries(account)
	if err != nil {
		p.Error = err.Error()
	}
	byNS := map[string]*namespaceRow{}
	names := map[string]map[string]bool{}
	last := map[string]time.Time{}
	for _, ser := range all {
		ns := ser.Metric.Namespace
		row := byNS[ns]
		if row == nil {
			row = &namespaceRow{Name: ns}
			byNS[ns] = row
			names[ns] = map[string]bool{}
		}
		row.Series++
		names[ns][ser.Metric.MetricName] = true
		if ser.LastSeen.After(last[ns]) {
			last[ns] = ser.LastSeen
		}
	}
	rows := make([]namespaceRow, 0, len(byNS))
	for ns, row := range byNS {
		row.Metrics = len(names[ns])
		row.Last = ago(last[ns])
		rows = append(rows, *row)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	p.Data = map[string]any{"Namespaces": rows, "Total": len(all), "Endpoint": s.opts.EndpointURL, "Region": s.opts.Region}
	s.render(w, "index.html", p)
}

type seriesRow struct {
	ID         string
	MetricName string
	Dimensions DimensionChips
	Unit       string
	Kind       string
	Last       string
}

const maxNamespaceRows = 1000

func (s *server) namespace(w http.ResponseWriter, r *http.Request) {
	account, accounts := s.account(r)
	ns := r.PathValue("ns")
	filter := strings.TrimSpace(r.URL.Query().Get("q"))
	p := &page{Page: &sharedui.Page{Title: ns, Nav: "home", Crumbs: []sharedui.NavLink{{Href: "/", Text: "Namespaces"}}}, Account: account, Accounts: accounts}
	all, err := s.opts.Engine.AllSeries(account)
	if err != nil {
		p.Error = err.Error()
	}
	cloudwatch.SortSeries(all)
	rows := []seriesRow{}
	truncated := false
	for _, ser := range all {
		if ser.Metric.Namespace != ns {
			continue
		}
		if !matchesFilter(ser.Metric.MetricName, ser.Metric.Dimensions, filter) {
			continue
		}
		if len(rows) >= maxNamespaceRows {
			truncated = true
			break
		}
		rows = append(rows, seriesRow{ID: ser.ID, MetricName: ser.Metric.MetricName,
			Dimensions: NewDimensionChips(ser.Metric.Dimensions, account, ns, filter),
			Unit:       orNone(ser.Unit), Kind: kindLabel(ser.Kind), Last: ago(ser.LastSeen)})
	}
	p.Data = map[string]any{"Namespace": ns, "Series": rows, "Filter": filter, "Truncated": truncated, "Max": maxNamespaceRows}
	s.render(w, "namespace.html", p)
}

// chartRanges are the ranges offered on the metric page with their default period.
var chartRanges = []struct {
	Key    string
	Range  time.Duration
	Period time.Duration
}{
	{"15m", 15 * time.Minute, 10 * time.Second},
	{"1h", time.Hour, time.Minute},
	{"3h", 3 * time.Hour, time.Minute},
	{"12h", 12 * time.Hour, 5 * time.Minute},
	{"1d", 24 * time.Hour, 5 * time.Minute},
	{"7d", 7 * 24 * time.Hour, time.Hour},
	{"30d", 30 * 24 * time.Hour, 3 * time.Hour},
}

func (s *server) series(w http.ResponseWriter, r *http.Request) {
	account, accounts := s.account(r)
	ser, err := s.opts.Engine.GetSeriesByID(account, r.PathValue("id"))
	if errors.Is(err, kv.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	p := &page{Page: &sharedui.Page{Title: "Metric", Nav: "home"}, Account: account, Accounts: accounts}
	if err != nil {
		p.Error = err.Error()
		s.render(w, "metric.html", p)
		return
	}
	p.Title = ser.Metric.MetricName
	p.Crumbs = []sharedui.NavLink{
		{Href: "/", Text: "Namespaces"},
		{Href: "/namespaces/" + url.PathEscape(ser.Metric.Namespace) + "?account=" + url.QueryEscape(account), Text: ser.Metric.Namespace},
	}
	keys := make([]string, len(chartRanges))
	for i, rg := range chartRanges {
		keys[i] = rg.Key
	}
	p.Data = map[string]any{
		"Series":     ser,
		"Dimensions": NewDimensionChips(ser.Metric.Dimensions, account, ser.Metric.Namespace, ""),
		"Unit":       orNone(ser.Unit),
		"Kind":       kindLabel(ser.Kind),
		"FirstSeen":  ser.FirstSeen.UTC().Format(time.RFC3339),
		"LastSeen":   ser.LastSeen.UTC().Format(time.RFC3339),
		"Ranges":     keys,
		"Stats":      []string{"Average", "Sum", "Minimum", "Maximum", "SampleCount", "p50", "p90", "p99"},
		"Dashboards": s.dashboardNames(account),
		"CLIExample": cliExample(ser.Metric, s.opts.EndpointURL),
		"PromQL":     promQLExample(ser),
	}
	s.render(w, "metric.html", p)
}

func (s *server) deleteSeries(w http.ResponseWriter, r *http.Request) {
	account, _ := s.account(r)
	ser, err := s.opts.Engine.GetSeriesByID(account, r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.opts.Engine.DeleteSeries(account, ser.ID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/namespaces/"+url.PathEscape(ser.Metric.Namespace)+"?account="+url.QueryEscape(account), http.StatusSeeOther)
}

// seriesData returns chart data as {timestamps: [unix s], values, stat, period, unit}.
func (s *server) seriesData(w http.ResponseWriter, r *http.Request) {
	account, _ := s.account(r)
	ser, err := s.opts.Engine.GetSeriesByID(account, r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	rg := chartRanges[1]
	for _, c := range chartRanges {
		if c.Key == r.URL.Query().Get("range") {
			rg = c
		}
	}
	period := rg.Period
	if v, err := strconv.Atoi(r.URL.Query().Get("period")); err == nil && v > 0 {
		period = time.Duration(v) * time.Second
	}
	statName := r.URL.Query().Get("stat")
	if statName == "" {
		statName = model.StatAverage
	}
	stat, err := model.ParseStat(statName)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	end := time.Now()
	buckets, err := s.opts.Engine.Query(account, ser.ID, end.Add(-rg.Range), end, period)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	ts := make([]int64, 0, len(buckets))
	vals := make([]float64, 0, len(buckets))
	for _, b := range buckets {
		if v, ok := stat.Compute(b.Agg); ok {
			ts = append(ts, b.Start.Unix())
			vals = append(vals, v)
		}
	}
	sharedui.WriteJSON(w, map[string]any{"timestamps": ts, "values": vals, "stat": statName,
		"period": int(period / time.Second), "unit": orNone(ser.Unit)})
}

func (s *server) intake(w http.ResponseWriter, r *http.Request) {
	account, accounts := s.account(r)
	endpoint := strings.TrimSuffix(s.opts.EndpointURL, "/")
	host := endpoint
	if u, err := url.Parse(endpoint); err == nil && u.Hostname() != "" {
		host = u.Hostname()
	}
	p := &page{Page: &sharedui.Page{Title: "Intake setup", Nav: "intake"}, Account: account, Accounts: accounts}
	p.Data = map[string]any{"Intakes": s.opts.Intakes, "Endpoint": endpoint, "Host": host, "Region": s.opts.Region}
	s.render(w, "intake.html", p)
}

// ---- helpers ----

func dimString(dims []model.Dimension) string {
	parts := make([]string, len(dims))
	for i, d := range dims {
		parts[i] = d.Name + "=" + d.Value
	}
	return strings.Join(parts, ", ")
}

func orNone(u string) string {
	if u == "" {
		return model.UnitNone
	}
	return u
}

func kindLabel(k string) string {
	if k == model.KindCounter {
		return "counter"
	}
	return "gauge"
}

func ago(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := time.Since(t).Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

func cliExample(m model.MetricID, endpoint string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "aws --endpoint-url %s cloudwatch get-metric-statistics \\\n  --namespace '%s' --metric-name '%s' \\\n", endpoint, m.Namespace, m.MetricName)
	if len(m.Dimensions) > 0 {
		b.WriteString("  --dimensions")
		for _, d := range m.Dimensions {
			fmt.Fprintf(&b, " 'Name=%s,Value=%s'", d.Name, d.Value)
		}
		b.WriteString(" \\\n")
	}
	b.WriteString("  --statistics Average Maximum --period 60 \\\n  --start-time \"$(date -u -v-1H +%FT%TZ 2>/dev/null || date -u -d '-1 hour' +%FT%TZ)\" --end-time \"$(date -u +%FT%TZ)\"")
	return b.String()
}

func promQLExample(s *model.Series) string {
	var parts []string
	parts = append(parts, fmt.Sprintf("%s=%q", model.PromNamespaceLabel, s.Metric.Namespace))
	for _, d := range s.Metric.Dimensions {
		parts = append(parts, fmt.Sprintf("%s=%q", promql.SanitizeLabelName(d.Name), d.Value))
	}
	sel := promql.SanitizeMetricName(s.Metric.MetricName) + "{" + strings.Join(parts, ", ") + "}"
	if s.Kind == model.KindCounter {
		return "rate(" + sel + "[5m])"
	}
	return sel
}
