// Package protocol implements the three CloudWatch wire protocols supported
// by the AWS SDKs and CLI, all mapped onto the same Go input/output shapes:
//
//   - AWS Query (form-encoded request, XML response), used by older SDKs and
//     the AWS CLI v1;
//   - AWS JSON 1.0 (X-Amz-Target: GraniteServiceVersion20100801.<Action>);
//   - Smithy RPC v2 CBOR (POST /service/GraniteServiceVersion20100801/operation/<Action>,
//     Smithy-Protocol: rpc-v2-cbor), the default of current SDKs.
//
// Shapes and error codes follow the CloudWatch API reference (2010-08-01).
package protocol

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/fxamacker/cbor/v2"
)

// Names used on the wire.
const (
	TargetPrefix   = "GraniteServiceVersion20100801"
	APIVersion     = "2010-08-01"
	XMLNamespace   = "http://monitoring.amazonaws.com/doc/2010-08-01/"
	JSONType       = "application/x-amz-json-1.0"
	CBORType       = "application/cbor"
	RPCv2PathStart = "/service/" + TargetPrefix + "/operation/"
)

// Timestamp is an AWS timestamp: epoch seconds (possibly fractional) in JSON
// and CBOR, ISO 8601 in the Query protocol and XML responses.
type Timestamp struct{ time.Time }

// UnmarshalJSON accepts epoch seconds (number) or an ISO 8601 string.
func (t *Timestamp) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "null" || s == "" {
		return nil
	}
	parsed, err := ParseTimestamp(s)
	if err != nil {
		return err
	}
	t.Time = parsed
	return nil
}

// MarshalJSON writes epoch seconds.
func (t Timestamp) MarshalJSON() ([]byte, error) {
	return []byte(strconv.FormatFloat(float64(t.UnixMilli())/1000, 'f', -1, 64)), nil
}

// UnmarshalCBOR accepts tag 1 epoch times, plain numbers and strings.
func (t *Timestamp) UnmarshalCBOR(b []byte) error {
	var tm time.Time
	if err := cbor.Unmarshal(b, &tm); err == nil {
		t.Time = tm.UTC()
		return nil
	}
	var f float64
	if err := cbor.Unmarshal(b, &f); err == nil {
		t.Time = epoch(f)
		return nil
	}
	var s string
	if err := cbor.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("invalid timestamp")
	}
	parsed, err := ParseTimestamp(s)
	t.Time = parsed
	return err
}

// MarshalCBOR writes a tag 1 epoch time (double seconds), as Smithy RPCv2 requires.
func (t Timestamp) MarshalCBOR() ([]byte, error) {
	return cbor.Marshal(cbor.Tag{Number: 1, Content: float64(t.UnixMilli()) / 1000})
}

// MarshalText writes ISO 8601 (XML responses).
func (t Timestamp) MarshalText() ([]byte, error) {
	return []byte(t.UTC().Format("2006-01-02T15:04:05.000Z")), nil
}

func epoch(f float64) time.Time {
	s, frac := math.Modf(f)
	return time.Unix(int64(s), int64(math.Round(frac*1e3))*1e6).UTC()
}

// ParseTimestamp parses epoch seconds or ISO 8601 / RFC 3339.
func ParseTimestamp(s string) (time.Time, error) {
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return epoch(f), nil
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02T15:04:05Z0700", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid timestamp %q", s)
}

// ---- inputs ----

// Dimension is a CloudWatch dimension.
type Dimension struct {
	Name  string `json:"Name" xml:"Name"`
	Value string `json:"Value" xml:"Value"`
}

// DimensionFilter is a ListMetrics dimension filter.
type DimensionFilter struct {
	Name  string  `json:"Name"`
	Value *string `json:"Value,omitempty"`
}

// StatisticSet is a pre-aggregated datum.
type StatisticSet struct {
	SampleCount *float64 `json:"SampleCount"`
	Sum         *float64 `json:"Sum"`
	Minimum     *float64 `json:"Minimum"`
	Maximum     *float64 `json:"Maximum"`
}

