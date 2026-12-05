package tests

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fxamacker/cbor/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
)

const account = "123456789012"

func newHandler() (*handlers.Handler, *cloudwatch.Engine) {
	e := cloudwatch.New(memory.New(), cloudwatch.Options{})
	return handlers.NewHandler(e, account, logger.New("test", logger.UncontextualLoggerType, slog.LevelError)), e
}

func doJSON(t *testing.T, h http.Handler, action string, body any) (*httptest.ResponseRecorder, map[string]any) {
	b, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(b)))
	req.Header.Set("X-Amz-Target", "GraniteServiceVersion20100801."+action)
	req.Header.Set("Content-Type", "application/x-amz-json-1.0")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func doCBOR(t *testing.T, h http.Handler, action string, body any) (*httptest.ResponseRecorder, map[string]any) {
	b, err := cbor.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/service/GraniteServiceVersion20100801/operation/"+action, strings.NewReader(string(b)))
	req.Header.Set("Smithy-Protocol", "rpc-v2-cbor")
	req.Header.Set("Content-Type", "application/cbor")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	if rec.Body.Len() > 0 {
		dm, err := cbor.DecOptions{DefaultMapType: reflect.TypeOf(map[string]any{})}.DecMode()
		require.NoError(t, err)
		require.NoError(t, dm.Unmarshal(rec.Body.Bytes(), &out))
	}
	return rec, out
}

