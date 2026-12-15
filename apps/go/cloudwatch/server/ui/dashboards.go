package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/dashboard"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/dashboard/builtin"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/insights"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/metricmath"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

// maxWidgetRequest bounds the body of a widget query or a dashboard save.
const maxWidgetRequest = cloudwatch.MaxDashboardBodyBytes + 64<<10

// dashboardRoutes registers the dashboard pages and their JSON API.
func (s *server) dashboardRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /dashboards", s.dashboards)
	mux.HandleFunc("POST /dashboards", s.createDashboard)
	mux.HandleFunc("GET /dashboards/{name}", s.dashboardPage)
	mux.HandleFunc("POST /dashboards/bulk", s.bulkDashboards)
	mux.HandleFunc("POST /dashboards/{name}/delete", s.deleteDashboard)
	mux.HandleFunc("POST /dashboards/{name}/clone", s.cloneDashboard)
	mux.HandleFunc("POST /dashboards-add-metric", s.addMetricToDashboard)

	mux.HandleFunc("GET /api/dashboards/{name}", s.apiGetDashboard)
	mux.HandleFunc("PUT /api/dashboards/{name}", s.apiPutDashboard)
	mux.HandleFunc("POST /api/dashboards/validate", s.apiValidateDashboard)
	mux.HandleFunc("POST /api/dashboards/terraform", s.apiTerraform)
	mux.HandleFunc("POST /api/widgets/data", s.apiWidgetData)
	mux.HandleFunc("GET /api/catalog/namespaces", s.apiNamespaces)
	mux.HandleFunc("GET /api/catalog/metrics", s.apiMetricNames)
	mux.HandleFunc("GET /api/catalog/dimensions", s.apiDimensions)
	mux.HandleFunc("GET /api/dashboards/{name}/shares", s.apiListShares)
	mux.HandleFunc("POST /api/dashboards/{name}/shares", s.apiCreateShare)
	mux.HandleFunc("DELETE /api/dashboards/{name}/shares/{id}", s.apiRevokeShare)
}

// ---- authorization ----

// authorize checks one CloudWatch action on resources for the principal
// signed in to the UI (OpenIAM); without OpenIAM every signed-in user may.
func (s *server) authorize(r *http.Request, action string, resources ...string) error {
	if s.opts.IAM == nil {
		return nil
	}
	res := make([]iamauth.Resource, 0, len(resources))
	for _, arn := range resources {
		res = append(res, iamauth.Resource{ARN: arn})
	}
	return s.opts.IAM.AuthorizeUI(r, s.opts.Region, "monitoring", action, res)
}

func (s *server) canEdit(r *http.Request, account, name string) bool {
	return s.authorize(r, "PutDashboard", cloudwatch.DashboardARN(account, name)) == nil
}

// ---- list ----

type dashboardRow struct {
	Name         string
	Title        string
	Description  string
	CreatedBy    string
	LastModified string
	Size         int64
	Builtin      bool
	// CloneName is the default name of a clone.
	CloneName string
}

