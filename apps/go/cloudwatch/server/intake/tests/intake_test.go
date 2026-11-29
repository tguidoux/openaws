package tests

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/snappy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	collectorpb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	grpccreds "google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/intake"
	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/otlpgrpc"
	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/promapi"
	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/statsdudp"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/promql"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
)

const defaultAccount = "123456789012"

type env struct {
	engine *cloudwatch.Engine
	auth   *intake.Authenticator
	sink   *intake.Sink
	srv    *httptest.Server
	cred   *credentials.Credential
}

func setup(t *testing.T) *env {
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	creds := credentials.NewMemoryCredentialStore()
	cred, err := creds.Create("test", "us-east-1", "222222222222")
	require.NoError(t, err)
	engine := cloudwatch.New(memory.New(), cloudwatch.Options{})
	auth := &intake.Authenticator{Credentials: creds, DefaultAccount: defaultAccount}
	sink := &intake.Sink{Engine: engine, Log: log}
	mux := http.NewServeMux()
	intake.Routes(mux, intake.Options{Sink: sink, Auth: auth, DatadogNamespace: "Datadog", OTLPNamespace: "OTLP",
		PrometheusNamespace: "Prometheus", DatadogEnabled: true, OTLPEnabled: true, RemoteWriteEnabled: true})
	(&promapi.API{Engine: engine, PromQL: &promql.Engine{}, Log: log, Account: func(r *http.Request) (string, error) {
		if u, p, ok := r.BasicAuth(); ok {
			return auth.AccountWithSecret(u, p)
		}
		return auth.Account(intake.OTLPKey(r.Header.Get))
	}}).Routes(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &env{engine: engine, auth: auth, sink: sink, srv: srv, cred: cred}
}

func (e *env) post(t *testing.T, path string, body []byte, headers map[string]string) *http.Response {
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+path, bytes.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func gz(b []byte) []byte {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	_, _ = w.Write(b)
	_ = w.Close()
	return buf.Bytes()
}

func TestDatadogSeriesAndAuth(t *testing.T) {
	e := setup(t)
	now := time.Now().Unix()
	body := []byte(fmt.Sprintf(`{"series":[{"metric":"app.requests","type":1,"points":[{"timestamp":%d,"value":3}],"tags":["env:dev"]}]}`, now))

	resp := e.post(t, "/api/v2/series", body, map[string]string{"DD-API-KEY": "wrong", "Content-Type": "application/json"})
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	// The (non-secret) access key ID alone is rejected unless AcceptAccessKeyID is set.
	resp = e.post(t, "/api/v2/series", body, map[string]string{"DD-API-KEY": e.cred.AccessKeyID})
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)

	resp = e.post(t, "/api/v2/series", gz(body), map[string]string{"DD-API-KEY": e.cred.SecretAccessKey, "Content-Type": "application/json", "Content-Encoding": "gzip"})
	require.Equal(t, http.StatusAccepted, resp.StatusCode)

	all, err := e.engine.AllSeries("222222222222")
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, "Datadog", all[0].Metric.Namespace)
	assert.Equal(t, "counter", all[0].Kind)

	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/api/v1/validate", nil)
	req.Header.Set("DD-API-KEY", e.cred.AccessKeyID+":"+e.cred.SecretAccessKey)
	vr, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	vr.Body.Close()
	assert.Equal(t, http.StatusOK, vr.StatusCode)
}

func otlpRequest(v float64) *collectorpb.ExportMetricsServiceRequest {
	return &collectorpb.ExportMetricsServiceRequest{ResourceMetrics: []*metricspb.ResourceMetrics{{
		Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{{Key: "service.name", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "shop"}}}}},
		ScopeMetrics: []*metricspb.ScopeMetrics{{Metrics: []*metricspb.Metric{{Name: "queue.size", Data: &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{
			DataPoints: []*metricspb.NumberDataPoint{{TimeUnixNano: uint64(time.Now().UnixNano()), Value: &metricspb.NumberDataPoint_AsDouble{AsDouble: v}}},
		}}}}}},
	}}}
}

func TestOTLPHTTP(t *testing.T) {
	e := setup(t)
	b, _ := proto.Marshal(otlpRequest(5))
	resp := e.post(t, "/v1/metrics", b, map[string]string{"Content-Type": "application/x-protobuf"})
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	resp = e.post(t, "/v1/metrics", gz(b), map[string]string{"Content-Type": "application/x-protobuf", "Content-Encoding": "gzip",
		"Authorization": "Bearer " + e.cred.SecretAccessKey})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "application/x-protobuf", resp.Header.Get("Content-Type"))
	all, _ := e.engine.AllSeries("222222222222")
	require.Len(t, all, 1)
	assert.Equal(t, "OTLP/shop", all[0].Metric.Namespace)

	jsonBody := `{"resourceMetrics":[{"scopeMetrics":[{"metrics":[{"name":"j","gauge":{"dataPoints":[{"timeUnixNano":"` +
		fmt.Sprint(time.Now().UnixNano()) + `","asInt":"2"}]}}]}]}]}`
	resp = e.post(t, "/v1/metrics", []byte(jsonBody), map[string]string{"Content-Type": "application/json", "api-key": e.cred.SecretAccessKey})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var out map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	all, _ = e.engine.AllSeries("222222222222")
	assert.Len(t, all, 2)
}

