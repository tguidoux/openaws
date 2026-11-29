package main

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCloudwatchResourceMapperSetsNamespace(t *testing.T) {
	for name, tc := range map[string]struct{ contentType, target, body string }{
		"query": {"application/x-www-form-urlencoded", "", "Action=PutMetricData&Version=2010-08-01&Namespace=App&MetricData.member.1.MetricName=m"},
		"json":  {"application/x-amz-json-1.0", "GraniteServiceVersion20100801.PutMetricData", `{"Namespace":"App","MetricData":[{"MetricName":"m"}]}`},
	} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		r.Header.Set("Content-Type", tc.contentType)
		if tc.target != "" {
			r.Header.Set("X-Amz-Target", tc.target)
		}
		target, err := cloudwatchResourceMapper()(r, []byte(tc.body))
		require.NoError(t, err, name)
		require.NotNil(t, target, name)
		assert.Equal(t, "PutMetricData", target.Action, name)
		assert.Equal(t, []string{"App"}, target.Context.Get("cloudwatch:namespace"), name)
		assert.Empty(t, target.Resources, name)
	}
}
