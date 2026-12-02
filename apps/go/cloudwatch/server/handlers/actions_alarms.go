package handlers

import (
	"context"
	"errors"
	"net/http"

	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/protocol"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// alarmError maps engine errors of the alarm API to CloudWatch errors.
func alarmError(err error) *protocol.Error {
	var ae *cloudwatch.APIError
	if !errors.As(err, &ae) {
		return engineError(err)
	}
	e := &protocol.Error{Code: ae.Code, Message: ae.Msg, Status: http.StatusBadRequest, Sender: true}
	switch ae.Code {
	case cloudwatch.CodeResourceNotFound, cloudwatch.CodeResourceNotFoundException:
		e.Status = http.StatusNotFound
	}
	return e
}

func toAlarmDimensions(in []protocol.Dimension) []model.Dimension {
	if len(in) == 0 {
		return nil
	}
	return toDimensions(in)
}

func fromAlarmDimensions(in []model.Dimension) []protocol.Dimension {
	out := make([]protocol.Dimension, 0, len(in))
	for _, d := range in {
		out = append(out, protocol.Dimension{Name: d.Name, Value: d.Value})
	}
	return out
}

func toAlarmTags(in []protocol.Tag) []cloudwatch.Tag {
	if len(in) == 0 {
		return nil
	}
	out := make([]cloudwatch.Tag, len(in))
	for i, t := range in {
		out[i] = cloudwatch.Tag{Key: t.Key, Value: t.Value}
	}
	return out
}

func fromAlarmTags(in []cloudwatch.Tag) []protocol.Tag {
	out := make([]protocol.Tag, 0, len(in))
	for _, t := range in {
		out = append(out, protocol.Tag{Key: t.Key, Value: t.Value})
	}
	return out
}

func strs(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func toAlarmQueries(in []protocol.MetricDataQuery) []cloudwatch.AlarmQuery {
	if len(in) == 0 {
		return nil
	}
	out := make([]cloudwatch.AlarmQuery, len(in))
	for i, q := range in {
		aq := cloudwatch.AlarmQuery{ID: q.ID, Expression: q.Expression, Label: q.Label, ReturnData: q.ReturnData, Period: q.Period, AccountID: q.AccountID}
		if ms := q.MetricStat; ms != nil {
			aq.MetricStat = &cloudwatch.AlarmMetricStat{
				Metric: cloudwatch.AlarmMetric{Namespace: ms.Metric.Namespace, MetricName: ms.Metric.MetricName, Dimensions: toAlarmDimensions(ms.Metric.Dimensions)},
				Period: ms.Period, Stat: ms.Stat, Unit: ms.Unit,
			}
		}
		out[i] = aq
	}
	return out
}

func fromAlarmQueries(in []cloudwatch.AlarmQuery) []protocol.MetricDataQuery {
	if len(in) == 0 {
		return nil
	}
	out := make([]protocol.MetricDataQuery, len(in))
	for i, q := range in {
		pq := protocol.MetricDataQuery{ID: q.ID, Expression: q.Expression, Label: q.Label, ReturnData: q.ReturnData, Period: q.Period, AccountID: q.AccountID}
		if ms := q.MetricStat; ms != nil {
			pq.MetricStat = &protocol.MetricStat{
				Metric: protocol.Metric{Namespace: ms.Metric.Namespace, MetricName: ms.Metric.MetricName, Dimensions: fromAlarmDimensions(ms.Metric.Dimensions)},
				Period: ms.Period, Stat: ms.Stat, Unit: ms.Unit,
			}
		}
		out[i] = pq
	}
	return out
}

func fromAlarm(a cloudwatch.Alarm) protocol.MetricAlarm {
	return protocol.MetricAlarm{
		AlarmName:                          a.Name,
		AlarmArn:                           a.ARN,
		AlarmDescription:                   a.Description,
		AlarmConfigurationUpdatedTimestamp: protocol.Timestamp{Time: a.ConfigUpdated},
		ActionsEnabled:                     a.ActionsEnabled,
		OKActions:                          strs(a.OKActions),
		AlarmActions:                       strs(a.AlarmActions),
		InsufficientDataActions:            strs(a.InsufficientDataActions),
		StateValue:                         a.StateValue,
		StateReason:                        a.StateReason,
		StateReasonData:                    a.StateReasonData,
		StateUpdatedTimestamp:              protocol.Timestamp{Time: a.StateUpdated},
		MetricName:                         a.MetricName,
		Namespace:                          a.Namespace,
		Statistic:                          a.Statistic,
		ExtendedStatistic:                  a.ExtendedStatistic,
		Dimensions:                         fromAlarmDimensions(a.Dimensions),
		Period:                             a.Period,
		Unit:                               a.Unit,
		EvaluationPeriods:                  a.EvaluationPeriods,
		DatapointsToAlarm:                  a.DatapointsToAlarm,
		Threshold:                          a.Threshold,
		ComparisonOperator:                 a.ComparisonOperator,
		TreatMissingData:                   a.TreatMissingData,
		EvaluateLowSampleCountPercentile:   a.EvaluateLowSampleCountPercentile,
		Metrics:                            fromAlarmQueries(a.Metrics),
		ThresholdMetricID:                  a.ThresholdMetricID,
		StateTransitionedTimestamp:         protocol.Timestamp{Time: a.StateTransitioned},
	}
}

// ---- PutMetricAlarm ----

func (h *Handler) putMetricAlarm(ctx context.Context, req *protocol.Request) (any, *protocol.Error) {
	var in protocol.PutMetricAlarmInput
	if e := decode(req, &in); e != nil {
		return nil, e
	}
	a := cloudwatch.Alarm{
		Name:                             in.AlarmName,
		Description:                      in.AlarmDescription,
		ActionsEnabled:                   in.ActionsEnabled == nil || *in.ActionsEnabled,
		OKActions:                        in.OKActions,
		AlarmActions:                     in.AlarmActions,
		InsufficientDataActions:          in.InsufficientDataActions,
		Namespace:                        in.Namespace,
		MetricName:                       in.MetricName,
		Statistic:                        in.Statistic,
		ExtendedStatistic:                in.ExtendedStatistic,
		Dimensions:                       toAlarmDimensions(in.Dimensions),
		Period:                           in.Period,
		Unit:                             in.Unit,
		EvaluationPeriods:                in.EvaluationPeriods,
		DatapointsToAlarm:                in.DatapointsToAlarm,
		Threshold:                        in.Threshold,
		ComparisonOperator:               in.ComparisonOperator,
		TreatMissingData:                 in.TreatMissingData,
		EvaluateLowSampleCountPercentile: in.EvaluateLowSampleCountPercentile,
		Metrics:                          toAlarmQueries(in.Metrics),
		ThresholdMetricID:                in.ThresholdMetricID,
		Tags:                             toAlarmTags(in.Tags),
	}
	if _, err := h.engine.PutMetricAlarm(h.account(ctx), a); err != nil {
		return nil, alarmError(err)
	}
	return nil, nil
}

// ---- DescribeAlarms ----

func (h *Handler) describeAlarms(ctx context.Context, req *protocol.Request) (any, *protocol.Error) {
	var in protocol.DescribeAlarmsInput
	if e := decode(req, &in); e != nil {
		return nil, e
	}
	if in.MaxRecords < 0 || in.MaxRecords > 100 {
		return nil, protocol.InvalidParameterValue("The parameter MaxRecords must be between 1 and 100.")
	}
	if len(in.AlarmNames) > 100 {
		return nil, protocol.InvalidParameterValue("The collection AlarmNames must not have a size greater than 100.")
	}
	out := &protocol.DescribeAlarmsOutput{CompositeAlarms: []protocol.CompositeAlarm{}, MetricAlarms: []protocol.MetricAlarm{}}
	wantMetric := len(in.AlarmTypes) == 0
	for _, t := range in.AlarmTypes {
		switch t {
		case "MetricAlarm":
			wantMetric = true
		case "CompositeAlarm":
		default:
			return nil, alarmError(&cloudwatch.APIError{Code: cloudwatch.CodeValidationError, Msg: "The value " + t + " for parameter AlarmTypes is not valid."})
		}
	}
	// Composite alarms are not supported: they have no children or parents.
	if !wantMetric || in.ChildrenOfAlarmName != "" || in.ParentsOfAlarmName != "" {
		return out, nil
	}
	limit := in.MaxRecords
	if limit == 0 {
		limit = 50
	}
	alarms, next, err := h.engine.DescribeAlarms(h.account(ctx), cloudwatch.AlarmFilter{
		Names: in.AlarmNames, NamePrefix: in.AlarmNamePrefix, StateValue: in.StateValue, ActionPrefix: in.ActionPrefix,
	}, in.NextToken, limit)
	if err != nil {
		return nil, alarmError(err)
	}
	for _, a := range alarms {
		out.MetricAlarms = append(out.MetricAlarms, fromAlarm(a))
	}
	out.NextToken = next
	return out, nil
}

// ---- DescribeAlarmsForMetric ----

func (h *Handler) describeAlarmsForMetric(ctx context.Context, req *protocol.Request) (any, *protocol.Error) {
	var in protocol.DescribeAlarmsForMetricInput
	if e := decode(req, &in); e != nil {
		return nil, e
	}
	if in.MetricName == "" {
		return nil, protocol.MissingParameter("MetricName")
	}
	if in.Namespace == "" {
		return nil, protocol.MissingParameter("Namespace")
	}
	if in.Statistic != "" && in.ExtendedStatistic != "" {
		return nil, protocol.InvalidParameterCombination("Statistic and ExtendedStatistic cannot be specified together.")
	}
	alarms, err := h.engine.AlarmsForMetric(h.account(ctx), in.Namespace, in.MetricName, toDimensions(in.Dimensions),
		in.Statistic, in.ExtendedStatistic, in.Period, in.Unit)
	if err != nil {
		return nil, alarmError(err)
	}
	out := &protocol.DescribeAlarmsForMetricOutput{MetricAlarms: []protocol.MetricAlarm{}}
	for _, a := range alarms {
		out.MetricAlarms = append(out.MetricAlarms, fromAlarm(a))
	}
	return out, nil
}

// ---- DeleteAlarms, EnableAlarmActions, DisableAlarmActions ----

func (h *Handler) deleteAlarms(ctx context.Context, req *protocol.Request) (any, *protocol.Error) {
	var in protocol.AlarmNamesInput
	if e := decode(req, &in); e != nil {
		return nil, e
	}
	if err := h.engine.DeleteAlarms(h.account(ctx), in.AlarmNames); err != nil {
		return nil, alarmError(err)
	}
	return nil, nil
}

func (h *Handler) enableAlarmActions(ctx context.Context, req *protocol.Request) (any, *protocol.Error) {
	return h.setAlarmActions(ctx, req, true)
}

func (h *Handler) disableAlarmActions(ctx context.Context, req *protocol.Request) (any, *protocol.Error) {
	return h.setAlarmActions(ctx, req, false)
}

func (h *Handler) setAlarmActions(ctx context.Context, req *protocol.Request, enabled bool) (any, *protocol.Error) {
	var in protocol.AlarmNamesInput
	if e := decode(req, &in); e != nil {
		return nil, e
	}
	if err := h.engine.SetAlarmActionsEnabled(h.account(ctx), in.AlarmNames, enabled); err != nil {
		return nil, alarmError(err)
	}
	return nil, nil
}

// ---- SetAlarmState ----

func (h *Handler) setAlarmState(ctx context.Context, req *protocol.Request) (any, *protocol.Error) {
	var in protocol.SetAlarmStateInput
	if e := decode(req, &in); e != nil {
		return nil, e
	}
	if err := h.engine.SetAlarmState(h.account(ctx), in.AlarmName, in.StateValue, in.StateReason, in.StateReasonData); err != nil {
		return nil, alarmError(err)
	}
	return nil, nil
}

// ---- DescribeAlarmHistory ----

func (h *Handler) describeAlarmHistory(ctx context.Context, req *protocol.Request) (any, *protocol.Error) {
	var in protocol.DescribeAlarmHistoryInput
	if e := decode(req, &in); e != nil {
		return nil, e
	}
	if in.MaxRecords < 0 || in.MaxRecords > 100 {
		return nil, protocol.InvalidParameterValue("The parameter MaxRecords must be between 1 and 100.")
	}
	f := cloudwatch.HistoryFilter{AlarmName: in.AlarmName, Type: in.HistoryItemType}
	switch in.ScanBy {
	case "", "TimestampDescending":
	case "TimestampAscending":
		f.Ascending = true
	default:
		return nil, protocol.InvalidParameterValue("The value %s for parameter ScanBy is invalid.", in.ScanBy)
	}
	if in.StartDate != nil {
		f.Start = in.StartDate.Time
	}
	if in.EndDate != nil {
		f.End = in.EndDate.Time
	}
	out := &protocol.DescribeAlarmHistoryOutput{AlarmHistoryItems: []protocol.AlarmHistoryItem{}}
	wantMetric := len(in.AlarmTypes) == 0
	for _, t := range in.AlarmTypes {
		if t == "MetricAlarm" {
			wantMetric = true
		}
	}
	if !wantMetric {
		return out, nil
	}
	limit := in.MaxRecords
	if limit == 0 {
		limit = 100
	}
	items, next, err := h.engine.DescribeAlarmHistory(h.account(ctx), f, in.NextToken, limit)
	if err != nil {
		return nil, alarmError(err)
	}
	for _, it := range items {
		out.AlarmHistoryItems = append(out.AlarmHistoryItems, protocol.AlarmHistoryItem{
			AlarmName: it.AlarmName, AlarmType: it.AlarmType, Timestamp: protocol.Timestamp{Time: it.Timestamp},
			HistoryItemType: it.HistoryItemType, HistorySummary: it.HistorySummary, HistoryData: it.HistoryData,
		})
	}
	out.NextToken = next
	return out, nil
}

// ---- Tags ----

// checkARNAccount rejects ARNs of another account than the caller's.
func (h *Handler) checkARNAccount(ctx context.Context, arn string) *protocol.Error {
	if arn == "" {
		return protocol.MissingParameter("ResourceARN")
	}
	account, _, err := h.engine.ParseAlarmARN(arn)
	if err != nil {
		return alarmError(err)
	}
	if account != h.account(ctx) {
		return alarmError(&cloudwatch.APIError{Code: cloudwatch.CodeResourceNotFoundException, Msg: arn + " not found"})
	}
	return nil
}

func (h *Handler) tagResource(ctx context.Context, req *protocol.Request) (any, *protocol.Error) {
	var in protocol.TagResourceInput
	if e := decode(req, &in); e != nil {
		return nil, e
	}
	if e := h.checkARNAccount(ctx, in.ResourceARN); e != nil {
		return nil, e
	}
	if err := h.engine.TagAlarm(in.ResourceARN, toAlarmTags(in.Tags)); err != nil {
		return nil, alarmError(err)
	}
	return &protocol.EmptyOutput{}, nil
}

func (h *Handler) untagResource(ctx context.Context, req *protocol.Request) (any, *protocol.Error) {
	var in protocol.UntagResourceInput
	if e := decode(req, &in); e != nil {
		return nil, e
	}
	if e := h.checkARNAccount(ctx, in.ResourceARN); e != nil {
		return nil, e
	}
	if err := h.engine.UntagAlarm(in.ResourceARN, in.TagKeys); err != nil {
		return nil, alarmError(err)
	}
	return &protocol.EmptyOutput{}, nil
}

func (h *Handler) listTagsForResource(ctx context.Context, req *protocol.Request) (any, *protocol.Error) {
	var in protocol.ListTagsForResourceInput
	if e := decode(req, &in); e != nil {
		return nil, e
	}
	if e := h.checkARNAccount(ctx, in.ResourceARN); e != nil {
		return nil, e
	}
	tags, err := h.engine.AlarmTags(in.ResourceARN)
	if errors.Is(err, kv.ErrNotFound) {
		return nil, alarmError(&cloudwatch.APIError{Code: cloudwatch.CodeResourceNotFoundException, Msg: in.ResourceARN + " not found"})
	}
	if err != nil {
		return nil, alarmError(err)
	}
	return &protocol.ListTagsForResourceOutput{Tags: fromAlarmTags(tags)}, nil
}
