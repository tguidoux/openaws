package cloudwatch

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

const (
	alarmBucket   = "cw_alarms"
	historyBucket = "cw_alarm_history"
	// maxHistoryPerAlarm bounds the history kept for one alarm name.
	maxHistoryPerAlarm = 200
)

// Alarm states.
const (
	StateOK               = "OK"
	StateAlarm            = "ALARM"
	StateInsufficientData = "INSUFFICIENT_DATA"
)

// Alarm history item types.
const (
	HistoryConfigurationUpdate = "ConfigurationUpdate"
	HistoryStateUpdate         = "StateUpdate"
	HistoryAction              = "Action"
)

// AlarmTypeMetric is the only alarm type OpenCloudWatch stores.
const AlarmTypeMetric = "MetricAlarm"

// Error codes of the alarm API (CloudWatch Query error codes).
const (
	CodeValidationError             = "ValidationError"
	CodeInvalidParameterValue       = "InvalidParameterValue"
	CodeInvalidParameterCombination = "InvalidParameterCombination"
	CodeMissingParameter            = "MissingParameter"
	CodeResourceNotFound            = "ResourceNotFound"
	CodeResourceNotFoundException   = "ResourceNotFoundException"
	CodeInvalidFormat               = "InvalidFormat"
	CodeInvalidNextToken            = "InvalidNextToken"
	CodeLimitExceeded               = "LimitExceeded"
)

// APIError is a client error with a CloudWatch error code.
type APIError struct {
	Code string
	Msg  string
}

func (e *APIError) Error() string { return e.Code + ": " + e.Msg }

func apiErr(code, format string, args ...any) error {
	return &APIError{Code: code, Msg: fmt.Sprintf(format, args...)}
}

func missing(name string) error {
	return apiErr(CodeMissingParameter, "The parameter %s is required.", name)
}

// AlarmMetric identifies the metric of an alarm MetricStat. Dimensions keep
// the order they were configured in, so they are echoed back unchanged.
type AlarmMetric struct {
	Namespace  string            `json:"namespace"`
	MetricName string            `json:"metricName"`
	Dimensions []model.Dimension `json:"dimensions,omitempty"`
}

// AlarmMetricStat is the MetricStat of a metric math alarm query.
type AlarmMetricStat struct {
	Metric AlarmMetric `json:"metric"`
	Period int         `json:"period"`
	Stat   string      `json:"stat"`
	Unit   string      `json:"unit,omitempty"`
}

// AlarmQuery is one MetricDataQuery of a metric math alarm (Metrics).
type AlarmQuery struct {
	ID         string           `json:"id"`
	MetricStat *AlarmMetricStat `json:"metricStat,omitempty"`
	Expression string           `json:"expression,omitempty"`
	Label      string           `json:"label,omitempty"`
	ReturnData *bool            `json:"returnData,omitempty"`
	Period     int              `json:"period,omitempty"`
	AccountID  string           `json:"accountId,omitempty"`
}

func (q AlarmQuery) returnsData() bool { return q.ReturnData == nil || *q.ReturnData }

// Tag is a resource tag.
type Tag struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Alarm is a CloudWatch metric alarm. Every configured member is stored as
// received so DescribeAlarms echoes it back exactly.
type Alarm struct {
	Name                             string            `json:"name"`
	ARN                              string            `json:"arn"`
	Description                      string            `json:"description,omitempty"`
	ActionsEnabled                   bool              `json:"actionsEnabled"`
	OKActions                        []string          `json:"okActions,omitempty"`
	AlarmActions                     []string          `json:"alarmActions,omitempty"`
	InsufficientDataActions          []string          `json:"insufficientDataActions,omitempty"`
	Namespace                        string            `json:"namespace,omitempty"`
	MetricName                       string            `json:"metricName,omitempty"`
	Statistic                        string            `json:"statistic,omitempty"`
	ExtendedStatistic                string            `json:"extendedStatistic,omitempty"`
	Dimensions                       []model.Dimension `json:"dimensions,omitempty"`
	Period                           int               `json:"period,omitempty"`
	Unit                             string            `json:"unit,omitempty"`
	EvaluationPeriods                int               `json:"evaluationPeriods"`
	DatapointsToAlarm                *int              `json:"datapointsToAlarm,omitempty"`
	Threshold                        *float64          `json:"threshold,omitempty"`
	ComparisonOperator               string            `json:"comparisonOperator"`
	TreatMissingData                 string            `json:"treatMissingData,omitempty"`
	EvaluateLowSampleCountPercentile string            `json:"evaluateLowSampleCountPercentile,omitempty"`
	Metrics                          []AlarmQuery      `json:"metrics,omitempty"`
	ThresholdMetricID                string            `json:"thresholdMetricId,omitempty"`
	Tags                             []Tag             `json:"tags,omitempty"`

	StateValue        string    `json:"stateValue"`
	StateReason       string    `json:"stateReason"`
	StateReasonData   string    `json:"stateReasonData,omitempty"`
	StateUpdated      time.Time `json:"stateUpdated"`
	StateTransitioned time.Time `json:"stateTransitioned"`
	ConfigUpdated     time.Time `json:"configUpdated"`
}