func TestOTLPGRPC(t *testing.T) {
	e := setup(t)
	proc := intake.NewOTLPProcessor(e.sink, "OTLP", nil)
	srv := otlpgrpc.New("127.0.0.1", 0, proc, e.auth, 4<<20, nil)
	go func() { _ = srv.Start() }()
	t.Cleanup(func() { _ = srv.Stop(context.Background()) })
	conn, err := grpc.NewClient(srv.Addr(), grpc.WithTransportCredentials(grpccreds.NewCredentials()))
	require.NoError(t, err)
	defer conn.Close()
	client := collectorpb.NewMetricsServiceClient(conn)

	_, err = client.Export(context.Background(), otlpRequest(1))
	assert.Equal(t, codes.Unauthenticated, status.Code(err))

	ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+e.cred.SecretAccessKey)
	_, err = client.Export(ctx, otlpRequest(1))
	require.NoError(t, err)
	all, _ := e.engine.AllSeries("222222222222")
	assert.Len(t, all, 1)
}

func remoteWriteBody(name string, v float64, ts int64) []byte {
	label := func(k, v string) []byte {
		var m []byte
		m = protowire.AppendTag(m, 1, protowire.BytesType)
		m = protowire.AppendString(m, k)
		m = protowire.AppendTag(m, 2, protowire.BytesType)
		m = protowire.AppendString(m, v)
		return protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), m)
	}
	var smp []byte
	smp = protowire.AppendTag(smp, 1, protowire.Fixed64Type)
	smp = protowire.AppendFixed64(smp, math.Float64bits(v))
	smp = protowire.AppendTag(smp, 2, protowire.VarintType)
	smp = protowire.AppendVarint(smp, uint64(ts))
	series := append(label("__name__", name), label("job", "node")...)
	series = append(series, protowire.AppendBytes(protowire.AppendTag(nil, 2, protowire.BytesType), smp)...)
	req := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), series)
	return snappy.Encode(nil, req)
}

func TestRemoteWriteAndPromQL(t *testing.T) {
	e := setup(t)
	now := time.Now()
	for i := 0; i < 5; i++ {
		ts := now.Add(time.Duration(i-5) * 15 * time.Second).UnixMilli()
		req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/api/v1/write", bytes.NewReader(remoteWriteBody("node_load1", float64(i), ts)))
		req.Header.Set("Content-Encoding", "snappy")
		req.Header.Set("Content-Type", "application/x-protobuf")
		req.SetBasicAuth(e.cred.AccessKeyID, e.cred.SecretAccessKey)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, http.StatusNoContent, resp.StatusCode)
	}

	get := func(path string) map[string]any {
		req, _ := http.NewRequest(http.MethodGet, e.srv.URL+path, nil)
		req.SetBasicAuth(e.cred.AccessKeyID, e.cred.SecretAccessKey)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		var out map[string]any
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
		require.Equal(t, "success", out["status"], "%v", out)
		return out
	}
	out := get("/api/v1/query?query=" + urlq(`node_load1{job="node"}`))
	result := out["data"].(map[string]any)["result"].([]any)
	require.Len(t, result, 1)
	m := result[0].(map[string]any)
	assert.Equal(t, "Prometheus", m["metric"].(map[string]any)["cloudwatch_namespace"])
	assert.Equal(t, "4", m["value"].([]any)[1])

	out = get(fmt.Sprintf("/api/v1/query_range?query=%s&start=%d&end=%d&step=15", urlq("max(node_load1)"), now.Add(-2*time.Minute).Unix(), now.Unix()))
	assert.Equal(t, "matrix", out["data"].(map[string]any)["resultType"])

	out = get("/api/v1/labels")
	assert.Contains(t, out["data"], "job")
	out = get("/api/v1/label/__name__/values")
	assert.Equal(t, []any{"node_load1"}, out["data"])
	out = get("/api/v1/series?match[]=" + urlq(`{job="node"}`))
	assert.Len(t, out["data"], 1)

	// Wrong password.
	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/api/v1/labels", nil)
	req.SetBasicAuth(e.cred.AccessKeyID, "nope")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

func urlq(s string) string {
	return strings.NewReplacer(" ", "%20", "{", "%7B", "}", "%7D", `"`, "%22", "=", "%3D", "(", "%28", ")", "%29").Replace(s)
}

func TestStatsDUDP(t *testing.T) {
	e := setup(t)
	srv := statsdudp.New("127.0.0.1", 0, "StatsD", defaultAccount, time.Hour, e.sink)
	go func() { _ = srv.Start() }()
	conn, err := net.Dial("udp", srv.Addr())
	require.NoError(t, err)
	_, err = conn.Write([]byte("hits:1|c|#env:dev\nhits:2|c|#env:dev\nbad line\nlat:5|ms"))
	require.NoError(t, err)
	conn.Close()
	require.Eventually(t, func() bool {
		srv.Flush()
		all, _ := e.engine.AllSeries(defaultAccount)
		return len(all) == 2
	}, 2*time.Second, 50*time.Millisecond)
	require.NoError(t, srv.Stop(context.Background()))
}