// MetricDatum is a PutMetricData datum.
type MetricDatum struct {
	MetricName        string        `json:"MetricName"`
	Dimensions        []Dimension   `json:"Dimensions,omitempty"`
	Timestamp         *Timestamp    `json:"Timestamp,omitempty"`
	Value             *float64      `json:"Value,omitempty"`
	StatisticValues   *StatisticSet `json:"StatisticValues,omitempty"`
	Values            []float64     `json:"Values,omitempty"`
	Counts            []float64     `json:"Counts,omitempty"`
	Unit              string        `json:"Unit,omitempty"`
	StorageResolution *int          `json:"StorageResolution,omitempty"`
}

// EntityMetricData is the PutMetricData EntityMetricData member (the entity
// itself is accepted and ignored).
type EntityMetricData struct {
	MetricData []MetricDatum `json:"MetricData,omitempty"`
}

// PutMetricDataInput is the PutMetricData request.
type PutMetricDataInput struct {
	Namespace        string             `json:"Namespace"`
	MetricData       []MetricDatum      `json:"MetricData,omitempty"`
	EntityMetricData []EntityMetricData `json:"EntityMetricData,omitempty"`
}

// ListMetricsInput is the ListMetrics request.
type ListMetricsInput struct {
	Namespace      string            `json:"Namespace,omitempty"`
	MetricName     string            `json:"MetricName,omitempty"`
	Dimensions     []DimensionFilter `json:"Dimensions,omitempty"`
	NextToken      string            `json:"NextToken,omitempty"`
	RecentlyActive string            `json:"RecentlyActive,omitempty"`
}

// Metric identifies a metric.
type Metric struct {
	Namespace  string      `json:"Namespace,omitempty" xml:"Namespace,omitempty"`
	MetricName string      `json:"MetricName,omitempty" xml:"MetricName,omitempty"`
	Dimensions []Dimension `json:"Dimensions" xml:"Dimensions>member"`
}

// MetricStat is a GetMetricData MetricStat.
type MetricStat struct {
	Metric Metric `json:"Metric" xml:"Metric"`
	Period int    `json:"Period" xml:"Period"`
	Stat   string `json:"Stat" xml:"Stat"`
	Unit   string `json:"Unit,omitempty" xml:"Unit,omitempty"`
}

// MetricDataQuery is one GetMetricData query.
type MetricDataQuery struct {
	ID         string      `json:"Id" xml:"Id"`
	MetricStat *MetricStat `json:"MetricStat,omitempty" xml:"MetricStat,omitempty"`
	Expression string      `json:"Expression,omitempty" xml:"Expression,omitempty"`
	Label      string      `json:"Label,omitempty" xml:"Label,omitempty"`
	ReturnData *bool       `json:"ReturnData,omitempty" xml:"ReturnData,omitempty"`
	Period     int         `json:"Period,omitempty" xml:"Period,omitempty"`
	AccountID  string      `json:"AccountId,omitempty" xml:"AccountId,omitempty"`
}

// GetMetricDataInput is the GetMetricData request.
type GetMetricDataInput struct {
	MetricDataQueries []MetricDataQuery `json:"MetricDataQueries"`
	StartTime         *Timestamp        `json:"StartTime"`
	EndTime           *Timestamp        `json:"EndTime"`
	NextToken         string            `json:"NextToken,omitempty"`
	ScanBy            string            `json:"ScanBy,omitempty"`
	MaxDatapoints     int               `json:"MaxDatapoints,omitempty"`
}

// GetMetricStatisticsInput is the GetMetricStatistics request.
type GetMetricStatisticsInput struct {
	Namespace          string      `json:"Namespace"`
	MetricName         string      `json:"MetricName"`
	Dimensions         []Dimension `json:"Dimensions,omitempty"`
	StartTime          *Timestamp  `json:"StartTime"`
	EndTime            *Timestamp  `json:"EndTime"`
	Period             int         `json:"Period"`
	Statistics         []string    `json:"Statistics,omitempty"`
	ExtendedStatistics []string    `json:"ExtendedStatistics,omitempty"`
	Unit               string      `json:"Unit,omitempty"`
}