// AlarmHistoryItem is one DescribeAlarmHistory entry.
type AlarmHistoryItem struct {
	AlarmName       string    `json:"alarmName"`
	AlarmType       string    `json:"alarmType"`
	Timestamp       time.Time `json:"timestamp"`
	HistoryItemType string    `json:"historyItemType"`
	HistorySummary  string    `json:"historySummary"`
	HistoryData     string    `json:"historyData"`
}

// AlarmARN returns the ARN of an alarm of this engine's region.
func (e *Engine) AlarmARN(account, name string) string {
	return fmt.Sprintf("arn:aws:cloudwatch:%s:%s:alarm:%s", e.region, account, name)
}

// ParseAlarmARN returns the account and name of an alarm ARN of this
// engine's region.
func (e *Engine) ParseAlarmARN(arn string) (account, name string, err error) {
	parts := strings.SplitN(arn, ":", 7)
	if len(parts) != 7 || parts[0] != "arn" || parts[2] != "cloudwatch" || parts[5] != "alarm" || parts[6] == "" {
		return "", "", apiErr(CodeInvalidParameterValue, "Invalid ARN: %s", arn)
	}
	if parts[3] != e.region || parts[4] == "" {
		return "", "", apiErr(CodeResourceNotFoundException, "%s not found", arn)
	}
	return parts[4], parts[6], nil
}

func alarmKey(account, name string) string { return account + "/" + url.PathEscape(name) }

// ---- validation ----

var comparisonOperators = map[string]string{
	"GreaterThanOrEqualToThreshold":            "greater than or equal to",
	"GreaterThanThreshold":                     "greater than",
	"LessThanThreshold":                        "less than",
	"LessThanOrEqualToThreshold":               "less than or equal to",
	"LessThanLowerOrGreaterThanUpperThreshold": "outside the band",
	"LessThanLowerThreshold":                   "less than the lower band",
	"GreaterThanUpperThreshold":                "greater than the upper band",
}

func isBandOperator(op string) bool {
	return op == "LessThanLowerOrGreaterThanUpperThreshold" || op == "LessThanLowerThreshold" || op == "GreaterThanUpperThreshold"
}

var treatMissingValues = map[string]bool{"breaching": true, "notBreaching": true, "ignore": true, "missing": true}

// validAlarmPeriod applies the alarm period rules: 10, 30 or a multiple of 60 seconds.
func validAlarmPeriod(p int) bool {
	return p == 10 || p == 30 || (p > 0 && p%60 == 0)
}