func (s *server) dashboards(w http.ResponseWriter, r *http.Request) {
	account, accounts := s.account(r)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	p := &page{Page: &sharedui.Page{Title: "Dashboards", Nav: "dashboards"}, Account: account, Accounts: accounts}
	if err := s.authorize(r, "ListDashboards", cloudwatch.DashboardARN(account, "*")); err != nil {
		p.Error = "You are not allowed to list dashboards: " + sharedui.MessageOf(err)
		p.Data = map[string]any{"Dashboards": []dashboardRow{}, "Builtin": []dashboardRow{}, "Filter": q}
		s.render(w, "dashboards.html", p)
		return
	}
	var rows []dashboardRow
	token := ""
	for {
		list, next, err := s.opts.Engine.ListDashboards(account, "", token, 0)
		if err != nil {
			p.Error = sharedui.MessageOf(err)
			break
		}
		for _, d := range list {
			if q != "" && !strings.Contains(strings.ToLower(d.Name+" "+d.CreatedBy), strings.ToLower(q)) {
				continue
			}
			rows = append(rows, dashboardRow{Name: d.Name, CreatedBy: orDash(d.CreatedBy), LastModified: ago(d.LastModified), Size: d.Size(),
				CloneName: d.Name + "-copy"})
		}
		if next == "" {
			break
		}
		token = next
	}
	var builtins []dashboardRow
	for _, b := range builtin.All() {
		if q != "" && !strings.Contains(strings.ToLower(b.Name+" "+b.Title), strings.ToLower(q)) {
			continue
		}
		builtins = append(builtins, dashboardRow{Name: b.Name, Title: b.Title, Description: b.Description, Builtin: true,
			CloneName: strings.TrimPrefix(b.Name, "builtin-")})
	}
	p.Success = r.URL.Query().Get("ok")
	if e := r.URL.Query().Get("error"); e != "" {
		p.Error = e
	}
	p.Data = map[string]any{"Dashboards": rows, "Builtin": builtins, "Filter": q,
		"CanCreate": s.authorize(r, "PutDashboard", cloudwatch.DashboardARN(account, "*")) == nil}
	s.render(w, "dashboards.html", p)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// emptyDashboardBody is the body of a new dashboard.
const emptyDashboardBody = `{"start":"-PT3H","periodOverride":"auto","widgets":[]}`

func (s *server) redirectDashboards(w http.ResponseWriter, r *http.Request, account, key, msg string) {
	v := url.Values{}
	v.Set("account", account)
	v.Set(key, msg)
	http.Redirect(w, r, "/dashboards?"+v.Encode(), http.StatusSeeOther)
}

func dashboardURL(account, name string) string {
	return "/dashboards/" + url.PathEscape(name) + "?account=" + url.QueryEscape(account)
}

func (s *server) createDashboard(w http.ResponseWriter, r *http.Request) {
	account, _ := s.account(r)
	name := strings.TrimSpace(r.FormValue("name"))
	if err := s.authorize(r, "PutDashboard", cloudwatch.DashboardARN(account, name)); err != nil {
		s.redirectDashboards(w, r, account, "error", "Not allowed: "+sharedui.MessageOf(err))
		return
	}
	if _, err := s.opts.Engine.GetDashboard(account, name); err == nil {
		s.redirectDashboards(w, r, account, "error", fmt.Sprintf("A dashboard named %s already exists.", name))
		return
	}
	if _, err := s.opts.Engine.PutDashboard(account, name, []byte(emptyDashboardBody), principalName(r)); err != nil {
		s.redirectDashboards(w, r, account, "error", dashboardErrorText(err))
		return
	}
	http.Redirect(w, r, dashboardURL(account, name)+"&edit=1", http.StatusSeeOther)
}

func (s *server) deleteDashboard(w http.ResponseWriter, r *http.Request) {
	account, _ := s.account(r)
	name := r.PathValue("name")
	if err := s.authorize(r, "DeleteDashboards", cloudwatch.DashboardARN(account, name)); err != nil {
		s.redirectDashboards(w, r, account, "error", "Not allowed: "+sharedui.MessageOf(err))
		return
	}
	if err := s.opts.Engine.DeleteDashboards(account, []string{name}); err != nil {
		s.redirectDashboards(w, r, account, "error", dashboardErrorText(err))
		return
	}
	s.redirectDashboards(w, r, account, "ok", "Dashboard "+name+" deleted.")
}

// bulkDashboards deletes the dashboards selected on the dashboards page.
// The selection is authorized as a whole, then deleted in one call.
func (s *server) bulkDashboards(w http.ResponseWriter, r *http.Request) {
	account, _ := s.account(r)
	sel, err := sharedui.ParseBulk(r)
	if err != nil {
		s.redirectDashboards(w, r, account, "error", sharedui.MessageOf(err))
		return
	}
	if sel.Action != "delete" {
		s.redirectDashboards(w, r, account, "error", "Unsupported action "+sel.Action)
		return
	}
	arns := make([]string, len(sel.IDs))
	for i, name := range sel.IDs {
		arns[i] = cloudwatch.DashboardARN(account, name)
	}
	if err := s.authorize(r, "DeleteDashboards", arns...); err != nil {
		s.redirectDashboards(w, r, account, "error", "Not allowed: "+sharedui.MessageOf(err))
		return
	}
	if err := s.opts.Engine.DeleteDashboards(account, sel.IDs); err != nil {
		s.redirectDashboards(w, r, account, "error", dashboardErrorText(err))
		return
	}
	s.redirectDashboards(w, r, account, "ok", fmt.Sprintf("%d dashboards deleted.", len(sel.IDs)))
}

func (s *server) cloneDashboard(w http.ResponseWriter, r *http.Request) {
	account, _ := s.account(r)
	name := r.PathValue("name")
	target := strings.TrimSpace(r.FormValue("target"))
	if err := s.authorize(r, "PutDashboard", cloudwatch.DashboardARN(account, target)); err != nil {
		s.redirectDashboards(w, r, account, "error", "Not allowed: "+sharedui.MessageOf(err))
		return
	}
	body, _, err := s.loadDashboard(account, name)
	if err != nil {
		s.redirectDashboards(w, r, account, "error", dashboardErrorText(err))
		return
	}
	if _, err := s.opts.Engine.GetDashboard(account, target); err == nil {
		s.redirectDashboards(w, r, account, "error", fmt.Sprintf("A dashboard named %s already exists.", target))
		return
	}
	if _, err := s.opts.Engine.PutDashboard(account, target, body, principalName(r)); err != nil {
		s.redirectDashboards(w, r, account, "error", dashboardErrorText(err))
		return
	}
	http.Redirect(w, r, dashboardURL(account, target), http.StatusSeeOther)
}

// addMetricToDashboard appends a time series of one stored metric to a
// dashboard (created when missing): the metric page's "Add to dashboard".
func (s *server) addMetricToDashboard(w http.ResponseWriter, r *http.Request) {
	account, _ := s.account(r)
	name := strings.TrimSpace(r.FormValue("dashboard"))
	ser, err := s.opts.Engine.GetSeriesByID(account, r.FormValue("series"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.authorize(r, "PutDashboard", cloudwatch.DashboardARN(account, name)); err != nil {
		s.redirectDashboards(w, r, account, "error", "Not allowed: "+sharedui.MessageOf(err))
		return
	}
	stat := r.FormValue("stat")
	if _, err := model.ParseStat(stat); err != nil {
		stat = model.StatAverage
	}
	body := []byte(emptyDashboardBody)
	if d, err := s.opts.Engine.GetDashboard(account, name); err == nil {
		body = d.Body
	}
	row := []any{ser.Metric.Namespace, ser.Metric.MetricName}
	for _, d := range ser.Metric.Dimensions {
		row = append(row, d.Name, d.Value)
	}
	row = append(row, map[string]any{"stat": stat})
	widget := map[string]any{"type": "metric", "width": 12, "height": 6, "properties": map[string]any{
		"title": ser.Metric.MetricName, "view": "timeSeries", "region": s.opts.Region, "stat": stat, "period": 300,
		"metrics": []any{row},
	}}
	out, err := appendWidget(body, widget)
	if err == nil {
		_, err = s.opts.Engine.PutDashboard(account, name, out, principalName(r))
	}
	if err != nil {
		s.redirectDashboards(w, r, account, "error", dashboardErrorText(err))
		return
	}
	http.Redirect(w, r, dashboardURL(account, name), http.StatusSeeOther)
}

// appendWidget adds a widget below the existing ones, keeping every other
// member of the body.
func appendWidget(body []byte, widget map[string]any) ([]byte, error) {
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, err
	}
	widgets, _ := doc["widgets"].([]any)
	bottom := 0.0
	for _, w := range widgets {
		wm, _ := w.(map[string]any)
		y, _ := wm["y"].(float64)
		h, ok := wm["height"].(float64)
		if !ok {
			h = 6
		}
		if y+h > bottom {
			bottom = y + h
		}
	}
	widget["x"] = 0
	widget["y"] = int(bottom)
	doc["widgets"] = append(widgets, widget)
	return json.Marshal(doc)
}

// dashboardNames lists the dashboards of an account (for "Add to dashboard").
func (s *server) dashboardNames(account string) []string {
	var out []string
	token := ""
	for {
		list, next, err := s.opts.Engine.ListDashboards(account, "", token, 0)
		if err != nil {
			return out
		}
		for _, d := range list {
			out = append(out, d.Name)
		}
		if next == "" {
			return out
		}
		token = next
	}
}

// ---- view / editor ----

// loadDashboard returns the body of a dashboard or a built-in dashboard.
func (s *server) loadDashboard(account, name string) ([]byte, *cloudwatch.Dashboard, error) {
	if b, ok := builtin.Get(name); ok {
		return b.Body, nil, nil
	}
	d, err := s.opts.Engine.GetDashboard(account, name)
	if err != nil {
		return nil, nil, err
	}
	return d.Body, d, nil
}

func (s *server) dashboardPage(w http.ResponseWriter, r *http.Request) {
	account, accounts := s.account(r)
	name := r.PathValue("name")
	p := &page{Page: &sharedui.Page{Title: name, Nav: "dashboards", Crumbs: []sharedui.NavLink{{Href: "/dashboards?account=" + url.QueryEscape(account), Text: "Dashboards"}}},
		Account: account, Accounts: accounts}
	if err := s.authorize(r, "GetDashboard", cloudwatch.DashboardARN(account, name)); err != nil {
		p.Error = "You are not allowed to view this dashboard: " + sharedui.MessageOf(err)
		s.render(w, "dashboard.html", p)
		return
	}
	body, d, err := s.loadDashboard(account, name)
	var ae *cloudwatch.APIError
	if errors.As(err, &ae) && ae.Code == cloudwatch.CodeResourceNotFound {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		p.Error = sharedui.MessageOf(err)
		s.render(w, "dashboard.html", p)
		return
	}
	_, isBuiltin := builtin.Get(name)
	info := map[string]any{"name": name, "account": account, "builtin": isBuiltin,
		"canEdit": !isBuiltin && s.canEdit(r, account, name), "region": s.opts.Region,
		"promql": s.opts.PromQL != nil}
	if d != nil {
		info["createdBy"] = d.CreatedBy
		info["modifiedBy"] = d.ModifiedBy
		info["lastModified"] = d.LastModified.UTC().Format(time.RFC3339)
	}
	if b, ok := builtin.Get(name); ok {
		p.Title = b.Title
	}
	infoJSON, _ := json.Marshal(info)
	p.Data = map[string]any{"Name": name, "Body": string(body), "Info": string(infoJSON), "Builtin": isBuiltin}
	s.render(w, "dashboard.html", p)
}

func (s *server) apiGetDashboard(w http.ResponseWriter, r *http.Request) {
	account, _ := s.account(r)
	name := r.PathValue("name")
	if err := s.authorize(r, "GetDashboard", cloudwatch.DashboardARN(account, name)); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	body, _, err := s.loadDashboard(account, name)
	if err != nil {
		http.Error(w, dashboardErrorText(err), http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

// validationResponse is the JSON of a rejected save or a validation.
type validationResponse struct {
	OK       bool                          `json:"ok"`
	Error    string                        `json:"error,omitempty"`
	Messages []dashboardValidationMessages `json:"messages"`
}

type dashboardValidationMessages struct {
	DataPath string `json:"dataPath"`
	Message  string `json:"message"`
}

func toValidationResponse(msgs []cloudwatch.DashboardValidationMessage) validationResponse {
	out := validationResponse{OK: len(msgs) == 0, Messages: []dashboardValidationMessages{}}
	for _, m := range msgs {
		out.Messages = append(out.Messages, dashboardValidationMessages{DataPath: m.DataPath, Message: m.Message})
	}
	return out
}

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWidgetRequest))
	if err != nil {
		http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
		return nil, false
	}
	return b, true
}

func (s *server) apiPutDashboard(w http.ResponseWriter, r *http.Request) {
	account, _ := s.account(r)
	name := r.PathValue("name")
	if _, ok := builtin.Get(name); ok {
		http.Error(w, "built-in dashboards are read-only: clone it to edit", http.StatusForbidden)
		return
	}
	if err := s.authorize(r, "PutDashboard", cloudwatch.DashboardARN(account, name)); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	body, ok := readBody(w, r)
	if !ok {
		return
	}
	_, err := s.opts.Engine.PutDashboard(account, name, body, principalName(r))
	var ve *cloudwatch.DashboardValidationError
	switch {
	case errors.As(err, &ve):
		w.WriteHeader(http.StatusBadRequest)
		sharedui.WriteJSON(w, toValidationResponse(ve.Messages))
		return
	case err != nil:
		w.WriteHeader(http.StatusBadRequest)
		sharedui.WriteJSON(w, validationResponse{Error: dashboardErrorText(err), Messages: []dashboardValidationMessages{}})
		return
	}
	sharedui.WriteJSON(w, validationResponse{OK: true, Messages: []dashboardValidationMessages{}})
}

func (s *server) apiValidateDashboard(w http.ResponseWriter, r *http.Request) {
	body, ok := readBody(w, r)
	if !ok {
		return
	}
	sharedui.WriteJSON(w, toValidationResponse(cloudwatch.ValidateDashboardBody(body)))
}

func (s *server) apiTerraform(w http.ResponseWriter, r *http.Request) {
	body, ok := readBody(w, r)
	if !ok {
		return
	}
	name := r.URL.Query().Get("name")
	if b, isBuiltin := builtin.Get(name); isBuiltin {
		name = strings.TrimPrefix(b.Name, "builtin-")
	}
	hcl, err := dashboard.Terraform(name, body)
	if err != nil {
		http.Error(w, "invalid dashboard body: "+err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, hcl)
}

// ---- widget data ----

// widgetRequest is the body of POST /api/widgets/data: one widget, the
// dashboard's variables and their values, and the dashboard time range.
type widgetRequest struct {
	Widget         json.RawMessage      `json:"widget"`
	Variables      []dashboard.Variable `json:"variables,omitempty"`
	Values         map[string]string    `json:"values,omitempty"`
	Start          string               `json:"start"`
	End            string               `json:"end,omitempty"`
	PeriodOverride string               `json:"periodOverride,omitempty"`
}

func (s *server) apiWidgetData(w http.ResponseWriter, r *http.Request) {
	account, _ := s.account(r)
	raw, ok := readBody(w, r)
	if !ok {
		return
	}
	var req widgetRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		http.Error(w, "invalid request: "+err.Error(), http.StatusBadRequest)
		return
	}
	// Widgets read metrics: the viewer needs GetMetricData, like the API
	// and the Prometheus query API.
	if err := s.authorize(r, "GetMetricData"); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	out, status, err := s.evalWidget(r.Context(), account, req)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	sharedui.WriteJSON(w, out)
}

// evalWidget applies the variables to a widget and evaluates it.
func (s *server) evalWidget(ctx context.Context, account string, req widgetRequest) (any, int, error) {
	doc := map[string]any{"widgets": []json.RawMessage{req.Widget}}
	if len(req.Variables) > 0 {
		doc["variables"] = req.Variables
	}
	body, _ := json.Marshal(doc)
	body, err := dashboard.ApplyVariables(body, req.Values)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	b, err := dashboard.Parse(body)
	if err != nil || len(b.Widgets) != 1 {
		return nil, http.StatusBadRequest, fmt.Errorf("invalid widget")
	}
	now := time.Now()
	rg := dashboard.Range{PeriodOverride: req.PeriodOverride, End: now}
	if req.Start == "" {
		req.Start = "-PT3H"
	}
	if rg.Start, err = dashboard.ParseTime(req.Start, now); err != nil {
		return nil, http.StatusBadRequest, err
	}
	if req.End != "" {
		if rg.End, err = dashboard.ParseTime(req.End, now); err != nil {
			return nil, http.StatusBadRequest, err
		}
	}
	wd := b.Widgets[0]
	switch wd.Type {
	case "metric":
		return s.evalMetricWidget(ctx, account, wd.Properties, rg)
	case "alarm":
		return s.evalAlarmWidget(account, wd.Properties)
	case "explorer":
		return s.evalExplorerWidget(ctx, account, wd.Properties, rg)
	}
	return map[string]any{}, http.StatusOK, nil
}

type alarmMarker struct {
	Alarm     string   `json:"alarm"`
	State     string   `json:"state"`
	Threshold *float64 `json:"threshold,omitempty"`
}

type alarmTransition struct {
	T     int64  `json:"t"`
	Alarm string `json:"alarm"`
	State string `json:"state"`
}

type metricWidgetData struct {
	*dashboard.WidgetResult
	Alarms      []alarmMarker     `json:"alarms,omitempty"`
	Transitions []alarmTransition `json:"transitions,omitempty"`
}

func (s *server) evaluator() *dashboard.Evaluator {
	return &dashboard.Evaluator{Engine: s.opts.Engine, PromQL: s.opts.PromQL}
}

func (s *server) evalMetricWidget(ctx context.Context, account string, raw json.RawMessage, rg dashboard.Range) (any, int, error) {
	props, err := dashboard.ParseMetricProps(raw)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	res, err := s.evaluator().Metric(ctx, account, props, rg)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	out := metricWidgetData{WidgetResult: res}
	out.Alarms, out.Transitions = s.alarmAnnotations(account, props, time.Unix(res.Start, 0), time.Unix(res.End, 0))
	return out, http.StatusOK, nil
}

// alarmAnnotations returns the alarms of a metric widget (annotations.alarms
// and the alarms on its metric rows) and their state changes in the range.
func (s *server) alarmAnnotations(account string, props *dashboard.MetricProps, start, end time.Time) ([]alarmMarker, []alarmTransition) {
	names := map[string]bool{}
	if props.Annotations != nil {
		for _, arn := range props.Annotations.Alarms {
			if acct, name, err := s.opts.Engine.ParseAlarmARN(arn); err == nil && acct == account {
				names[name] = true
			}
		}
	}
	if rows, err := props.Rows(); err == nil {
		for _, row := range rows {
			if row.IsExpression() {
				continue
			}
			dims := make([]model.Dimension, 0, len(row.Dimensions))
			for _, d := range row.Dimensions {
				dims = append(dims, model.Dimension{Name: d[0], Value: d[1]})
			}
			alarms, _ := s.opts.Engine.AlarmsForMetric(account, row.Namespace, row.MetricName, dims, "", "", 0, "")
			for _, a := range alarms {
				names[a.Name] = true
			}
		}
	}
	var markers []alarmMarker
	var transitions []alarmTransition
	sorted := make([]string, 0, len(names))
	for n := range names {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)
	for _, n := range sorted {
		a, err := s.opts.Engine.GetAlarm(account, n)
		if err != nil {
			continue
		}
		markers = append(markers, alarmMarker{Alarm: a.Name, State: a.StateValue, Threshold: a.Threshold})
		items, _, err := s.opts.Engine.DescribeAlarmHistory(account, cloudwatch.HistoryFilter{AlarmName: n, Type: cloudwatch.HistoryStateUpdate,
			Start: start, End: end, Ascending: true}, "", 100)
		if err != nil {
			continue
		}
		for _, it := range items {
			var data struct {
				NewState struct {
					StateValue string `json:"stateValue"`
				} `json:"newState"`
			}
			_ = json.Unmarshal([]byte(it.HistoryData), &data)
			transitions = append(transitions, alarmTransition{T: it.Timestamp.Unix(), Alarm: n, State: data.NewState.StateValue})
		}
	}
	return markers, transitions
}

type alarmWidgetRow struct {
	Name   string `json:"name"`
	ARN    string `json:"arn"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
	Found  bool   `json:"found"`
}

func (s *server) evalAlarmWidget(account string, raw json.RawMessage) (any, int, error) {
	var props struct {
		Alarms []string `json:"alarms"`
	}
	if err := json.Unmarshal(raw, &props); err != nil {
		return nil, http.StatusBadRequest, err
	}
	rows := make([]alarmWidgetRow, 0, len(props.Alarms))
	for _, arn := range props.Alarms {
		row := alarmWidgetRow{ARN: arn, Name: arn}
		if acct, name, err := s.opts.Engine.ParseAlarmARN(arn); err == nil && acct == account {
			row.Name = name
			if a, err := s.opts.Engine.GetAlarm(account, name); err == nil {
				row.State, row.Reason, row.Found = a.StateValue, a.StateReason, true
			}
		}
		rows = append(rows, row)
	}
	return map[string]any{"alarms": rows}, http.StatusOK, nil
}

// explorerProps are the properties of an explorer widget: one graph per
// value of splitBy for each metric, filtered by labels (dimensions).
type explorerProps struct {
	Metrics []struct {
		MetricName   string `json:"metricName"`
		Namespace    string `json:"namespace,omitempty"`
		ResourceType string `json:"resourceType,omitempty"`
		Stat         string `json:"stat,omitempty"`
	} `json:"metrics"`
	Labels []struct {
		Key   string `json:"key"`
		Value string `json:"value,omitempty"`
	} `json:"labels,omitempty"`
	SplitBy string `json:"splitBy,omitempty"`
	Period  int    `json:"period,omitempty"`
	Limit   int    `json:"limit,omitempty"`
}

var statFunctions = map[string]string{"Average": "AVG", "Sum": "SUM", "Minimum": "MIN", "Maximum": "MAX", "SampleCount": "COUNT"}

// evalExplorerWidget evaluates an explorer widget as one Metrics Insights
// query per metric, grouped by splitBy.
func (s *server) evalExplorerWidget(_ context.Context, account string, raw json.RawMessage, rg dashboard.Range) (any, int, error) {
	var props explorerProps
	if err := json.Unmarshal(raw, &props); err != nil {
		return nil, http.StatusBadRequest, err
	}
	period := dashboard.AutoPeriod(rg.Start, rg.End, time.Now())
	if props.Period > 0 && time.Duration(props.Period)*time.Second > period {
		period = time.Duration(props.Period) * time.Second
	}
	type graph struct {
		Metric string                 `json:"metric"`
		Group  string                 `json:"group"`
		Series dashboard.SeriesResult `json:"series"`
	}
	graphs := []graph{}
	for _, m := range props.Metrics {
		ns := m.Namespace
		if ns == "" {
			ns = m.ResourceType
		}
		fn := statFunctions[m.Stat]
		if fn == "" {
			fn = "AVG"
		}
		q := &insights.Query{Function: fn, MetricName: m.MetricName, Namespace: ns, Limit: props.Limit}
		for _, l := range props.Labels {
			if l.Value != "" {
				q.Where = append(q.Where, insights.Condition{Key: l.Key, Op: "=", Value: l.Value})
			}
		}
		if props.SplitBy != "" {
			q.GroupBy = []string{props.SplitBy}
		}
		if q.Limit <= 0 || q.Limit > 50 {
			q.Limit = 50
		}
		series, err := s.opts.Engine.EvalInsights(account, q, rg.Start.Truncate(period), rg.End, period)
		if err != nil {
			return nil, http.StatusBadRequest, err
		}
		for _, ser := range series {
			graphs = append(graphs, graph{Metric: m.MetricName, Group: ser.Label, Series: toSeriesResult(m.MetricName, ser)})
		}
	}
	return map[string]any{"graphs": graphs, "period": int(period / time.Second)}, http.StatusOK, nil
}

func toSeriesResult(id string, s metricmath.Series) dashboard.SeriesResult {
	label := s.Label
	if label == "" {
		label = id
	}
	return dashboard.SeriesResult{ID: id, Label: label, Language: "sql", Timestamps: s.Times, Values: s.Values}
}

// ---- catalog (query builder autocomplete) ----

func (s *server) apiNamespaces(w http.ResponseWriter, r *http.Request) {
	account, _ := s.account(r)
	ns, err := s.opts.Engine.Namespaces(account)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	out := make([]string, 0, len(ns))
	for n := range ns {
		out = append(out, n)
	}
	sort.Strings(out)
	sharedui.WriteJSON(w, out)
}

const maxCatalogItems = 500

// apiMetricNames returns the metric names of a namespace (all namespaces
// when empty) containing q, as [{namespace, metricName}].
func (s *server) apiMetricNames(w http.ResponseWriter, r *http.Request) {
	account, _ := s.account(r)
	ns := r.URL.Query().Get("namespace")
	q := strings.ToLower(r.URL.Query().Get("q"))
	all, err := s.opts.Engine.AllSeries(account)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	type item struct {
		Namespace  string `json:"namespace"`
		MetricName string `json:"metricName"`
	}
	seen := map[item]bool{}
	out := []item{}
	for _, ser := range all {
		it := item{ser.Metric.Namespace, ser.Metric.MetricName}
		if seen[it] || (ns != "" && it.Namespace != ns) || (q != "" && !strings.Contains(strings.ToLower(it.MetricName), q)) {
			continue
		}
		seen[it] = true
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		return out[i].MetricName < out[j].MetricName
	})
	if len(out) > maxCatalogItems {
		out = out[:maxCatalogItems]
	}
	sharedui.WriteJSON(w, out)
}

// apiDimensions returns the dimension names and values of the series of a
// namespace (and metric, when set): {name: [values...]}.
func (s *server) apiDimensions(w http.ResponseWriter, r *http.Request) {
	account, _ := s.account(r)
	ns := r.URL.Query().Get("namespace")
	metric := r.URL.Query().Get("metric")
	all, err := s.opts.Engine.AllSeries(account)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	values := map[string]map[string]bool{}
	for _, ser := range all {
		if (ns != "" && ser.Metric.Namespace != ns) || (metric != "" && ser.Metric.MetricName != metric) {
			continue
		}
		for _, d := range ser.Metric.Dimensions {
			if values[d.Name] == nil {
				values[d.Name] = map[string]bool{}
			}
			values[d.Name][d.Value] = true
		}
	}
	out := map[string][]string{}
	for name, vs := range values {
		list := make([]string, 0, len(vs))
		for v := range vs {
			list = append(list, v)
		}
		sort.Strings(list)
		if len(list) > maxCatalogItems {
			list = list[:maxCatalogItems]
		}
		out[name] = list
	}
	sharedui.WriteJSON(w, out)
}

// ---- share links ----

type shareView struct {
	ID         string `json:"id"`
	CreatedBy  string `json:"createdBy,omitempty"`
	CreatedAt  string `json:"createdAt"`
	ExpiresAt  string `json:"expiresAt,omitempty"`
	Start      string `json:"start,omitempty"`
	End        string `json:"end,omitempty"`
	Accesses   int64  `json:"accesses"`
	LastAccess string `json:"lastAccess,omitempty"`
	URL        string `json:"url,omitempty"`
}

func toShareView(sh cloudwatch.DashboardShare) shareView {
	v := shareView{ID: sh.ID, CreatedBy: sh.CreatedBy, CreatedAt: sh.CreatedAt.Format(time.RFC3339), Start: sh.Start, End: sh.End, Accesses: sh.Accesses}
	if !sh.ExpiresAt.IsZero() {
		v.ExpiresAt = sh.ExpiresAt.Format(time.RFC3339)
	}
	if !sh.LastAccess.IsZero() {
		v.LastAccess = sh.LastAccess.Format(time.RFC3339)
	}
	return v
}

// Share links are created and revoked only by principals allowed
// cloudwatch:PutDashboard on the dashboard.
func (s *server) shareAllowed(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	account, _ := s.account(r)
	name := r.PathValue("name")
	if _, ok := builtin.Get(name); ok {
		http.Error(w, "built-in dashboards cannot be shared: clone it first", http.StatusBadRequest)
		return "", "", false
	}
	if err := s.authorize(r, "PutDashboard", cloudwatch.DashboardARN(account, name)); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return "", "", false
	}
	return account, name, true
}

func (s *server) apiListShares(w http.ResponseWriter, r *http.Request) {
	account, name, ok := s.shareAllowed(w, r)
	if !ok {
		return
	}
	shares, err := s.opts.Engine.DashboardShares(account, name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	out := make([]shareView, 0, len(shares))
	for _, sh := range shares {
		out = append(out, toShareView(sh))
	}
	sharedui.WriteJSON(w, out)
}

func (s *server) apiCreateShare(w http.ResponseWriter, r *http.Request) {
	account, name, ok := s.shareAllowed(w, r)
	if !ok {
		return
	}
	var in struct {
		ExpiresInHours int    `json:"expiresInHours"`
		Start          string `json:"start"`
		End            string `json:"end"`
	}
	raw, ok := readBody(w, r)
	if !ok {
		return
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		http.Error(w, "invalid request: "+err.Error(), http.StatusBadRequest)
		return
	}
	for _, t := range []string{in.Start, in.End} {
		if t != "" {
			if _, err := dashboard.ParseTime(t, time.Now()); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
	}
	var expires time.Time
	if in.ExpiresInHours > 0 {
		expires = time.Now().Add(time.Duration(in.ExpiresInHours) * time.Hour)
	}
	sh, token, err := s.opts.Engine.CreateDashboardShare(account, name, principalName(r), expires, in.Start, in.End)
	if err != nil {
		http.Error(w, dashboardErrorText(err), http.StatusBadRequest)
		return
	}
	s.opts.Log.Infof("dashboard share link %s created for %s/%s by %s", sh.ID, account, name, principalName(r))
	v := toShareView(*sh)
	v.URL = "/shared/" + token
	sharedui.WriteJSON(w, v)
}

func (s *server) apiRevokeShare(w http.ResponseWriter, r *http.Request) {
	account, name, ok := s.shareAllowed(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if err := s.opts.Engine.RevokeDashboardShare(account, name, id); err != nil {
		http.Error(w, dashboardErrorText(err), http.StatusNotFound)
		return
	}
	s.opts.Log.Infof("dashboard share link %s of %s/%s revoked by %s", id, account, name, principalName(r))
	w.WriteHeader(http.StatusNoContent)
}

// ---- helpers ----

func principalName(r *http.Request) string {
	if p, ok := sharedui.PrincipalFromContext(r.Context()); ok {
		return p.Name
	}
	return ""
}

func dashboardErrorText(err error) string {
	var ve *cloudwatch.DashboardValidationError
	if errors.As(err, &ve) {
		parts := make([]string, 0, len(ve.Messages))
		for _, m := range ve.Messages {
			parts = append(parts, strings.TrimSpace(m.DataPath+" "+m.Message))
		}
		return strings.Join(parts, "; ")
	}
	var ae *cloudwatch.APIError
	if errors.As(err, &ae) {
		return ae.Msg
	}
	return err.Error()
}

// ---- shared (public, read-only) view ----

// SharedHandler serves read-only share links without sign-in (register it
// with sharedui.Server.SetPublic("/shared/", ...)):
//
//	GET /shared/<token>                      the dashboard, read-only
//	GET /shared/<token>/widgets/<i>?start=&end=&var.<id>=   data of widget i
//
// A link only runs the queries of its dashboard's widgets; every access is
// logged and counted.
func SharedHandler(opts Options) http.Handler {
	s := &server{opts: opts}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /shared/{token}", s.sharedPage)
	mux.HandleFunc("GET /shared/{token}/widgets/{index}", s.sharedWidget)
	return mux
}

func (s *server) resolveShare(w http.ResponseWriter, r *http.Request) (*cloudwatch.DashboardShare, []byte, bool) {
	sh, err := s.opts.Engine.ResolveDashboardShare(r.PathValue("token"))
	if err != nil {
		s.opts.Log.Infof("dashboard share link rejected from %s: %v", r.RemoteAddr, err)
		http.Error(w, "This share link does not exist, was revoked or has expired.", http.StatusNotFound)
		return nil, nil, false
	}
	d, err := s.opts.Engine.GetDashboard(sh.Account, sh.Dashboard)
	if err != nil {
		http.Error(w, "The shared dashboard no longer exists.", http.StatusNotFound)
		return nil, nil, false
	}
	return sh, d.Body, true
}

func (s *server) sharedPage(w http.ResponseWriter, r *http.Request) {
	sh, body, ok := s.resolveShare(w, r)
	if !ok {
		return
	}
	s.opts.Log.Infof("dashboard share link %s of %s/%s viewed from %s", sh.ID, sh.Account, sh.Dashboard, r.RemoteAddr)
	info := map[string]any{"name": sh.Dashboard, "account": sh.Account, "builtin": false, "canEdit": false, "region": s.opts.Region,
		"share": r.PathValue("token"), "fixedStart": sh.Start, "fixedEnd": sh.End}
	infoJSON, _ := json.Marshal(info)
	p := &page{Page: &sharedui.Page{Title: sh.Dashboard}, Account: sh.Account}
	p.Data = map[string]any{"Name": sh.Dashboard, "Body": string(body), "Info": string(infoJSON), "Shared": true}
	p.Page.Base = sharedui.Base{ServiceName: "OpenCloudWatch", HideBuiltinLinks: true}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	if err := templates["dashboard.html"].ExecuteTemplate(w, "layout", p); err != nil {
		s.opts.Log.Errorf("template execution failed for shared dashboard: %v", err)
	}
}

func (s *server) sharedWidget(w http.ResponseWriter, r *http.Request) {
	sh, body, ok := s.resolveShare(w, r)
	if !ok {
		return
	}
	b, err := dashboard.Parse(body)
	if err != nil {
		http.Error(w, "invalid dashboard", http.StatusInternalServerError)
		return
	}
	var idx int
	if _, err := fmt.Sscanf(r.PathValue("index"), "%d", &idx); err != nil || idx < 0 || idx >= len(b.Widgets) {
		http.NotFound(w, r)
		return
	}
	widget, _ := json.Marshal(b.Widgets[idx])
	q := r.URL.Query()
	req := widgetRequest{Widget: widget, Variables: b.Variables, Values: map[string]string{},
		Start: q.Get("start"), End: q.Get("end"), PeriodOverride: b.PeriodOverride}
	for k, v := range q {
		if id, ok := strings.CutPrefix(k, "var."); ok && len(v) > 0 {
			req.Values[id] = v[0]
		}
	}
	if sh.Start != "" {
		req.Start, req.End = sh.Start, sh.End
	}
	w.Header().Set("Cache-Control", "no-store")
	out, status, err := s.evalWidget(r.Context(), sh.Account, req)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	sharedui.WriteJSON(w, out)
}
