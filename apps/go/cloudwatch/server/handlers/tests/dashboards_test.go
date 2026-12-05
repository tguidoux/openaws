package tests

import (
	"encoding/xml"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A body as Terraform's jsonencode() sends it, with odd spacing and an
// openaws PromQL extension, so the byte-for-byte round trip is visible.
const dashboardBody = `{"widgets":[{"type":"metric","x":0,"y":0,"width":12,"height":6,"properties":{"region":"us-east-1","title":"CPU",  "metrics":[["App","CPU","host","web-1",{"stat":"p99"}],[{"expression":"rate(http_requests_total[5m])","queryLanguage":"PromQL"}],[{"expression":"SELECT AVG(CPU) FROM App GROUP BY host"}]]}},{"type":"text","x":12,"y":0,"width":12,"height":3,"properties":{"markdown":"# Hi"}}]}`

func TestDashboardsJSONRoundTrip(t *testing.T) {
	h, _ := newHandler()
	rec, out := doJSON(t, h, "PutDashboard", map[string]any{"DashboardName": "ops", "DashboardBody": dashboardBody})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []any{}, out["DashboardValidationMessages"])

	rec, out = doJSON(t, h, "GetDashboard", map[string]any{"DashboardName": "ops"})
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, dashboardBody, out["DashboardBody"])
	assert.Equal(t, "ops", out["DashboardName"])
	assert.Equal(t, "arn:aws:cloudwatch::"+account+":dashboard/ops", out["DashboardArn"])

	_, _ = doJSON(t, h, "PutDashboard", map[string]any{"DashboardName": "team-a", "DashboardBody": `{"widgets":[]}`})
	rec, out = doJSON(t, h, "ListDashboards", map[string]any{"DashboardNamePrefix": "team"})
	require.Equal(t, http.StatusOK, rec.Code)
	entries := out["DashboardEntries"].([]any)
	require.Len(t, entries, 1)
	e := entries[0].(map[string]any)
	assert.Equal(t, "team-a", e["DashboardName"])
	assert.EqualValues(t, len(`{"widgets":[]}`), e["Size"])
	assert.NotZero(t, e["LastModified"])

	rec, _ = doJSON(t, h, "DeleteDashboards", map[string]any{"DashboardNames": []string{"ops", "team-a"}})
	require.Equal(t, http.StatusOK, rec.Code)
	rec, out = doJSON(t, h, "GetDashboard", map[string]any{"DashboardName": "ops"})
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, "DashboardNotFoundError", out["__type"])
	assert.Equal(t, "ResourceNotFound;Sender", rec.Header().Get("X-Amzn-Query-Error"))
}

func TestDashboardsCBOR(t *testing.T) {
	h, _ := newHandler()
	rec, _ := doCBOR(t, h, "PutDashboard", map[string]any{"DashboardName": "ops", "DashboardBody": dashboardBody})
	require.Equal(t, http.StatusOK, rec.Code)
	rec, out := doCBOR(t, h, "GetDashboard", map[string]any{"DashboardName": "ops"})
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, dashboardBody, out["DashboardBody"])

	rec, out = doCBOR(t, h, "PutDashboard", map[string]any{"DashboardName": "bad", "DashboardBody": `{"widgets":[{"type":"metric","x":20,"width":12,"properties":{}}]}`})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "com.amazonaws.cloudwatch#DashboardInvalidInputError", out["__type"])
	assert.Equal(t, "InvalidParameterInput;Sender", rec.Header().Get("X-Amzn-Query-Error"))
	msgs, _ := out["dashboardValidationMessages"].([]any)
	require.NotEmpty(t, msgs)
	paths := []string{}
	for _, m := range msgs {
		paths = append(paths, m.(map[string]any)["DataPath"].(string))
	}
	assert.Contains(t, paths, "/widgets/0")
	assert.Contains(t, paths, "/widgets/0/properties")
}

func TestDashboardsQueryProtocol(t *testing.T) {
	h, _ := newHandler()
	rec := doQuery(h, url.Values{"Action": {"PutDashboard"}, "Version": {"2010-08-01"}, "DashboardName": {"ops"}, "DashboardBody": {dashboardBody}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "<PutDashboardResponse")

	rec = doQuery(h, url.Values{"Action": {"GetDashboard"}, "Version": {"2010-08-01"}, "DashboardName": {"ops"}})
	require.Equal(t, http.StatusOK, rec.Code)
	var got struct {
		Result struct {
			Body string `xml:"DashboardBody"`
		} `xml:"GetDashboardResult"`
	}
	require.NoError(t, xml.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, dashboardBody, got.Result.Body)

	rec = doQuery(h, url.Values{"Action": {"ListDashboards"}, "Version": {"2010-08-01"}})
	assert.Contains(t, rec.Body.String(), "<DashboardEntries><member><DashboardName>ops</DashboardName>")

	rec = doQuery(h, url.Values{"Action": {"PutDashboard"}, "Version": {"2010-08-01"}, "DashboardName": {"bad"}, "DashboardBody": {"{nope"}})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "<Code>InvalidParameterInput</Code>")
	assert.Contains(t, rec.Body.String(), "<DashboardValidationMessages><member><DataPath></DataPath><Message>Invalid JSON")

	rec = doQuery(h, url.Values{"Action": {"DeleteDashboards"}, "Version": {"2010-08-01"}, "DashboardNames.member.1": {"ops"}, "DashboardNames.member.2": {"missing"}})
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), "<Code>ResourceNotFound</Code>")
	// The existing dashboard is deleted even though another one is missing.
	rec = doQuery(h, url.Values{"Action": {"GetDashboard"}, "Version": {"2010-08-01"}, "DashboardName": {"ops"}})
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestDashboardNameValidation(t *testing.T) {
	h, _ := newHandler()
	rec, out := doJSON(t, h, "PutDashboard", map[string]any{"DashboardName": "bad name", "DashboardBody": `{"widgets":[]}`})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "DashboardInvalidInputError", out["__type"])
	rec, out = doJSON(t, h, "PutDashboard", map[string]any{"DashboardBody": `{"widgets":[]}`})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "MissingRequiredParameterException", out["__type"])
	rec, _ = doJSON(t, h, "ListDashboards", map[string]any{"DashboardNamePrefix": "a b"})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}