func validQueryID(s string) bool {
	if s == "" || s[0] < 'a' || s[0] > 'z' || len(s) > 255 {
		return false
	}
	for _, c := range s {
		if !(c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

func validateDimensions(dims []model.Dimension, member string) error {
	if len(dims) > model.MaxDimensions {
		return apiErr(CodeInvalidParameterValue, "The collection %s must not have a size greater than %d.", member, model.MaxDimensions)
	}
	seen := map[string]bool{}
	for i, d := range dims {
		if d.Name == "" || len(d.Name) > model.MaxNameLength {
			return apiErr(CodeInvalidParameterValue, "The parameter %s.member.%d.Name must be between 1 and %d characters.", member, i+1, model.MaxNameLength)
		}
		if d.Value == "" || len(d.Value) > model.MaxDimensionLength {
			return apiErr(CodeInvalidParameterValue, "The parameter %s.member.%d.Value must be between 1 and %d characters.", member, i+1, model.MaxDimensionLength)
		}
		if seen[d.Name] {
			return apiErr(CodeInvalidParameterValue, "The collection %s must not contain duplicate dimension names.", member)
		}
		seen[d.Name] = true
	}
	return nil
}

func validateActions(actions []string, member string) error {
	if len(actions) > 5 {
		return apiErr(CodeValidationError, "The collection %s must not have a size greater than 5.", member)
	}
	for _, a := range actions {
		if !strings.HasPrefix(a, "arn:") || len(a) > 1024 {
			return apiErr(CodeValidationError, "Invalid arn syntax: %s", a)
		}
	}
	return nil
}

// ValidateTags applies the CloudWatch tag limits.
func ValidateTags(tags []Tag) error {
	if len(tags) > 50 {
		return apiErr(CodeInvalidParameterValue, "The collection Tags must not have a size greater than 50.")
	}
	for i, t := range tags {
		if t.Key == "" || len(t.Key) > 128 {
			return apiErr(CodeInvalidParameterValue, "The parameter Tags.member.%d.Key must be between 1 and 128 characters.", i+1)
		}
		if len(t.Value) > 256 {
			return apiErr(CodeInvalidParameterValue, "The parameter Tags.member.%d.Value must be at most 256 characters.", i+1)
		}
		if strings.HasPrefix(strings.ToLower(t.Key), "aws:") {
			return apiErr(CodeInvalidParameterValue, "Tag keys starting with aws: are reserved.")
		}
	}
	return nil
}

func validateAlarm(a *Alarm) error {
	if a.Name == "" {
		return missing("AlarmName")
	}
	if len(a.Name) > 255 {
		return apiErr(CodeValidationError, "The parameter AlarmName must be between 1 and 255 characters.")
	}
	for _, c := range a.Name {
		if c < 0x20 || c == 0x7f {
			return apiErr(CodeValidationError, "The parameter AlarmName must not contain control characters.")
		}
	}
	if len(a.Description) > 1024 {
		return apiErr(CodeValidationError, "The parameter AlarmDescription must be at most 1024 characters.")
	}
	if a.EvaluationPeriods == 0 {
		return missing("EvaluationPeriods")
	}
	if a.EvaluationPeriods < 1 {
		return apiErr(CodeValidationError, "The parameter EvaluationPeriods must be greater than or equal to 1.")
	}
	if a.ComparisonOperator == "" {
		return missing("ComparisonOperator")
	}
	if _, ok := comparisonOperators[a.ComparisonOperator]; !ok {
		return apiErr(CodeValidationError, "The value %s for parameter ComparisonOperator is not valid.", a.ComparisonOperator)
	}
	if a.DatapointsToAlarm != nil && (*a.DatapointsToAlarm < 1 || *a.DatapointsToAlarm > a.EvaluationPeriods) {
		return apiErr(CodeValidationError, "DatapointsToAlarm must be between 1 and EvaluationPeriods (%d).", a.EvaluationPeriods)
	}
	if a.TreatMissingData != "" && !treatMissingValues[a.TreatMissingData] {
		return apiErr(CodeValidationError, "The value %s for parameter TreatMissingData is not valid; valid values are breaching, notBreaching, ignore and missing.", a.TreatMissingData)
	}
	for member, actions := range map[string][]string{"OKActions": a.OKActions, "AlarmActions": a.AlarmActions, "InsufficientDataActions": a.InsufficientDataActions} {
		if err := validateActions(actions, member); err != nil {
			return err
		}
	}
	if err := ValidateTags(a.Tags); err != nil {
		return err
	}

	if a.ThresholdMetricID != "" {
		if a.Threshold != nil {
			return apiErr(CodeInvalidParameterCombination, "Threshold and ThresholdMetricId cannot be specified together.")
		}
		if !isBandOperator(a.ComparisonOperator) {
			return apiErr(CodeValidationError, "ComparisonOperator %s cannot be used with ThresholdMetricId; use LessThanLowerOrGreaterThanUpperThreshold, LessThanLowerThreshold or GreaterThanUpperThreshold.", a.ComparisonOperator)
		}
		if len(a.Metrics) == 0 {
			return apiErr(CodeValidationError, "ThresholdMetricId requires Metrics.")
		}
	} else {
		if isBandOperator(a.ComparisonOperator) {
			return apiErr(CodeValidationError, "ComparisonOperator %s requires ThresholdMetricId.", a.ComparisonOperator)
		}
		if a.Threshold == nil {
			return missing("Threshold")
		}
	}

	if len(a.Metrics) > 0 {
		return validateMetricsAlarm(a)
	}
	return validateSingleMetricAlarm(a)
}

func validateSingleMetricAlarm(a *Alarm) error {
	if a.MetricName == "" {
		return missing("MetricName")
	}
	if a.Namespace == "" {
		return missing("Namespace")
	}
	if len(a.MetricName) > model.MaxNameLength || len(a.Namespace) > model.MaxNameLength {
		return apiErr(CodeValidationError, "MetricName and Namespace must be at most %d characters.", model.MaxNameLength)
	}
	if (a.Statistic == "") == (a.ExtendedStatistic == "") {
		return apiErr(CodeInvalidParameterCombination, "Exactly one of Statistic or ExtendedStatistic must be specified.")
	}
	if a.Statistic != "" {
		if st, err := model.ParseStat(a.Statistic); err != nil || st.IsExtended() {
			return apiErr(CodeValidationError, "The value %s for parameter Statistic is not valid.", a.Statistic)
		}
	}
	if a.ExtendedStatistic != "" {
		if st, err := model.ParseStat(a.ExtendedStatistic); err != nil || !st.IsExtended() {
			return apiErr(CodeValidationError, "The value %s for parameter ExtendedStatistic is not valid.", a.ExtendedStatistic)
		}
	}
	if a.EvaluateLowSampleCountPercentile != "" {
		if a.EvaluateLowSampleCountPercentile != "evaluate" && a.EvaluateLowSampleCountPercentile != "ignore" {
			return apiErr(CodeValidationError, "The value %s for parameter EvaluateLowSampleCountPercentile is not valid; valid values are evaluate and ignore.", a.EvaluateLowSampleCountPercentile)
		}
		if !strings.HasPrefix(strings.ToLower(a.ExtendedStatistic), "p") {
			return apiErr(CodeInvalidParameterCombination, "EvaluateLowSampleCountPercentile can only be used with a percentile ExtendedStatistic.")
		}
	}
	if a.Period == 0 {
		return missing("Period")
	}
	if !validAlarmPeriod(a.Period) {
		return apiErr(CodeValidationError, "The parameter Period must be 10, 30 or a multiple of 60.")
	}
	if a.Period*a.EvaluationPeriods > 7*24*3600 {
		return apiErr(CodeValidationError, "Period * EvaluationPeriods must not exceed 604800 seconds (7 days).")
	}
	if a.Unit != "" && !model.StandardUnits[a.Unit] {
		return apiErr(CodeValidationError, "The value %s for parameter Unit is not valid.", a.Unit)
	}
	return validateDimensions(a.Dimensions, "Dimensions")
}

func validateMetricsAlarm(a *Alarm) error {
	if a.MetricName != "" || a.Namespace != "" || a.Statistic != "" || a.ExtendedStatistic != "" ||
		len(a.Dimensions) > 0 || a.Period != 0 || a.Unit != "" {
		return apiErr(CodeInvalidParameterCombination, "Metrics cannot be specified together with MetricName, Namespace, Statistic, ExtendedStatistic, Dimensions, Period or Unit.")
	}
	if len(a.Metrics) > 10 {
		return apiErr(CodeValidationError, "The collection Metrics must not have a size greater than 10.")
	}
	ids := map[string]bool{}
	returning := 0
	for i, q := range a.Metrics {
		member := fmt.Sprintf("Metrics.member.%d", i+1)
		if q.ID == "" {
			return missing(member + ".Id")
		}
		if !validQueryID(q.ID) {
			return apiErr(CodeValidationError, "The value %s for parameter %s.Id is invalid: it must start with a lowercase letter and contain only letters, numbers and underscores.", q.ID, member)
		}
		if ids[q.ID] {
			return apiErr(CodeValidationError, "The values for parameter Id in Metrics are not unique.")
		}
		ids[q.ID] = true
		if (q.MetricStat == nil) == (q.Expression == "") {
			return apiErr(CodeValidationError, "Exactly one of MetricStat and Expression must be specified for %s.", member)
		}
		if q.Period != 0 && !validAlarmPeriod(q.Period) {
			return apiErr(CodeValidationError, "The parameter %s.Period must be 10, 30 or a multiple of 60.", member)
		}
		if ms := q.MetricStat; ms != nil {
			if ms.Metric.MetricName == "" || ms.Metric.Namespace == "" {
				return missing(member + ".MetricStat.Metric (Namespace and MetricName)")
			}
			if ms.Period == 0 {
				return missing(member + ".MetricStat.Period")
			}
			if !validAlarmPeriod(ms.Period) {
				return apiErr(CodeValidationError, "The parameter %s.MetricStat.Period must be 10, 30 or a multiple of 60.", member)
			}
			if _, err := model.ParseStat(ms.Stat); err != nil {
				return apiErr(CodeValidationError, "The value %s for parameter %s.MetricStat.Stat is not valid.", ms.Stat, member)
			}
			if ms.Unit != "" && !model.StandardUnits[ms.Unit] {
				return apiErr(CodeValidationError, "The value %s for parameter %s.MetricStat.Unit is not valid.", ms.Unit, member)
			}
			if err := validateDimensions(ms.Metric.Dimensions, member+".MetricStat.Metric.Dimensions"); err != nil {
				return err
			}
		}
		if q.returnsData() {
			returning++
		}
	}
	want := 1
	if a.ThresholdMetricID != "" {
		want = 2
		if !ids[a.ThresholdMetricID] {
			return apiErr(CodeValidationError, "ThresholdMetricId %s does not match any Id in Metrics.", a.ThresholdMetricID)
		}
	}
	if returning != want {
		return apiErr(CodeValidationError, "Exactly %d element(s) of the Metrics list must return data (ReturnData).", want)
	}
	return nil
}

// ---- CRUD ----

// PutMetricAlarm creates or updates an alarm. A new alarm starts in
// INSUFFICIENT_DATA; an update keeps the state and the tags (tags are only
// applied on creation, like CloudWatch: use TagResource on existing alarms).
func (e *Engine) PutMetricAlarm(account string, in Alarm) (created bool, err error) {
	if err := checkAccount(account); err != nil {
		return false, err
	}
	if err := validateAlarm(&in); err != nil {
		return false, err
	}
	now := e.now().UTC()
	e.alarmMu.Lock()
	defer e.alarmMu.Unlock()
	err = e.store.Update(func(tx kv.Tx) error {
		key := alarmKey(account, in.Name)
		var old Alarm
		err := kv.GetJSON(tx, alarmBucket, key, &old)
		switch {
		case errors.Is(err, kv.ErrNotFound):
			created = true
		case err != nil:
			return err
		}
		a := in
		a.ARN = e.AlarmARN(account, in.Name)
		a.ConfigUpdated = now
		if created {
			a.StateValue = StateInsufficientData
			a.StateReason = "Unchecked: Initial alarm creation"
			a.StateReasonData = ""
			a.StateUpdated, a.StateTransitioned = now, now
		} else {
			a.Tags = old.Tags
			a.StateValue, a.StateReason, a.StateReasonData = old.StateValue, old.StateReason, old.StateReasonData
			a.StateUpdated, a.StateTransitioned = old.StateUpdated, old.StateTransitioned
		}
		if err := kv.PutJSON(tx, alarmBucket, key, a); err != nil {
			return err
		}
		kind, summary := "Update", fmt.Sprintf("Alarm %q updated", a.Name)
		if created {
			kind, summary = "Create", fmt.Sprintf("Alarm %q created", a.Name)
		}
		data := map[string]any{"version": "1.0", "type": kind}
		if created {
			data["createdAlarm"] = alarmSummary(a)
		} else {
			data["originalUpdatedAlarm"] = alarmSummary(old)
			data["updatedAlarm"] = alarmSummary(a)
		}
		return e.appendHistory(tx, account, a.Name, now, HistoryConfigurationUpdate, summary, data)
	})
	return created, err
}

// alarmSummary is the configuration recorded in ConfigurationUpdate history.
func alarmSummary(a Alarm) map[string]any {
	out := map[string]any{
		"alarmName": a.Name, "comparisonOperator": a.ComparisonOperator, "evaluationPeriods": a.EvaluationPeriods,
		"actionsEnabled": a.ActionsEnabled, "alarmActions": orEmpty(a.AlarmActions), "okActions": orEmpty(a.OKActions),
		"insufficientDataActions": orEmpty(a.InsufficientDataActions), "treatMissingData": a.TreatMissingData,
	}
	if a.Threshold != nil {
		out["threshold"] = *a.Threshold
	}
	if a.MetricName != "" {
		out["namespace"], out["metricName"], out["period"] = a.Namespace, a.MetricName, a.Period
		out["statistic"] = a.Statistic + a.ExtendedStatistic
	}
	return out
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// GetAlarm returns one alarm (kv.ErrNotFound if missing).
func (e *Engine) GetAlarm(account, name string) (*Alarm, error) {
	if err := checkAccount(account); err != nil {
		return nil, err
	}
	var a Alarm
	err := e.store.View(func(r kv.Reader) error {
		return kv.GetJSON(r, alarmBucket, alarmKey(account, name), &a)
	})
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// AllAlarms returns every alarm of an account, sorted by name.
func (e *Engine) AllAlarms(account string) ([]Alarm, error) {
	if err := checkAccount(account); err != nil {
		return nil, err
	}
	var out []Alarm
	err := e.store.View(func(r kv.Reader) error {
		var err error
		out, err = kv.ListJSON[Alarm](r, alarmBucket, account+"/")
		return err
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, err
}

// AlarmFilter selects alarms for DescribeAlarms.
type AlarmFilter struct {
	Names        []string
	NamePrefix   string
	StateValue   string
	ActionPrefix string
}

func (f AlarmFilter) matches(a Alarm) bool {
	if len(f.Names) > 0 {
		found := false
		for _, n := range f.Names {
			if n == a.Name {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if f.NamePrefix != "" && !strings.HasPrefix(a.Name, f.NamePrefix) {
		return false
	}
	if f.StateValue != "" && a.StateValue != f.StateValue {
		return false
	}
	if f.ActionPrefix != "" {
		found := false
		for _, list := range [][]string{a.AlarmActions, a.OKActions, a.InsufficientDataActions} {
			for _, act := range list {
				if strings.HasPrefix(act, f.ActionPrefix) {
					found = true
				}
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// ValidState reports whether s is an alarm state.
func ValidState(s string) bool {
	return s == StateOK || s == StateAlarm || s == StateInsufficientData
}

// DescribeAlarms returns a page of alarms (sorted by name) matching f.
func (e *Engine) DescribeAlarms(account string, f AlarmFilter, nextToken string, limit int) ([]Alarm, string, error) {
	if len(f.Names) > 0 && f.NamePrefix != "" {
		return nil, "", apiErr(CodeInvalidParameterCombination, "AlarmNames and AlarmNamePrefix cannot be specified together.")
	}
	if f.StateValue != "" && !ValidState(f.StateValue) {
		return nil, "", apiErr(CodeValidationError, "The value %s for parameter StateValue is not valid.", f.StateValue)
	}
	all, err := e.AllAlarms(account)
	if err != nil {
		return nil, "", err
	}
	matched := make([]Alarm, 0, len(all))
	for _, a := range all {
		if f.matches(a) {
			matched = append(matched, a)
		}
	}
	return pageOf(matched, nextToken, limit)
}

// AlarmsForMetric returns the alarms watching a metric (DescribeAlarmsForMetric).
// Optional filters are ignored when empty or zero.
func (e *Engine) AlarmsForMetric(account, namespace, metricName string, dims []model.Dimension, statistic, extended string, period int, unit string) ([]Alarm, error) {
	all, err := e.AllAlarms(account)
	if err != nil {
		return nil, err
	}
	want := model.NewMetricID(namespace, metricName, dims).Hash()
	filterDims := len(dims) > 0
	match := func(ns, name string, ds []model.Dimension, stat string, p int, u string) bool {
		if ns != namespace || name != metricName {
			return false
		}
		if filterDims && model.NewMetricID(ns, name, ds).Hash() != want {
			return false
		}
		if statistic != "" && stat != statistic {
			return false
		}
		if extended != "" && stat != extended {
			return false
		}
		if period != 0 && p != period {
			return false
		}
		return unit == "" || u == unit
	}
	out := []Alarm{}
	for _, a := range all {
		if a.MetricName != "" && match(a.Namespace, a.MetricName, a.Dimensions, a.Statistic+a.ExtendedStatistic, a.Period, a.Unit) {
			out = append(out, a)
			continue
		}
		for _, q := range a.Metrics {
			if ms := q.MetricStat; ms != nil && match(ms.Metric.Namespace, ms.Metric.MetricName, ms.Metric.Dimensions, ms.Stat, ms.Period, ms.Unit) {
				out = append(out, a)
				break
			}
		}
	}
	return out, nil
}

// DeleteAlarms deletes alarms. When one of them does not exist nothing is
// deleted and a ResourceNotFound error is returned, like CloudWatch.
func (e *Engine) DeleteAlarms(account string, names []string) error {
	if err := checkAccount(account); err != nil {
		return err
	}
	if len(names) == 0 {
		return missing("AlarmNames")
	}
	if len(names) > 100 {
		return apiErr(CodeValidationError, "The collection AlarmNames must not have a size greater than 100.")
	}
	e.alarmMu.Lock()
	defer e.alarmMu.Unlock()
	return e.store.Update(func(tx kv.Tx) error {
		notFound := 0
		for _, n := range names {
			if _, err := tx.Get(alarmBucket, alarmKey(account, n)); errors.Is(err, kv.ErrNotFound) {
				notFound++
			} else if err != nil {
				return err
			}
		}
		if notFound > 0 {
			return apiErr(CodeResourceNotFound, "%d out of %d alarms were not found", notFound, len(names))
		}
		for _, n := range names {
			if err := tx.Delete(alarmBucket, alarmKey(account, n)); err != nil {
				return err
			}
		}
		return nil
	})
}

// SetAlarmActionsEnabled enables or disables the actions of alarms
// (missing alarms are ignored, like CloudWatch).
func (e *Engine) SetAlarmActionsEnabled(account string, names []string, enabled bool) error {
	if err := checkAccount(account); err != nil {
		return err
	}
	if len(names) == 0 {
		return missing("AlarmNames")
	}
	if len(names) > 100 {
		return apiErr(CodeValidationError, "The collection AlarmNames must not have a size greater than 100.")
	}
	now := e.now().UTC()
	e.alarmMu.Lock()
	defer e.alarmMu.Unlock()
	return e.store.Update(func(tx kv.Tx) error {
		for _, n := range names {
			var a Alarm
			err := kv.GetJSON(tx, alarmBucket, alarmKey(account, n), &a)
			if errors.Is(err, kv.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			if a.ActionsEnabled == enabled {
				continue
			}
			old := a
			a.ActionsEnabled = enabled
			a.ConfigUpdated = now
			if err := kv.PutJSON(tx, alarmBucket, alarmKey(account, n), a); err != nil {
				return err
			}
			verb := "disabled"
			if enabled {
				verb = "enabled"
			}
			data := map[string]any{"version": "1.0", "type": "Update", "originalUpdatedAlarm": alarmSummary(old), "updatedAlarm": alarmSummary(a)}
			if err := e.appendHistory(tx, account, n, now, HistoryConfigurationUpdate, fmt.Sprintf("Alarm actions %s for %q", verb, n), data); err != nil {
				return err
			}
		}
		return nil
	})
}

// SetAlarmState sets the state of an alarm until its next evaluation.
func (e *Engine) SetAlarmState(account, name, state, reason, reasonData string) error {
	if err := checkAccount(account); err != nil {
		return err
	}
	switch {
	case name == "":
		return missing("AlarmName")
	case state == "":
		return missing("StateValue")
	case reason == "":
		return missing("StateReason")
	}
	if !ValidState(state) {
		return apiErr(CodeValidationError, "The value %s for parameter StateValue is not valid.", state)
	}
	if len(reason) > 1023 {
		return apiErr(CodeValidationError, "The parameter StateReason must be at most 1023 characters.")
	}
	if reasonData != "" && !json.Valid([]byte(reasonData)) {
		return apiErr(CodeInvalidFormat, "StateReasonData is not valid JSON.")
	}
	e.alarmMu.Lock()
	defer e.alarmMu.Unlock()
	return e.store.Update(func(tx kv.Tx) error {
		var a Alarm
		err := kv.GetJSON(tx, alarmBucket, alarmKey(account, name), &a)
		if errors.Is(err, kv.ErrNotFound) {
			return apiErr(CodeResourceNotFound, "Alarm %s does not exist.", name)
		}
		if err != nil {
			return err
		}
		return e.transition(tx, account, &a, state, reason, reasonData)
	})
}

// transition stores a new state and records the history (and the actions
// that would have been executed). Callers hold alarmMu inside a transaction.
func (e *Engine) transition(tx kv.Tx, account string, a *Alarm, state, reason, reasonData string) error {
	now := e.now().UTC()
	oldState := map[string]any{"stateValue": a.StateValue, "stateReason": a.StateReason}
	changed := a.StateValue != state
	a.StateValue, a.StateReason, a.StateReasonData = state, reason, reasonData
	a.StateUpdated = now
	if changed {
		a.StateTransitioned = now
	}
	if err := kv.PutJSON(tx, alarmBucket, alarmKey(account, a.Name), a); err != nil {
		return err
	}
	if !changed {
		return nil
	}
	newState := map[string]any{"stateValue": state, "stateReason": reason}
	if reasonData != "" {
		newState["stateReasonData"] = json.RawMessage(reasonData)
	}
	data := map[string]any{"version": "1.0", "oldState": oldState, "newState": newState}
	summary := fmt.Sprintf("Alarm updated from %s to %s", oldState["stateValue"], state)
	if err := e.appendHistory(tx, account, a.Name, now, HistoryStateUpdate, summary, data); err != nil {
		return err
	}
	if !a.ActionsEnabled {
		return nil
	}
	var actions []string
	switch state {
	case StateOK:
		actions = a.OKActions
	case StateAlarm:
		actions = a.AlarmActions
	case StateInsufficientData:
		actions = a.InsufficientDataActions
	}
	for i, act := range actions {
		data := map[string]any{"actionState": "Recorded", "notificationResource": act, "stateUpdateTimestamp": now.UnixMilli(),
			"error": "Actions are recorded but not delivered by OpenCloudWatch"}
		if err := e.appendHistory(tx, account, a.Name, now.Add(time.Duration(i+1)), HistoryAction,
			fmt.Sprintf("Action recorded (not delivered): %s", act), data); err != nil {
			return err
		}
	}
	return nil
}

// ---- tags ----

// AlarmTags returns the tags of an alarm given its ARN.
func (e *Engine) AlarmTags(arn string) ([]Tag, error) {
	account, name, err := e.ParseAlarmARN(arn)
	if err != nil {
		return nil, err
	}
	a, err := e.GetAlarm(account, name)
	if errors.Is(err, kv.ErrNotFound) {
		return nil, apiErr(CodeResourceNotFoundException, "%s not found", arn)
	}
	if err != nil {
		return nil, err
	}
	return a.Tags, nil
}

// TagAlarm adds or overwrites tags on an alarm (TagResource).
func (e *Engine) TagAlarm(arn string, tags []Tag) error {
	if len(tags) == 0 {
		return missing("Tags")
	}
	if err := ValidateTags(tags); err != nil {
		return err
	}
	return e.updateTags(arn, func(cur []Tag) ([]Tag, error) {
		for _, t := range tags {
			replaced := false
			for i := range cur {
				if cur[i].Key == t.Key {
					cur[i].Value, replaced = t.Value, true
				}
			}
			if !replaced {
				cur = append(cur, t)
			}
		}
		if len(cur) > 50 {
			return nil, apiErr(CodeLimitExceeded, "An alarm can have at most 50 tags.")
		}
		return cur, nil
	})
}

// UntagAlarm removes tags from an alarm (UntagResource).
func (e *Engine) UntagAlarm(arn string, keys []string) error {
	if len(keys) == 0 {
		return missing("TagKeys")
	}
	drop := map[string]bool{}
	for _, k := range keys {
		drop[k] = true
	}
	return e.updateTags(arn, func(cur []Tag) ([]Tag, error) {
		out := cur[:0]
		for _, t := range cur {
			if !drop[t.Key] {
				out = append(out, t)
			}
		}
		return out, nil
	})
}

func (e *Engine) updateTags(arn string, fn func([]Tag) ([]Tag, error)) error {
	account, name, err := e.ParseAlarmARN(arn)
	if err != nil {
		return err
	}
	if err := checkAccount(account); err != nil {
		return apiErr(CodeInvalidParameterValue, "Invalid ARN: %s", arn)
	}
	e.alarmMu.Lock()
	defer e.alarmMu.Unlock()
	return e.store.Update(func(tx kv.Tx) error {
		var a Alarm
		err := kv.GetJSON(tx, alarmBucket, alarmKey(account, name), &a)
		if errors.Is(err, kv.ErrNotFound) {
			return apiErr(CodeResourceNotFoundException, "%s not found", arn)
		}
		if err != nil {
			return err
		}
		tags, err := fn(append([]Tag(nil), a.Tags...))
		if err != nil {
			return err
		}
		a.Tags = tags
		return kv.PutJSON(tx, alarmBucket, alarmKey(account, name), a)
	})
}

// ---- history ----

func historyPrefix(account, name string) string { return alarmKey(account, name) + "/" }

func (e *Engine) appendHistory(tx kv.Tx, account, name string, at time.Time, typ, summary string, data any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	item := AlarmHistoryItem{AlarmName: name, AlarmType: AlarmTypeMetric, Timestamp: at, HistoryItemType: typ, HistorySummary: summary, HistoryData: string(b)}
	prefix := historyPrefix(account, name)
	entries, err := tx.List(historyBucket, prefix)
	if err != nil {
		return err
	}
	// Keys sort by time; items recorded within the same nanosecond keep their order.
	ns := at.UnixNano()
	if n := len(entries); n > 0 {
		if last, err := strconv.ParseInt(strings.TrimPrefix(entries[n-1].Key, prefix), 10, 64); err == nil && last >= ns {
			ns = last + 1
		}
	}
	item.Timestamp = time.Unix(0, ns).UTC()
	if err := kv.PutJSON(tx, historyBucket, fmt.Sprintf("%s%020d", prefix, ns), item); err != nil {
		return err
	}
	entries, err = tx.List(historyBucket, prefix)
	if err != nil {
		return err
	}
	for i := 0; i < len(entries)-maxHistoryPerAlarm; i++ {
		if err := tx.Delete(historyBucket, entries[i].Key); err != nil {
			return err
		}
	}
	return nil
}

// HistoryFilter selects DescribeAlarmHistory items.
type HistoryFilter struct {
	AlarmName string
	Type      string
	Start     time.Time
	End       time.Time
	Ascending bool
}

// DescribeAlarmHistory returns a page of history items (newest first unless Ascending).
func (e *Engine) DescribeAlarmHistory(account string, f HistoryFilter, nextToken string, limit int) ([]AlarmHistoryItem, string, error) {
	if err := checkAccount(account); err != nil {
		return nil, "", err
	}
	switch f.Type {
	case "", HistoryConfigurationUpdate, HistoryStateUpdate, HistoryAction:
	default:
		return nil, "", apiErr(CodeValidationError, "The value %s for parameter HistoryItemType is not valid.", f.Type)
	}
	prefix := account + "/"
	if f.AlarmName != "" {
		prefix = historyPrefix(account, f.AlarmName)
	}
	var items []AlarmHistoryItem
	err := e.store.View(func(r kv.Reader) error {
		var err error
		items, err = kv.ListJSON[AlarmHistoryItem](r, historyBucket, prefix)
		return err
	})
	if err != nil {
		return nil, "", err
	}
	out := items[:0]
	for _, it := range items {
		if f.Type != "" && it.HistoryItemType != f.Type {
			continue
		}
		if !f.Start.IsZero() && it.Timestamp.Before(f.Start) {
			continue
		}
		if !f.End.IsZero() && it.Timestamp.After(f.End) {
			continue
		}
		out = append(out, it)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Timestamp.Before(out[j].Timestamp) })
	if !f.Ascending {
		for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
	}
	return pageOf(out, nextToken, limit)
}

// pageOf returns items[offset:offset+limit] where offset is encoded in nextToken.
func pageOf[T any](items []T, nextToken string, limit int) ([]T, string, error) {
	offset := 0
	if nextToken != "" {
		b, err := base64.RawURLEncoding.DecodeString(nextToken)
		if err == nil {
			offset, err = strconv.Atoi(string(b))
		}
		if err != nil || offset < 0 || offset > len(items) {
			return nil, "", apiErr(CodeInvalidNextToken, "The service couldn't process your request because the NextToken is invalid.")
		}
	}
	end := offset + limit
	if limit <= 0 || end >= len(items) {
		return items[offset:], "", nil
	}
	return items[offset:end], base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(end))), nil
}
