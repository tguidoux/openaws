package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	collectorpb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	grpccreds "google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/intake"
	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/otlpgrpc"
	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/promapi"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/promql"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth/iamauthtest"
)

const stsRegion = "us-east-1"

// stsEnv runs the intakes, the Prometheus API and OTLP/gRPC with OpenIAM,
// wired like main.go.
type stsEnv struct {
	iam    *iamauthtest.OpenIAM
	engine *cloudwatch.Engine
	srv    *httptest.Server
	grpc   collectorpb.MetricsServiceClient
	// grpcAddr is the OTLP/gRPC address (the :authority of calls).
	grpcAddr string
	// writer may push metrics; reader may only query them.
	writer, reader iamauthtest.Credentials
}

func setupSTS(t *testing.T) *stsEnv {
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	o := iamauthtest.New(t)
	enf := o.Enforcement("cloudwatch", nil)
	engine := cloudwatch.New(memory.New(), cloudwatch.Options{})
	auth := &intake.Authenticator{
		DefaultAccount: defaultAccount,
		IAM:            intake.OpenIAMKeys(enf, defaultAccount),
		SigV4:          intake.NewSigV4Verifier(nil, enf, stsRegion, 0, log),
	}
	sink := &intake.Sink{Engine: engine, Log: log}
	mux := http.NewServeMux()
	intake.Routes(mux, intake.Options{Sink: sink, Auth: auth, DatadogNamespace: "Datadog", OTLPNamespace: "OTLP",
		PrometheusNamespace: "Prometheus", DatadogEnabled: true, OTLPEnabled: true, RemoteWriteEnabled: true})
	prom := http.NewServeMux()
	(&promapi.API{Engine: engine, PromQL: &promql.Engine{}, Log: log, Account: auth.QueryAccount}).Routes(prom)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if promapi.IsPromAPIPath(r.URL.Path) && r.URL.Path != "/api/v1/write" && !(r.Method == http.MethodPost && r.URL.Path == "/api/v1/series") {
			prom.ServeHTTP(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	gs := otlpgrpc.New("127.0.0.1", 0, intake.NewOTLPProcessor(sink, "OTLP", nil), auth, 4<<20, nil)
	go func() { _ = gs.Start() }()
	t.Cleanup(func() { _ = gs.Stop(context.Background()) })
	conn, err := grpc.NewClient(gs.Addr(), grpc.WithTransportCredentials(grpccreds.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })

	return &stsEnv{
		iam: o, engine: engine, srv: srv, grpc: collectorpb.NewMetricsServiceClient(conn), grpcAddr: gs.Addr(),
		writer: o.Session(t, "alloy", "cloudwatch:PutMetricData"),
		reader: o.Session(t, "grafana", "cloudwatch:GetMetricData"),
	}
}

// do sends a request signed with c for service (unsigned when service is "").
func (e *stsEnv) do(t *testing.T, method, path string, body []byte, headers map[string]string, c iamauthtest.Credentials, service string) int {
	t.Helper()
	req, err := http.NewRequest(method, e.srv.URL+path, bytes.NewReader(body))
	require.NoError(t, err)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if service != "" {
		iamauthtest.Sign(t, req, body, c, service, stsRegion)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	return resp.StatusCode
}

func (e *stsEnv) series(t *testing.T) int {
	all, err := e.engine.AllSeries(iamauthtest.Account)
	require.NoError(t, err)
	return len(all)
}

// route is one intake or query route with its success status.
type route struct {
	method, path string
	body         []byte
	headers      map[string]string
	ok           int
	reads        bool
}

func routes() map[string]route {
	now := time.Now()
	otlp, _ := proto.Marshal(otlpRequest(1))
	dd := []byte(fmt.Sprintf(`{"series":[{"metric":"app.requests","type":1,"points":[{"timestamp":%d,"value":3}]}]}`, now.Unix()))
	return map[string]route{
		"remote_write": {method: http.MethodPost, path: "/api/v1/write", body: remoteWriteBody("node_load1", 1, now.UnixMilli()),
			headers: map[string]string{"Content-Encoding": "snappy", "Content-Type": "application/x-protobuf"}, ok: http.StatusNoContent},
		"otlp_http": {method: http.MethodPost, path: "/v1/metrics", body: otlp,
			headers: map[string]string{"Content-Type": "application/x-protobuf"}, ok: http.StatusOK},
		"datadog": {method: http.MethodPost, path: "/api/v2/series", body: dd,
			headers: map[string]string{"Content-Type": "application/json"}, ok: http.StatusAccepted},
		"promql": {method: http.MethodGet, path: "/api/v1/query?query=up", ok: http.StatusOK, reads: true},
	}
}

func TestIntakesAcceptWebIdentitySessions(t *testing.T) {
	e := setupSTS(t)
	for name, rt := range routes() {
		c := e.writer
		if rt.reads {
			c = e.reader
		}
		for _, service := range []string{"monitoring", "aps"} {
			assert.Equal(t, rt.ok, e.do(t, rt.method, rt.path, rt.body, rt.headers, c, service), "%s signed for %s", name, service)
		}
	}
	assert.Equal(t, 3, e.series(t), "metrics are stored in the role's account")
}

func TestIntakesRejectBadSessions(t *testing.T) {
	e := setupSTS(t)
	noToken := e.writer
	noToken.SessionToken = ""
	wrongToken := e.writer
	wrongToken.SessionToken = "not-the-token"
	for name, rt := range routes() {
		c, other := e.writer, e.reader
		if rt.reads {
			c, other = e.reader, e.writer
		}
		denied := http.StatusUnauthorized
		if strings.HasPrefix(rt.path, "/api/v2/") {
			denied = http.StatusForbidden // Datadog answers 403.
		}
		missing, wrong := noToken, wrongToken
		missing.AccessKeyID, missing.SecretAccessKey = c.AccessKeyID, c.SecretAccessKey
		wrong.AccessKeyID, wrong.SecretAccessKey = c.AccessKeyID, c.SecretAccessKey

		assert.Equal(t, denied, e.do(t, rt.method, rt.path, rt.body, rt.headers, c, ""), "%s: unsigned", name)
		assert.Equal(t, denied, e.do(t, rt.method, rt.path, rt.body, rt.headers, missing, "monitoring"), "%s: missing session token", name)
		assert.Equal(t, denied, e.do(t, rt.method, rt.path, rt.body, rt.headers, wrong, "monitoring"), "%s: wrong session token", name)
		assert.Equal(t, denied, e.do(t, rt.method, rt.path, rt.body, rt.headers, c, "sqs"), "%s: wrong signing service", name)
		assert.Equal(t, denied, e.do(t, rt.method, rt.path, rt.body, rt.headers, other, "monitoring"), "%s: the role lacks the action", name)
	}
	e.iam.Advance(2 * time.Hour)
	for name, rt := range routes() {
		c := e.writer
		if rt.reads {
			c = e.reader
		}
		assert.NotEqual(t, rt.ok, e.do(t, rt.method, rt.path, rt.body, rt.headers, c, "monitoring"), "%s: expired session", name)
	}
	assert.Equal(t, 0, e.series(t))
}

func TestIntakesAcceptSessionTokenWithAPIKeys(t *testing.T) {
	e := setupSTS(t)
	key := e.writer.AccessKeyID + ":" + e.writer.SecretAccessKey
	with := func(h map[string]string) map[string]string {
		out := map[string]string{"X-Amz-Security-Token": e.writer.SessionToken}
		for k, v := range h {
			out[k] = v
		}
		return out
	}
	otlp, _ := proto.Marshal(otlpRequest(1))
	dd := []byte(fmt.Sprintf(`{"series":[{"metric":"m","type":1,"points":[{"timestamp":%d,"value":3}]}]}`, time.Now().Unix()))

	assert.Equal(t, http.StatusOK, e.do(t, http.MethodPost, "/v1/metrics", otlp, with(map[string]string{"Content-Type": "application/x-protobuf", "Authorization": "Bearer " + key}), e.writer, ""))
	assert.Equal(t, http.StatusAccepted, e.do(t, http.MethodPost, "/api/v2/series", dd, with(map[string]string{"Content-Type": "application/json", "DD-API-KEY": key}), e.writer, ""))
	assert.Equal(t, http.StatusUnauthorized, e.do(t, http.MethodPost, "/v1/metrics", otlp, map[string]string{"Content-Type": "application/x-protobuf", "Authorization": "Bearer " + key}, e.writer, ""), "missing session token")

	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/api/v1/write", bytes.NewReader(remoteWriteBody("rw", 1, time.Now().UnixMilli())))
	req.Header.Set("Content-Encoding", "snappy")
	req.SetBasicAuth(e.writer.AccessKeyID, e.writer.SecretAccessKey)
	req.Header.Set("X-Amz-Security-Token", e.writer.SessionToken)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusNoContent, resp.StatusCode)

	// Grafana reads with basic auth + session token: GetMetricData is required.
	get := func(c iamauthtest.Credentials) int {
		req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/api/v1/labels", nil)
		req.SetBasicAuth(c.AccessKeyID, c.SecretAccessKey)
		req.Header.Set("X-Amz-Security-Token", c.SessionToken)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode
	}
	assert.Equal(t, http.StatusOK, get(e.reader))
	assert.Equal(t, http.StatusUnauthorized, get(e.writer), "the writer role lacks GetMetricData")
}

// grpcSigV4 signs an OTLP/gRPC Export call in its metadata, as a SigV4 gRPC
// client does (POST <authority>/<method>, UNSIGNED-PAYLOAD).
func grpcSigV4(t *testing.T, c iamauthtest.Credentials, service, authority string) context.Context {
	t.Helper()
	r, _ := http.NewRequest(http.MethodPost, "http://"+authority+otlpgrpc.ExportMethod, nil)
	iamauthtest.SignUnsignedPayload(t, r, c, service, stsRegion)
	md := metadata.MD{}
	for k, vs := range r.Header {
		md.Set(strings.ToLower(k), vs...)
	}
	return metadata.NewOutgoingContext(context.Background(), md)
}

func TestOTLPGRPCAcceptsSigV4Sessions(t *testing.T) {
	e := setupSTS(t)
	conn, addr := e.grpc, e.grpcAddr

	_, err := conn.Export(grpcSigV4(t, e.writer, "monitoring", addr), otlpRequest(1))
	require.NoError(t, err)
	_, err = conn.Export(grpcSigV4(t, e.writer, "aps", addr), otlpRequest(2))
	require.NoError(t, err)
	assert.Equal(t, 1, e.series(t))

	noToken := e.writer
	noToken.SessionToken = ""
	for name, ctx := range map[string]context.Context{
		"missing session token": grpcSigV4(t, noToken, "monitoring", addr),
		"wrong signing service": grpcSigV4(t, e.writer, "sqs", addr),
		"role lacks the action": grpcSigV4(t, e.reader, "monitoring", addr),
		"wrong authority":       grpcSigV4(t, e.writer, "monitoring", "evil:4317"),
	} {
		_, err := conn.Export(ctx, otlpRequest(1))
		assert.Equal(t, codes.Unauthenticated, status.Code(err), name)
	}

	// API key + session token in the metadata.
	ctx := metadata.AppendToOutgoingContext(context.Background(),
		"authorization", "Bearer "+e.writer.AccessKeyID+":"+e.writer.SecretAccessKey, "x-amz-security-token", e.writer.SessionToken)
	_, err = conn.Export(ctx, otlpRequest(3))
	require.NoError(t, err)

	e.iam.Advance(2 * time.Hour)
	_, err = conn.Export(grpcSigV4(t, e.writer, "monitoring", addr), otlpRequest(1))
	assert.Equal(t, codes.Unauthenticated, status.Code(err), "expired session")
}