// ---- outputs ----

// ListMetricsOutput is the ListMetrics response.
type ListMetricsOutput struct {
	Metrics   []Metric `json:"Metrics" xml:"Metrics>member"`
	NextToken string   `json:"NextToken,omitempty" xml:"NextToken,omitempty"`
}

// MessageData is a GetMetricData message.
type MessageData struct {
	Code  string `json:"Code" xml:"Code"`
	Value string `json:"Value" xml:"Value"`
}

// MetricDataResult is one GetMetricData result.
type MetricDataResult struct {
	ID         string        `json:"Id" xml:"Id"`
	Label      string        `json:"Label" xml:"Label"`
	Timestamps []Timestamp   `json:"Timestamps" xml:"Timestamps>member"`
	Values     []float64     `json:"Values" xml:"Values>member"`
	StatusCode string        `json:"StatusCode" xml:"StatusCode"`
	Messages   []MessageData `json:"Messages,omitempty" xml:"Messages>member,omitempty"`
}

// GetMetricDataOutput is the GetMetricData response.
type GetMetricDataOutput struct {
	MetricDataResults []MetricDataResult `json:"MetricDataResults" xml:"MetricDataResults>member"`
	NextToken         string             `json:"NextToken,omitempty" xml:"NextToken,omitempty"`
	Messages          []MessageData      `json:"Messages,omitempty" xml:"Messages>member,omitempty"`
}

// Datapoint is one GetMetricStatistics datapoint.
type Datapoint struct {
	Timestamp          Timestamp          `json:"Timestamp" xml:"Timestamp"`
	SampleCount        *float64           `json:"SampleCount,omitempty" xml:"SampleCount,omitempty"`
	Average            *float64           `json:"Average,omitempty" xml:"Average,omitempty"`
	Sum                *float64           `json:"Sum,omitempty" xml:"Sum,omitempty"`
	Minimum            *float64           `json:"Minimum,omitempty" xml:"Minimum,omitempty"`
	Maximum            *float64           `json:"Maximum,omitempty" xml:"Maximum,omitempty"`
	Unit               string             `json:"Unit,omitempty" xml:"Unit,omitempty"`
	ExtendedStatistics map[string]float64 `json:"ExtendedStatistics,omitempty" xml:"-"`
	// ExtendedStatisticsXML is the Query protocol form of ExtendedStatistics.
	ExtendedStatisticsXML []XMLEntry `json:"-" xml:"ExtendedStatistics>entry,omitempty"`
}

// XMLEntry is a map entry in a Query protocol XML response.
type XMLEntry struct {
	Key   string  `xml:"key"`
	Value float64 `xml:"value"`
}

// GetMetricStatisticsOutput is the GetMetricStatistics response.
type GetMetricStatisticsOutput struct {
	Label      string      `json:"Label" xml:"Label"`
	Datapoints []Datapoint `json:"Datapoints" xml:"Datapoints>member"`
}

// ---- alarms ----

// Tag is a resource tag.
type Tag struct {
	Key   string `json:"Key" xml:"Key"`
	Value string `json:"Value" xml:"Value"`
}

