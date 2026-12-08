package cloudwatch

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

const dashboardBucket = "cw_dashboards"

// Dashboard limits (CloudWatch quotas).
const (
	MaxDashboardNameLength = 255
	MaxDashboardWidgets    = 500
	MaxDashboardBodyBytes  = 1 << 20
	// DashboardGridColumns is the width of the dashboard grid.
	DashboardGridColumns = 24
	// ListDashboardsPageSize is the ListDashboards page size.
	ListDashboardsPageSize = 1000
)

// Dashboard is a CloudWatch dashboard. Body is stored and returned exactly as
// received, so Terraform (aws_cloudwatch_dashboard) sees no drift.
type Dashboard struct {
	Name         string    `json:"name"`
	Body         []byte    `json:"body"`
	LastModified time.Time `json:"lastModified"`
	// CreatedBy is the principal that created the dashboard (openaws extension).
	CreatedBy string `json:"createdBy,omitempty"`
	// ModifiedBy is the principal of the last PutDashboard (openaws extension).
	ModifiedBy string `json:"modifiedBy,omitempty"`
}

// Size is the size of the body in bytes (ListDashboards Size).
func (d Dashboard) Size() int64 { return int64(len(d.Body)) }

// DashboardValidationMessage is one PutDashboard validation message.
type DashboardValidationMessage struct {
	DataPath string
	Message  string
}

// DashboardValidationError is returned by PutDashboard for an invalid
// dashboard (CloudWatch InvalidParameterInput / DashboardInvalidInputError).
type DashboardValidationError struct {
	Messages []DashboardValidationMessage
}

func (e *DashboardValidationError) Error() string {
	parts := make([]string, len(e.Messages))
	for i, m := range e.Messages {
		parts[i] = m.DataPath + ": " + m.Message
	}
	return "invalid dashboard: " + strings.Join(parts, "; ")
}

// DashboardARN returns the ARN of a dashboard. Dashboards are global: the
// ARN has no region.
func DashboardARN(account, name string) string {
	return fmt.Sprintf("arn:aws:cloudwatch::%s:dashboard/%s", account, name)
}

func dashboardKey(account, name string) string { return account + "/" + url.PathEscape(name) }

