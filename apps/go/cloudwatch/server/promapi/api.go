package promapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	cwmetrics "github.com/tguidoux/openaws/apps/go/cloudwatch/server/metrics"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/promql"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
)

// AccountFunc resolves the account of a request (or returns an error to reject it).
type AccountFunc func(r *http.Request) (string, error)

// API serves the Prometheus HTTP API.
type API struct {
	Engine  *cloudwatch.Engine
	PromQL  *promql.Engine
	Account AccountFunc
	Log     logger.LoggerInterface
	// Timeout bounds query evaluation (default 2m).
	Timeout time.Duration
	Version string
}

// Routes registers the API routes on mux.
func (a *API) Routes(mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/query", a.wrap("query", a.query))
	mux.HandleFunc("/api/v1/query_range", a.wrap("query_range", a.queryRange))
	mux.HandleFunc("/api/v1/series", a.wrap("series", a.series))
	mux.HandleFunc("/api/v1/labels", a.wrap("labels", a.labels))
	mux.HandleFunc("GET /api/v1/label/{name}/values", a.wrap("label_values", a.labelValues))
	mux.HandleFunc("GET /api/v1/metadata", a.wrap("metadata", a.metadata))
	mux.HandleFunc("GET /api/v1/status/buildinfo", a.wrap("buildinfo", func(_ *http.Request, _ string) (any, error) {
		return map[string]string{"version": "2.53.0", "revision": "opencloudwatch-" + a.Version, "branch": "", "goVersion": ""}, nil
	}))
	mux.HandleFunc("GET /api/v1/status/runtimeinfo", a.wrap("runtimeinfo", func(_ *http.Request, _ string) (any, error) {
		return map[string]any{"storageRetention": a.Engine.MaxRetention().String()}, nil
	}))
}

type apiError struct {
	typ    string
	status int
	err    error
}

func (e apiError) Error() string { return e.err.Error() }

func badData(format string, args ...any) error {
	return apiError{typ: "bad_data", status: http.StatusBadRequest, err: fmt.Errorf(format, args...)}
}

func (a *API) wrap(endpoint string, fn func(r *http.Request, account string) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		account, err := a.Account(r)
		if err != nil {
			cwmetrics.PromQueries.WithLabelValues(endpoint, "unauthorized").Inc()
			writeError(w, apiError{typ: "unauthorized", status: http.StatusUnauthorized, err: err})
			return
		}
		if err := r.ParseForm(); err != nil {
			writeError(w, apiError{typ: "bad_data", status: http.StatusBadRequest, err: err})
			return
		}
		data, err := fn(r, account)
		if err != nil {
			var ae apiError
			if !errors.As(err, &ae) {
				var bq promql.ErrBadQuery
				switch {
				case errors.As(err, &bq):
					ae = apiError{typ: "bad_data", status: http.StatusBadRequest, err: err}
				case errors.Is(err, context.DeadlineExceeded):
					ae = apiError{typ: "timeout", status: http.StatusServiceUnavailable, err: err}
				default:
					ae = apiError{typ: "execution", status: http.StatusUnprocessableEntity, err: err}
				}
			}
			cwmetrics.PromQueries.WithLabelValues(endpoint, "error").Inc()
			writeError(w, ae)
			return
		}
		cwmetrics.PromQueries.WithLabelValues(endpoint, "success").Inc()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": data})
	}
}

func writeError(w http.ResponseWriter, e apiError) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(e.status)
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "error", "errorType": e.typ, "error": e.err.Error()})
}

func parseTime(s string, def time.Time) (time.Time, error) {
	if s == "" {
		return def, nil
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		sec, frac := math.Modf(f)
		return time.Unix(int64(sec), int64(frac*1e9)).UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}
	return time.Time{}, badData("cannot parse %q to a valid timestamp", s)
}

func (a *API) ctx(r *http.Request) (context.Context, context.CancelFunc) {
	to := a.Timeout
	if to <= 0 {
		to = 2 * time.Minute
	}
	if s := r.Form.Get("timeout"); s != "" {
		if d, err := promql.ParseDuration(s); err == nil && d < to {
			to = d
		}
	}
	return context.WithTimeout(r.Context(), to)
}

func (a *API) query(r *http.Request, account string) (any, error) {
	ts, err := parseTime(r.Form.Get("time"), time.Now())
	if err != nil {
		return nil, err
	}
	q := r.Form.Get("query")
	if q == "" {
		return nil, badData("missing query")
	}
	ctx, cancel := a.ctx(r)
	defer cancel()
	res, err := a.PromQL.InstantQuery(ctx, storage{a.Engine, account}, q, ts)
	if err != nil {
		return nil, err
	}
	return encodeResult(res), nil
}

func (a *API) queryRange(r *http.Request, account string) (any, error) {
	start, err := parseTime(r.Form.Get("start"), time.Time{})
	if err != nil {
		return nil, err
	}
	end, err := parseTime(r.Form.Get("end"), time.Time{})
	if err != nil {
		return nil, err
	}
	if start.IsZero() || end.IsZero() {
		return nil, badData("start and end are required")
	}
	step, err := promql.ParseDuration(r.Form.Get("step"))
	if err != nil {
		return nil, badData("cannot parse step %q", r.Form.Get("step"))
	}
	q := r.Form.Get("query")
	if q == "" {
		return nil, badData("missing query")
	}
	ctx, cancel := a.ctx(r)
	defer cancel()
	res, err := a.PromQL.RangeQuery(ctx, storage{a.Engine, account}, q, start, end, step)
	if err != nil {
		return nil, err
	}
	return encodeResult(res), nil
}