func doQuery(h http.Handler, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestJSONPutListAndStatistics(t *testing.T) {
	h, _ := newHandler()
	now := time.Now().Truncate(time.Minute)
	rec, _ := doJSON(t, h, "PutMetricData", map[string]any{
		"Namespace": "App",
		"MetricData": []any{
			map[string]any{"MetricName": "Latency", "Unit": "Milliseconds", "Timestamp": float64(now.Unix()), "Values": []float64{10, 20}, "Counts": []float64{1, 3},
				"Dimensions": []any{map[string]string{"Name": "Service", "Value": "api"}}},
			map[string]any{"MetricName": "Latency", "Unit": "Milliseconds", "Timestamp": float64(now.Unix() + 1), "Value": 30,
				"Dimensions": []any{map[string]string{"Name": "Service", "Value": "api"}}},
		},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec, out := doJSON(t, h, "ListMetrics", map[string]any{"Namespace": "App"})
	require.Equal(t, http.StatusOK, rec.Code)
	metrics := out["Metrics"].([]any)
	require.Len(t, metrics, 1)
	assert.Equal(t, "Latency", metrics[0].(map[string]any)["MetricName"])

	rec, out = doJSON(t, h, "GetMetricStatistics", map[string]any{
		"Namespace": "App", "MetricName": "Latency", "Dimensions": []any{map[string]string{"Name": "Service", "Value": "api"}},
		"StartTime": now.Add(-time.Minute).Unix(), "EndTime": now.Add(time.Minute).Unix(), "Period": 60,
		"Statistics": []string{"Average", "SampleCount", "Maximum"}, "ExtendedStatistics": []string{"p50"},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	dps := out["Datapoints"].([]any)
	require.Len(t, dps, 1)
	dp := dps[0].(map[string]any)
	assert.Equal(t, 5.0, dp["SampleCount"])
	assert.Equal(t, 20.0, dp["Average"]) // (10 + 60 + 30) / 5
	assert.Equal(t, 30.0, dp["Maximum"])
	assert.Equal(t, "Milliseconds", dp["Unit"])
	assert.InDelta(t, 20, dp["ExtendedStatistics"].(map[string]any)["p50"], 0.5)
}

func TestCBORGetMetricData(t *testing.T) {
	h, _ := newHandler()
	now := time.Now().Truncate(time.Minute)
	ts := cbor.Tag{Number: 1, Content: float64(now.Unix())}
	rec, _ := doCBOR(t, h, "PutMetricData", map[string]any{"Namespace": "App", "MetricData": []any{
		map[string]any{"MetricName": "Hits", "Value": 2.0, "Timestamp": ts},
		map[string]any{"MetricName": "Hits", "Value": 3.0, "Timestamp": ts},
	}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "rpc-v2-cbor", rec.Header().Get("Smithy-Protocol"))

	rec, out := doCBOR(t, h, "GetMetricData", map[string]any{
		"StartTime": cbor.Tag{Number: 1, Content: float64(now.Add(-time.Hour).Unix())},
		"EndTime":   cbor.Tag{Number: 1, Content: float64(now.Add(time.Hour).Unix())},
		"MetricDataQueries": []any{
			map[string]any{"Id": "m1", "ReturnData": false, "MetricStat": map[string]any{"Metric": map[string]any{"Namespace": "App", "MetricName": "Hits"}, "Period": 60, "Stat": "Sum"}},
			map[string]any{"Id": "e1", "Expression": "m1 * 10", "Label": "x10"},
		},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	results := out["MetricDataResults"].([]any)
	require.Len(t, results, 1)
	r := results[0].(map[string]any)
	assert.Equal(t, "x10", r["Label"])
	assert.Equal(t, []any{50.0}, r["Values"])
	assert.Equal(t, "Complete", r["StatusCode"])
	// Timestamps are CBOR epoch-seconds tags.
	tsOut := r["Timestamps"].([]any)[0]
	tm, ok := tsOut.(time.Time)
	require.True(t, ok, "timestamp decoded as %T", tsOut)
	assert.Equal(t, now.Unix(), tm.Unix())
}

func TestQueryProtocol(t *testing.T) {
	h, _ := newHandler()
	now := time.Now().UTC().Truncate(time.Minute)
	rec := doQuery(h, url.Values{
		"Action": {"PutMetricData"}, "Version": {"2010-08-01"}, "Namespace": {"App"},
		"MetricData.member.1.MetricName": {"Errors"}, "MetricData.member.1.Value": {"4"},
		"MetricData.member.1.Timestamp":                {now.Format(time.RFC3339)},
		"MetricData.member.1.Dimensions.member.1.Name": {"Host"}, "MetricData.member.1.Dimensions.member.1.Value": {"a"},
		"MetricData.member.2.MetricName": {"Errors"}, "MetricData.member.2.StatisticValues.SampleCount": {"2"},
		"MetricData.member.2.StatisticValues.Sum": {"6"}, "MetricData.member.2.StatisticValues.Minimum": {"1"},
		"MetricData.member.2.StatisticValues.Maximum": {"5"}, "MetricData.member.2.Timestamp": {now.Format(time.RFC3339)},
		"MetricData.member.2.Dimensions.member.1.Name": {"Host"}, "MetricData.member.2.Dimensions.member.1.Value": {"a"},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "<PutMetricDataResponse")

	rec = doQuery(h, url.Values{"Action": {"ListMetrics"}, "Version": {"2010-08-01"}, "Dimensions.member.1.Name": {"Host"}})
	require.Equal(t, http.StatusOK, rec.Code)
	var lm struct {
		Result struct {
			Metrics []struct {
				MetricName string `xml:"MetricName"`
				Dimensions []struct {
					Name  string `xml:"Name"`
					Value string `xml:"Value"`
				} `xml:"Dimensions>member"`
			} `xml:"Metrics>member"`
		} `xml:"ListMetricsResult"`
	}
	require.NoError(t, xml.Unmarshal(rec.Body.Bytes(), &lm))
	require.Len(t, lm.Result.Metrics, 1)
	assert.Equal(t, "a", lm.Result.Metrics[0].Dimensions[0].Value)

	rec = doQuery(h, url.Values{"Action": {"GetMetricStatistics"}, "Version": {"2010-08-01"}, "Namespace": {"App"}, "MetricName": {"Errors"},
		"Dimensions.member.1.Name": {"Host"}, "Dimensions.member.1.Value": {"a"},
		"StartTime": {now.Add(-time.Minute).Format(time.RFC3339)}, "EndTime": {now.Add(time.Minute).Format(time.RFC3339)},
		"Period": {"60"}, "Statistics.member.1": {"Sum"}, "Statistics.member.2": {"Minimum"}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var gs struct {
		Result struct {
			Datapoints []struct {
				Sum     float64 `xml:"Sum"`
				Minimum float64 `xml:"Minimum"`
			} `xml:"Datapoints>member"`
		} `xml:"GetMetricStatisticsResult"`
	}
	require.NoError(t, xml.Unmarshal(rec.Body.Bytes(), &gs))
	require.Len(t, gs.Result.Datapoints, 1)
	assert.Equal(t, 10.0, gs.Result.Datapoints[0].Sum)
	assert.Equal(t, 1.0, gs.Result.Datapoints[0].Minimum)
}

func TestErrorsInEachProtocol(t *testing.T) {
	h, _ := newHandler()
	rec, out := doJSON(t, h, "PutMetricData", map[string]any{"Namespace": "App", "MetricData": []any{map[string]any{"MetricName": "x"}}})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "InvalidParameterCombinationException", out["__type"])
	assert.Equal(t, "InvalidParameterCombination;Sender", rec.Header().Get("X-Amzn-Query-Error"))

	rec, out = doCBOR(t, h, "PutMetricData", map[string]any{"MetricData": []any{}})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "com.amazonaws.cloudwatch#MissingRequiredParameterException", out["__type"])

	rec = doQuery(h, url.Values{"Action": {"PutCompositeAlarm"}, "Version": {"2010-08-01"}})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "<Code>InvalidAction</Code>")

	rec, out = doJSON(t, h, "GetMetricStatistics", map[string]any{"Namespace": "App", "MetricName": "x",
		"StartTime": 1, "EndTime": 2, "Period": 7, "Statistics": []string{"Sum"}})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "InvalidParameterValueException", out["__type"])

	rec, _ = doJSON(t, h, "PutMetricData", map[string]any{"Namespace": "AWS/EC2", "MetricData": []any{map[string]any{"MetricName": "x", "Value": 1}}})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestAccountIsolation(t *testing.T) {
	h, _ := newHandler()
	other := handlers.WithAccount(context.Background(), &credentials.Credential{AccountID: "999999999999"})
	b, _ := json.Marshal(map[string]any{"Namespace": "App", "MetricData": []any{map[string]any{"MetricName": "Secret", "Value": 1}}})
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(b))).WithContext(other)
	req.Header.Set("X-Amz-Target", "GraniteServiceVersion20100801.PutMetricData")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	_, out := doJSON(t, h, "ListMetrics", map[string]any{})
	assert.Empty(t, out["Metrics"], "default account must not see the other account's metrics")
}

func TestGetMetricDataPagination(t *testing.T) {
	h, _ := newHandler()
	now := time.Now().Truncate(time.Minute)
	var data []any
	for i := 0; i < 10; i++ {
		data = append(data, map[string]any{"MetricName": "M", "Value": i, "Timestamp": now.Add(-time.Duration(i) * time.Minute).Unix()})
	}
	rec, _ := doJSON(t, h, "PutMetricData", map[string]any{"Namespace": "App", "MetricData": data})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	q := map[string]any{"StartTime": now.Add(-time.Hour).Unix(), "EndTime": now.Add(time.Minute).Unix(), "MaxDatapoints": 4,
		"MetricDataQueries": []any{map[string]any{"Id": "m", "MetricStat": map[string]any{"Metric": map[string]any{"Namespace": "App", "MetricName": "M"}, "Period": 60, "Stat": "Sum"}}}}
	total := 0
	for page := 0; page < 5; page++ {
		_, out := doJSON(t, h, "GetMetricData", q)
		r := out["MetricDataResults"].([]any)[0].(map[string]any)
		total += len(r["Values"].([]any))
		next, _ := out["NextToken"].(string)
		if next == "" {
			break
		}
		q["NextToken"] = next
	}
	assert.Equal(t, 10, total)
}