// ValidDashboardName reports whether a dashboard name is valid: 1 to 255 of
// A-Z, a-z, 0-9, "-" and "_".
func ValidDashboardName(name string) bool {
	if name == "" || len(name) > MaxDashboardNameLength {
		return false
	}
	for _, c := range name {
		if !(c == '-' || c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

// ValidDashboardPrefix reports whether a ListDashboards prefix is valid: up
// to 255 of A-Z, a-z, 0-9, ".", "-" and "_".
func ValidDashboardPrefix(prefix string) bool {
	if len(prefix) > MaxDashboardNameLength {
		return false
	}
	for _, c := range prefix {
		if !(c == '-' || c == '_' || c == '.' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

// widgetTypes are the widget types of the dashboard body format.
var widgetTypes = map[string]bool{"metric": true, "text": true, "alarm": true, "explorer": true, "log": true, "custom": true}

// ValidateDashboardBody validates a body against the CloudWatch dashboard
// body structure. It returns the validation messages (nil when valid).
// Unknown properties (openaws extensions such as "queryLanguage") are
// accepted, so they round-trip unchanged.
func ValidateDashboardBody(body []byte) []DashboardValidationMessage {
	var msgs []DashboardValidationMessage
	add := func(path, format string, args ...any) {
		msgs = append(msgs, DashboardValidationMessage{DataPath: path, Message: fmt.Sprintf(format, args...)})
	}
	if len(body) > MaxDashboardBodyBytes {
		add("", "Dashboard body must be at most %d bytes", MaxDashboardBodyBytes)
		return msgs
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(body, &root); err != nil {
		add("", "Invalid JSON: %s", jsonErrorMessage(err))
		return msgs
	}
	if root == nil {
		add("", "Should be object")
		return msgs
	}
	rawWidgets, ok := root["widgets"]
	if !ok {
		add("", "Should have required property 'widgets'")
		return msgs
	}
	var widgets []json.RawMessage
	if err := json.Unmarshal(rawWidgets, &widgets); err != nil || widgets == nil {
		add("/widgets", "Should be array")
		return msgs
	}
	if len(widgets) > MaxDashboardWidgets {
		add("/widgets", "Should NOT have more than %d items", MaxDashboardWidgets)
	}
	for _, key := range []string{"start", "end"} {
		if raw, ok := root[key]; ok && !isJSONString(raw) {
			add("/"+key, "Should be string")
		}
	}
	if raw, ok := root["periodOverride"]; ok {
		var s string
		if json.Unmarshal(raw, &s) != nil || (s != "auto" && s != "inherit") {
			add("/periodOverride", "Should be equal to one of the allowed values: auto, inherit")
		}
	}
	if raw, ok := root["variables"]; ok {
		var vars []map[string]json.RawMessage
		if json.Unmarshal(raw, &vars) != nil {
			add("/variables", "Should be array")
		} else {
			for i, v := range vars {
				path := fmt.Sprintf("/variables/%d", i)
				var typ string
				_ = json.Unmarshal(v["type"], &typ)
				if typ != "property" && typ != "pattern" {
					add(path+"/type", "Should be equal to one of the allowed values: property, pattern")
				}
				if _, ok := v["id"]; !ok {
					add(path, "Should have required property 'id'")
				}
				if typ == "property" {
					if _, ok := v["property"]; !ok {
						add(path, "Should have required property 'property'")
					}
				}
				if typ == "pattern" {
					if _, ok := v["pattern"]; !ok {
						add(path, "Should have required property 'pattern'")
					}
				}
			}
		}
	}
	for i, raw := range widgets {
		validateWidget(fmt.Sprintf("/widgets/%d", i), raw, add)
	}
	return msgs
}

func validateWidget(path string, raw json.RawMessage, add func(path, format string, args ...any)) {
	var w map[string]json.RawMessage
	if err := json.Unmarshal(raw, &w); err != nil || w == nil {
		add(path, "Should be object")
		return
	}
	var typ string
	rawType, ok := w["type"]
	switch {
	case !ok:
		add(path, "Should have required property 'type'")
		return
	case json.Unmarshal(rawType, &typ) != nil || !widgetTypes[typ]:
		add(path+"/type", "Should be equal to one of the allowed values: metric, text, alarm, explorer, log, custom")
		return
	}
	ints := map[string][2]int{"x": {0, DashboardGridColumns - 1}, "y": {0, 1 << 20}, "width": {1, DashboardGridColumns}, "height": {1, 1000}}
	vals := map[string]int{}
	for _, key := range []string{"x", "y", "width", "height"} {
		r, ok := w[key]
		if !ok {
			continue
		}
		var f float64
		if json.Unmarshal(r, &f) != nil || f != float64(int(f)) {
			add(path+"/"+key, "Should be integer")
			continue
		}
		lim := ints[key]
		switch {
		case int(f) < lim[0]:
			add(path+"/"+key, "Should be >= %d", lim[0])
		case int(f) > lim[1]:
			add(path+"/"+key, "Should be <= %d", lim[1])
		default:
			vals[key] = int(f)
		}
	}
	if x, ok := vals["x"]; ok {
		width := 6
		if wv, ok := vals["width"]; ok {
			width = wv
		}
		if x+width > DashboardGridColumns {
			add(path, "The widget does not fit in the %d-column grid: x + width must be <= %d", DashboardGridColumns, DashboardGridColumns)
		}
	}
	rawProps, ok := w["properties"]
	if !ok {
		add(path, "Should have required property 'properties'")
		return
	}
	var props map[string]json.RawMessage
	if err := json.Unmarshal(rawProps, &props); err != nil || props == nil {
		add(path+"/properties", "Should be object")
		return
	}
	ppath := path + "/properties"
	switch typ {
	case "text":
		if r, ok := props["markdown"]; !ok {
			add(ppath, "Should have required property 'markdown'")
		} else if !isJSONString(r) {
			add(ppath+"/markdown", "Should be string")
		}
	case "metric":
		validateMetricProps(ppath, props, add)
	case "alarm":
		r, ok := props["alarms"]
		var alarms []string
		if !ok {
			add(ppath, "Should have required property 'alarms'")
		} else if json.Unmarshal(r, &alarms) != nil {
			add(ppath+"/alarms", "Should be array")
		}
	case "explorer":
		if _, ok := props["metrics"]; !ok {
			add(ppath, "Should have required property 'metrics'")
		}
	}
}

func validateMetricProps(ppath string, props map[string]json.RawMessage, add func(path, format string, args ...any)) {
	_, hasMetrics := props["metrics"]
	_, hasAnnotations := props["annotations"]
	_, hasAlarms := props["alarms"]
	if !hasMetrics && !hasAnnotations && !hasAlarms {
		add(ppath, "Should have required property 'metrics'")
	}
	if _, ok := props["region"]; !ok {
		add(ppath, "Should have required property 'region'")
	}
	if r, ok := props["view"]; ok {
		var view string
		if json.Unmarshal(r, &view) != nil || !MetricWidgetViews[view] {
			add(ppath+"/view", "Should be equal to one of the allowed values: timeSeries, singleValue, gauge, bar, pie, table, heatmap")
		}
	}
	if r, ok := props["period"]; ok {
		var p float64
		if json.Unmarshal(r, &p) != nil || p != float64(int(p)) || p < 1 {
			add(ppath+"/period", "Should be integer >= 1")
		}
	}
	if !hasMetrics {
		return
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(props["metrics"], &rows); err != nil {
		add(ppath+"/metrics", "Should be array")
		return
	}
	for i, row := range rows {
		rpath := fmt.Sprintf("%s/metrics/%d", ppath, i)
		var items []json.RawMessage
		if err := json.Unmarshal(row, &items); err != nil {
			add(rpath, "Should be array")
			continue
		}
		if len(items) == 0 {
			add(rpath, "Should NOT have fewer than 1 items")
			continue
		}
		strs := 0
		for j, it := range items {
			if isJSONString(it) {
				if j != strs {
					add(fmt.Sprintf("%s/%d", rpath, j), "Should be object: the rendering properties must be the last item")
				}
				strs++
				continue
			}
			var opts map[string]json.RawMessage
			if json.Unmarshal(it, &opts) != nil || opts == nil || j != len(items)-1 {
				add(fmt.Sprintf("%s/%d", rpath, j), "Should be string or the rendering properties object as the last item")
				continue
			}
			if strs == 0 {
				if r, ok := opts["expression"]; !ok || !isJSONString(r) {
					add(fmt.Sprintf("%s/%d", rpath, j), "Should have required property 'expression'")
				}
			}
		}
	}
}

// MetricWidgetViews are the accepted properties.view values of metric
// widgets; "heatmap" is an openaws extension.
var MetricWidgetViews = map[string]bool{"timeSeries": true, "singleValue": true, "gauge": true, "bar": true, "pie": true, "table": true, "heatmap": true}

func isJSONString(raw json.RawMessage) bool {
	var s string
	return json.Unmarshal(raw, &s) == nil
}

func jsonErrorMessage(err error) string {
	var se *json.SyntaxError
	if errors.As(err, &se) {
		return fmt.Sprintf("%s at offset %d", se.Error(), se.Offset)
	}
	return err.Error()
}

// PutDashboard creates or replaces a dashboard. The body is validated and
// stored byte for byte. principal (optional) records who made the change.
func (e *Engine) PutDashboard(account, name string, body []byte, principal string) (created bool, err error) {
	if err := checkAccount(account); err != nil {
		return false, err
	}
	if name == "" {
		return false, missing("DashboardName")
	}
	if !ValidDashboardName(name) {
		return false, &DashboardValidationError{Messages: []DashboardValidationMessage{{DataPath: "DashboardName",
			Message: "The value for field DashboardName contains invalid characters. It can only contain alphanumerics, dash (-) and underscore (_)."}}}
	}
	if len(body) == 0 {
		return false, missing("DashboardBody")
	}
	if msgs := ValidateDashboardBody(body); len(msgs) > 0 {
		return false, &DashboardValidationError{Messages: msgs}
	}
	now := e.now().UTC()
	err = e.store.Update(func(tx kv.Tx) error {
		d := Dashboard{Name: name, Body: append([]byte(nil), body...), LastModified: now, CreatedBy: principal, ModifiedBy: principal}
		var old Dashboard
		switch err := kv.GetJSON(tx, dashboardBucket, dashboardKey(account, name), &old); {
		case errors.Is(err, kv.ErrNotFound):
			created = true
		case err != nil:
			return err
		default:
			d.CreatedBy = old.CreatedBy
		}
		return kv.PutJSON(tx, dashboardBucket, dashboardKey(account, name), d)
	})
	return created, err
}

// GetDashboard returns a dashboard (APIError ResourceNotFound if missing).
func (e *Engine) GetDashboard(account, name string) (*Dashboard, error) {
	if err := checkAccount(account); err != nil {
		return nil, err
	}
	if name == "" {
		return nil, missing("DashboardName")
	}
	var d Dashboard
	err := e.store.View(func(r kv.Reader) error {
		return kv.GetJSON(r, dashboardBucket, dashboardKey(account, name), &d)
	})
	if errors.Is(err, kv.ErrNotFound) {
		return nil, apiErr(CodeResourceNotFound, "Dashboard %s does not exist", name)
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// ListDashboards returns a page of the dashboards of an account whose name
// starts with prefix, sorted by name.
func (e *Engine) ListDashboards(account, prefix, nextToken string, limit int) ([]Dashboard, string, error) {
	if err := checkAccount(account); err != nil {
		return nil, "", err
	}
	if !ValidDashboardPrefix(prefix) {
		return nil, "", apiErr(CodeInvalidParameterValue, "The value for field DashboardNamePrefix contains invalid characters. It can only contain alphanumerics, dot (.), dash (-) and underscore (_).")
	}
	if limit <= 0 {
		limit = ListDashboardsPageSize
	}
	// Dashboards are stored in name order, so a page is one short scan from
	// the token: listing a page does not read every dashboard of the account.
	// The token is the name of the last dashboard returned; tokens issued
	// before this format (offsets) are still accepted.
	after := ""
	skip := 0
	if nextToken != "" {
		raw, err := base64.RawURLEncoding.DecodeString(nextToken)
		if err != nil {
			return nil, "", apiErr(CodeInvalidNextToken, "The service couldn't process your request because the NextToken is invalid.")
		}
		if n, err := strconv.Atoi(string(raw)); err == nil && n >= 0 {
			skip = n
		} else {
			after = string(raw)
		}
	}
	out := make([]Dashboard, 0, limit)
	next := ""
	err := e.store.View(func(r kv.Reader) error {
		return r.Scan(dashboardBucket, account+"/", func(en kv.Entry, _ func(string)) error {
			var d Dashboard
			if err := json.Unmarshal(en.Value, &d); err != nil {
				return fmt.Errorf("decoding %s/%s: %w", dashboardBucket, en.Key, err)
			}
			if !strings.HasPrefix(d.Name, prefix) || d.Name <= after {
				return nil
			}
			if skip > 0 {
				skip--
				return nil
			}
			if len(out) == limit {
				next = base64.RawURLEncoding.EncodeToString([]byte(out[limit-1].Name))
				return kv.ErrStopScan
			}
			out = append(out, d)
			return nil
		})
	})
	if errors.Is(err, kv.ErrStopScan) {
		err = nil
	}
	if err != nil {
		return nil, "", err
	}
	return out, next, nil
}

// DeleteDashboards deletes dashboards. Existing dashboards are deleted even
// when others are missing; missing ones are then reported as
// ResourceNotFound, like CloudWatch.
func (e *Engine) DeleteDashboards(account string, names []string) error {
	if err := checkAccount(account); err != nil {
		return err
	}
	if len(names) == 0 {
		return missing("DashboardNames")
	}
	if len(names) > 100 {
		return apiErr(CodeInvalidParameterValue, "The collection DashboardNames must not have a size greater than 100.")
	}
	var missingNames []string
	err := e.store.Update(func(tx kv.Tx) error {
		for _, n := range names {
			key := dashboardKey(account, n)
			if _, err := tx.Get(dashboardBucket, key); errors.Is(err, kv.ErrNotFound) {
				missingNames = append(missingNames, n)
				continue
			} else if err != nil {
				return err
			}
			if err := tx.Delete(dashboardBucket, key); err != nil {
				return err
			}
			if err := deleteDashboardShares(tx, account, n); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(missingNames) > 0 {
		return apiErr(CodeResourceNotFound, "The specified dashboard does not exist: %s", strings.Join(missingNames, ", "))
	}
	return nil
}