// selectorRange parses match[] and the optional start/end of the metadata endpoints.
func selectorRange(r *http.Request, required bool) ([][]*promql.Matcher, int64, int64, error) {
	var sets [][]*promql.Matcher
	for _, m := range r.Form["match[]"] {
		ms, err := promql.ParseSelector(m)
		if err != nil {
			return nil, 0, 0, badData("invalid match[] %q: %v", m, err)
		}
		sets = append(sets, ms)
	}
	if required && len(sets) == 0 {
		return nil, 0, 0, badData("no match[] parameter provided")
	}
	if len(sets) == 0 {
		sets = [][]*promql.Matcher{nil}
	}
	start, err := parseTime(r.Form.Get("start"), time.Time{})
	if err != nil {
		return nil, 0, 0, err
	}
	end, err := parseTime(r.Form.Get("end"), time.Time{})
	if err != nil {
		return nil, 0, 0, err
	}
	var mint, maxt int64
	if !start.IsZero() {
		mint = start.UnixMilli()
		maxt = math.MaxInt64
	}
	if !end.IsZero() {
		maxt = end.UnixMilli()
		if mint == 0 {
			mint = 1
		}
	}
	return sets, mint, maxt, nil
}

func (a *API) matchingLabels(r *http.Request, account string, required bool) ([]promql.Labels, error) {
	sets, mint, maxt, err := selectorRange(r, required)
	if err != nil {
		return nil, err
	}
	st := storage{a.Engine, account}
	seen := map[string]bool{}
	var out []promql.Labels
	for _, ms := range sets {
		_, labels, err := st.matching(ms, mint, maxt)
		if err != nil {
			return nil, err
		}
		for _, ls := range labels {
			if k := ls.Key(); !seen[k] {
				seen[k] = true
				out = append(out, ls)
			}
		}
	}
	return out, nil
}

func (a *API) series(r *http.Request, account string) (any, error) {
	labels, err := a.matchingLabels(r, account, true)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]string, 0, len(labels))
	for _, ls := range labels {
		out = append(out, ls.Map())
	}
	return limit(r, out), nil
}

func (a *API) labels(r *http.Request, account string) (any, error) {
	labels, err := a.matchingLabels(r, account, false)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, ls := range labels {
		for _, l := range ls {
			names[l.Name] = true
		}
	}
	return limit(r, sortedKeys(names)), nil
}

func (a *API) labelValues(r *http.Request, account string) (any, error) {
	name := r.PathValue("name")
	labels, err := a.matchingLabels(r, account, false)
	if err != nil {
		return nil, err
	}
	values := map[string]bool{}
	for _, ls := range labels {
		if v := ls.Get(name); v != "" {
			values[v] = true
		}
	}
	return limit(r, sortedKeys(values)), nil
}

func (a *API) metadata(r *http.Request, account string) (any, error) {
	all, err := a.Engine.AllSeries(account)
	if err != nil {
		return nil, err
	}
	out := map[string][]map[string]string{}
	for _, s := range all {
		name := promql.SanitizeMetricName(s.Metric.MetricName)
		if metric := r.Form.Get("metric"); metric != "" && metric != name {
			continue
		}
		if _, ok := out[name]; ok {
			continue
		}
		typ := "gauge"
		if s.Kind == "counter" {
			typ = "counter"
		}
		out[name] = []map[string]string{{"type": typ, "help": s.Metric.Namespace + " " + s.Metric.MetricName, "unit": s.Unit}}
	}
	return out, nil
}

func limit[T any](r *http.Request, s []T) []T {
	if n, err := strconv.Atoi(r.Form.Get("limit")); err == nil && n > 0 && n < len(s) {
		return s[:n]
	}
	return s
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ---- result encoding (Prometheus JSON format) ----

func formatValue(v float64) string {
	switch {
	case math.IsNaN(v):
		return "NaN"
	case math.IsInf(v, 1):
		return "+Inf"
	case math.IsInf(v, -1):
		return "-Inf"
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func pair(p promql.Point) []any {
	return []any{float64(p.T) / 1000, formatValue(p.V)}
}

func encodeResult(r promql.Result) map[string]any {
	switch r.Type {
	case promql.ValueScalar:
		return map[string]any{"resultType": "scalar", "result": pair(r.Scalar)}
	case promql.ValueString:
		return map[string]any{"resultType": "string", "result": []any{float64(r.Scalar.T) / 1000, r.String}}
	case promql.ValueVector:
		out := make([]map[string]any, 0, len(r.Vector))
		for _, s := range r.Vector {
			out = append(out, map[string]any{"metric": labelMap(s.Labels), "value": pair(s.Points[0])})
		}
		return map[string]any{"resultType": "vector", "result": out}
	}
	out := make([]map[string]any, 0, len(r.Matrix))
	for _, s := range r.Matrix {
		vals := make([][]any, 0, len(s.Points))
		for _, p := range s.Points {
			vals = append(vals, pair(p))
		}
		out = append(out, map[string]any{"metric": labelMap(s.Labels), "values": vals})
	}
	return map[string]any{"resultType": "matrix", "result": out}
}

func labelMap(ls promql.Labels) map[string]string {
	m := ls.Map()
	if m == nil {
		m = map[string]string{}
	}
	return m
}

// IsPromAPIPath reports whether a path belongs to the Prometheus query API.
func IsPromAPIPath(p string) bool {
	return strings.HasPrefix(p, "/api/v1/query") || p == "/api/v1/series" || p == "/api/v1/labels" ||
		strings.HasPrefix(p, "/api/v1/label/") || p == "/api/v1/metadata" || strings.HasPrefix(p, "/api/v1/status/")
}