// PutMetricAlarmInput is the PutMetricAlarm request.
type PutMetricAlarmInput struct {
	AlarmName                        string            `json:"AlarmName"`
	AlarmDescription                 string            `json:"AlarmDescription,omitempty"`
	ActionsEnabled                   *bool             `json:"ActionsEnabled,omitempty"`
	OKActions                        []string          `json:"OKActions,omitempty"`
	AlarmActions                     []string          `json:"AlarmActions,omitempty"`
	InsufficientDataActions          []string          `json:"InsufficientDataActions,omitempty"`
	MetricName                       string            `json:"MetricName,omitempty"`
	Namespace                        string            `json:"Namespace,omitempty"`
	Statistic                        string            `json:"Statistic,omitempty"`
	ExtendedStatistic                string            `json:"ExtendedStatistic,omitempty"`
	Dimensions                       []Dimension       `json:"Dimensions,omitempty"`
	Period                           int               `json:"Period,omitempty"`
	Unit                             string            `json:"Unit,omitempty"`
	EvaluationPeriods                int               `json:"EvaluationPeriods,omitempty"`
	DatapointsToAlarm                *int              `json:"DatapointsToAlarm,omitempty"`
	Threshold                        *float64          `json:"Threshold,omitempty"`
	ComparisonOperator               string            `json:"ComparisonOperator,omitempty"`
	TreatMissingData                 string            `json:"TreatMissingData,omitempty"`
	EvaluateLowSampleCountPercentile string            `json:"EvaluateLowSampleCountPercentile,omitempty"`
	Metrics                          []MetricDataQuery `json:"Metrics,omitempty"`
	Tags                             []Tag             `json:"Tags,omitempty"`
	ThresholdMetricID                string            `json:"ThresholdMetricId,omitempty"`
}

// DescribeAlarmsInput is the DescribeAlarms request.
type DescribeAlarmsInput struct {
	AlarmNames          []string `json:"AlarmNames,omitempty"`
	AlarmNamePrefix     string   `json:"AlarmNamePrefix,omitempty"`
	AlarmTypes          []string `json:"AlarmTypes,omitempty"`
	ChildrenOfAlarmName string   `json:"ChildrenOfAlarmName,omitempty"`
	ParentsOfAlarmName  string   `json:"ParentsOfAlarmName,omitempty"`
	StateValue          string   `json:"StateValue,omitempty"`
	ActionPrefix        string   `json:"ActionPrefix,omitempty"`
	MaxRecords          int      `json:"MaxRecords,omitempty"`
	NextToken           string   `json:"NextToken,omitempty"`
}

// DescribeAlarmsForMetricInput is the DescribeAlarmsForMetric request.
type DescribeAlarmsForMetricInput struct {
	MetricName        string      `json:"MetricName"`
	Namespace         string      `json:"Namespace"`
	Statistic         string      `json:"Statistic,omitempty"`
	ExtendedStatistic string      `json:"ExtendedStatistic,omitempty"`
	Dimensions        []Dimension `json:"Dimensions,omitempty"`
	Period            int         `json:"Period,omitempty"`
	Unit              string      `json:"Unit,omitempty"`
}

// AlarmNamesInput is the request of DeleteAlarms, EnableAlarmActions and DisableAlarmActions.
type AlarmNamesInput struct {
	AlarmNames []string `json:"AlarmNames"`
}

// SetAlarmStateInput is the SetAlarmState request.
type SetAlarmStateInput struct {
	AlarmName       string `json:"AlarmName"`
	StateValue      string `json:"StateValue"`
	StateReason     string `json:"StateReason"`
	StateReasonData string `json:"StateReasonData,omitempty"`
}

// DescribeAlarmHistoryInput is the DescribeAlarmHistory request.
type DescribeAlarmHistoryInput struct {
	AlarmName          string     `json:"AlarmName,omitempty"`
	AlarmContributorID string     `json:"AlarmContributorId,omitempty"`
	AlarmTypes         []string   `json:"AlarmTypes,omitempty"`
	HistoryItemType    string     `json:"HistoryItemType,omitempty"`
	StartDate          *Timestamp `json:"StartDate,omitempty"`
	EndDate            *Timestamp `json:"EndDate,omitempty"`
	MaxRecords         int        `json:"MaxRecords,omitempty"`
	NextToken          string     `json:"NextToken,omitempty"`
	ScanBy             string     `json:"ScanBy,omitempty"`
}

// TagResourceInput is the TagResource request.
type TagResourceInput struct {
	ResourceARN string `json:"ResourceARN"`
	Tags        []Tag  `json:"Tags"`
}

// UntagResourceInput is the UntagResource request.
type UntagResourceInput struct {
	ResourceARN string   `json:"ResourceARN"`
	TagKeys     []string `json:"TagKeys"`
}

