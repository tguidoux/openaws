package tests

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/admin"
	"github.com/tguidoux/openaws/pkgs/v1/server/console"
)

type fakeConsole struct {
	mu    sync.Mutex
	auth  []string
	regs  []console.Registration
	srv   *httptest.Server
	reply int
}

func newFakeConsole(t *testing.T) *fakeConsole {
	f := &fakeConsole{reply: http.StatusNoContent}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != console.RegisterPath || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		var reg console.Registration
		_ = json.NewDecoder(r.Body).Decode(&reg)
		f.mu.Lock()
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		f.regs = append(f.regs, reg)
		reply := f.reply
		f.mu.Unlock()
		w.WriteHeader(reply)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeConsole) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.regs)
}

func testLog() logger.LoggerInterface {
	return logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
}

func TestHeartbeatSendsRegistrationWithToken(t *testing.T) {
	f := newFakeConsole(t)
	reg := console.Registration{Name: "sqs", Title: "OpenSQS", APIURL: "http://sqs:9324", UIURL: "http://sqs:9325", AdminAPI: true}
	r := console.NewRegistrar(console.Config{URL: f.srv.URL, Token: "tok"}, reg, testLog())

	require.NoError(t, r.Heartbeat(context.Background()))
	require.Equal(t, 1, f.count())
	assert.Equal(t, "Bearer tok", f.auth[0])
	assert.Equal(t, reg, f.regs[0])
}

func TestHeartbeatReportsConsoleErrors(t *testing.T) {
	f := newFakeConsole(t)
	f.reply = http.StatusUnauthorized
	r := console.NewRegistrar(console.Config{URL: f.srv.URL}, console.Registration{Name: "sqs", APIURL: "http://x"}, testLog())
	assert.ErrorContains(t, r.Heartbeat(context.Background()), "401")
}

func TestRunRepeatsUntilCancelled(t *testing.T) {
	f := newFakeConsole(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	r := console.NewRegistrar(console.Config{URL: f.srv.URL}, console.Registration{Name: "sqs", APIURL: "http://x"}, testLog()).WithInterval(10 * time.Millisecond)
	go func() { r.Run(ctx); close(done) }()
	assert.Eventually(t, func() bool { return f.count() >= 3 }, 2*time.Second, 5*time.Millisecond)
	cancel()
	<-done
}

func TestStartIsNoopWithoutURL(t *testing.T) {
	stop := console.Start(console.Config{}, console.Registration{Name: "sqs"}, testLog())
	stop()
}

func TestRegistrationValidate(t *testing.T) {
	assert.NoError(t, console.Registration{Name: "sqs", APIURL: "http://sqs:9324"}.Validate())
	assert.Error(t, console.Registration{Name: "sqs"}.Validate())
	assert.Error(t, console.Registration{Name: "sqs", APIURL: "javascript:alert(1)"}.Validate())
	assert.Error(t, console.Registration{Name: "sqs", APIURL: "http://x", UIURL: "file:///etc/passwd"}.Validate())
}

func TestSetupWiresAdminAPIAndRegistration(t *testing.T) {
	f := newFakeConsole(t)
	api := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	h, stop := console.Setup(console.Integration{
		Token:   "shared-token",
		Console: console.Config{URL: f.srv.URL, UIURL: "http://sqs:9325"},
	}, console.Service{
		Name: "sqs", Title: "OpenSQS", Region: "us-east-1",
		DefaultAPIURL: "http://localhost:9324", Credentials: credentials.NewMemoryCredentialStore(),
	}, api, testLog())
	defer stop()

	srv := httptest.NewServer(h)
	defer srv.Close()
	info, err := admin.NewClient(srv.URL, "shared-token").Info(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "sqs", info.Service)

	resp, err := http.Get(srv.URL + "/")
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusTeapot, resp.StatusCode)

	assert.Eventually(t, func() bool { return f.count() >= 1 }, 2*time.Second, 10*time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Equal(t, "Bearer shared-token", f.auth[0], "the shared token authenticates registration")
	assert.Equal(t, "http://localhost:9324", f.regs[0].APIURL)
	assert.Equal(t, "http://localhost:9324", f.regs[0].PublicURL, "public URL defaults to the node address")
	assert.Equal(t, "http://sqs:9325", f.regs[0].UIURL)
	assert.True(t, f.regs[0].AdminAPI)
}

func TestHTTPURL(t *testing.T) {
	assert.Equal(t, "http://localhost:9324", console.HTTPURL("localhost:9324", false))
	assert.Equal(t, "https://sqs.example.com", console.HTTPURL("sqs.example.com", true))
	assert.Equal(t, "https://x", console.HTTPURL("https://x", false))
	assert.Equal(t, "", console.HTTPURL("", false))
}

func TestRunRetriesQuicklyUntilConsoleIsUp(t *testing.T) {
	f := newFakeConsole(t)
	f.mu.Lock()
	f.reply = http.StatusServiceUnavailable
	f.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// A long interval: only the fast retry path can make progress in time.
	r := console.NewRegistrar(console.Config{URL: f.srv.URL}, console.Registration{Name: "sqs", APIURL: "http://x"}, testLog()).WithInterval(time.Hour)
	go r.Run(ctx)
	assert.Eventually(t, func() bool { return f.count() >= 2 }, 5*time.Second, 20*time.Millisecond)
}