// ListTagsForResourceInput is the ListTagsForResource request.
type ListTagsForResourceInput struct {
	ResourceARN string `json:"ResourceARN"`
}

// MetricAlarm is a DescribeAlarms metric alarm.
type MetricAlarm struct {
	AlarmName                          string            `json:"AlarmName" xml:"AlarmName"`
	AlarmArn                           string            `json:"AlarmArn" xml:"AlarmArn"`
	AlarmDescription                   string            `json:"AlarmDescription,omitempty" xml:"AlarmDescription,omitempty"`
	AlarmConfigurationUpdatedTimestamp Timestamp         `json:"AlarmConfigurationUpdatedTimestamp" xml:"AlarmConfigurationUpdatedTimestamp"`
	ActionsEnabled                     bool              `json:"ActionsEnabled" xml:"ActionsEnabled"`
	OKActions                          []string          `json:"OKActions" xml:"OKActions>member"`
	AlarmActions                       []string          `json:"AlarmActions" xml:"AlarmActions>member"`
	InsufficientDataActions            []string          `json:"InsufficientDataActions" xml:"InsufficientDataActions>member"`
	StateValue                         string            `json:"StateValue" xml:"StateValue"`
	StateReason                        string            `json:"StateReason" xml:"StateReason"`
	StateReasonData                    string            `json:"StateReasonData,omitempty" xml:"StateReasonData,omitempty"`
	StateUpdatedTimestamp              Timestamp         `json:"StateUpdatedTimestamp" xml:"StateUpdatedTimestamp"`
	MetricName                         string            `json:"MetricName,omitempty" xml:"MetricName,omitempty"`
	Namespace                          string            `json:"Namespace,omitempty" xml:"Namespace,omitempty"`
	Statistic                          string            `json:"Statistic,omitempty" xml:"Statistic,omitempty"`
	ExtendedStatistic                  string            `json:"ExtendedStatistic,omitempty" xml:"ExtendedStatistic,omitempty"`
	Dimensions                         []Dimension       `json:"Dimensions" xml:"Dimensions>member"`
	Period                             int               `json:"Period,omitempty" xml:"Period,omitempty"`
	Unit                               string            `json:"Unit,omitempty" xml:"Unit,omitempty"`
	EvaluationPeriods                  int               `json:"EvaluationPeriods" xml:"EvaluationPeriods"`
	DatapointsToAlarm                  *int              `json:"DatapointsToAlarm,omitempty" xml:"DatapointsToAlarm,omitempty"`
	Threshold                          *float64          `json:"Threshold,omitempty" xml:"Threshold,omitempty"`
	ComparisonOperator                 string            `json:"ComparisonOperator" xml:"ComparisonOperator"`
	TreatMissingData                   string            `json:"TreatMissingData,omitempty" xml:"TreatMissingData,omitempty"`
	EvaluateLowSampleCountPercentile   string            `json:"EvaluateLowSampleCountPercentile,omitempty" xml:"EvaluateLowSampleCountPercentile,omitempty"`
	Metrics                            []MetricDataQuery `json:"Metrics,omitempty" xml:"Metrics>member,omitempty"`
	ThresholdMetricID                  string            `json:"ThresholdMetricId,omitempty" xml:"ThresholdMetricId,omitempty"`
	StateTransitionedTimestamp         Timestamp         `json:"StateTransitionedTimestamp" xml:"StateTransitionedTimestamp"`
}

// CompositeAlarm is a DescribeAlarms composite alarm (never returned: composite alarms are not supported).
type CompositeAlarm struct {
	AlarmName string `json:"AlarmName" xml:"AlarmName"`
}

// DescribeAlarmsOutput is the DescribeAlarms response.
type DescribeAlarmsOutput struct {
	CompositeAlarms []CompositeAlarm `json:"CompositeAlarms" xml:"CompositeAlarms>member"`
	MetricAlarms    []MetricAlarm    `json:"MetricAlarms" xml:"MetricAlarms>member"`
	NextToken       string           `json:"NextToken,omitempty" xml:"NextToken,omitempty"`
}

// DescribeAlarmsForMetricOutput is the DescribeAlarmsForMetric response.
type DescribeAlarmsForMetricOutput struct {
	MetricAlarms []MetricAlarm `json:"MetricAlarms" xml:"MetricAlarms>member"`
}

// AlarmHistoryItem is one DescribeAlarmHistory item.
type AlarmHistoryItem struct {
	AlarmName       string    `json:"AlarmName" xml:"AlarmName"`
	AlarmType       string    `json:"AlarmType" xml:"AlarmType"`
	Timestamp       Timestamp `json:"Timestamp" xml:"Timestamp"`
	HistoryItemType string    `json:"HistoryItemType" xml:"HistoryItemType"`
	HistorySummary  string    `json:"HistorySummary" xml:"HistorySummary"`
	HistoryData     string    `json:"HistoryData" xml:"HistoryData"`
}

// DescribeAlarmHistoryOutput is the DescribeAlarmHistory response.
type DescribeAlarmHistoryOutput struct {
	AlarmHistoryItems []AlarmHistoryItem `json:"AlarmHistoryItems" xml:"AlarmHistoryItems>member"`
	NextToken         string             `json:"NextToken,omitempty" xml:"NextToken,omitempty"`
}

// ListTagsForResourceOutput is the ListTagsForResource response.
type ListTagsForResourceOutput struct {
	Tags []Tag `json:"Tags" xml:"Tags>member"`
}

// EmptyOutput is the response of actions without output members (TagResource, UntagResource).
type EmptyOutput struct{}

// ---- dashboards ----

// PutDashboardInput is the PutDashboard request. DashboardBody is kept as
// received (byte for byte).
type PutDashboardInput struct {
	DashboardName string `json:"DashboardName"`
	DashboardBody string `json:"DashboardBody"`
}

// DashboardValidationMessage is a PutDashboard validation error or warning.
type DashboardValidationMessage struct {
	DataPath string `json:"DataPath,omitempty" xml:"DataPath,omitempty"`
	Message  string `json:"Message,omitempty" xml:"Message,omitempty"`
}

// PutDashboardOutput is the PutDashboard response.
type PutDashboardOutput struct {
	DashboardValidationMessages []DashboardValidationMessage `json:"DashboardValidationMessages" xml:"DashboardValidationMessages>member"`
}

// GetDashboardInput is the GetDashboard request.
type GetDashboardInput struct {
	DashboardName string `json:"DashboardName"`
}

// GetDashboardOutput is the GetDashboard response.
type GetDashboardOutput struct {
	DashboardArn  string `json:"DashboardArn" xml:"DashboardArn"`
	DashboardBody string `json:"DashboardBody" xml:"DashboardBody"`
	DashboardName string `json:"DashboardName" xml:"DashboardName"`
}

// ListDashboardsInput is the ListDashboards request.
type ListDashboardsInput struct {
	DashboardNamePrefix string `json:"DashboardNamePrefix,omitempty"`
	NextToken           string `json:"NextToken,omitempty"`
}

// DashboardEntry is one ListDashboards entry.
type DashboardEntry struct {
	DashboardName string    `json:"DashboardName" xml:"DashboardName"`
	DashboardArn  string    `json:"DashboardArn" xml:"DashboardArn"`
	LastModified  Timestamp `json:"LastModified" xml:"LastModified"`
	Size          int64     `json:"Size" xml:"Size"`
}

// ListDashboardsOutput is the ListDashboards response.
type ListDashboardsOutput struct {
	DashboardEntries []DashboardEntry `json:"DashboardEntries" xml:"DashboardEntries>member"`
	NextToken        string           `json:"NextToken,omitempty" xml:"NextToken,omitempty"`
}

// DeleteDashboardsInput is the DeleteDashboards request.
type DeleteDashboardsInput struct {
	DashboardNames []string `json:"DashboardNames"`
}
