package tests

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/sns/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/sns"
	"github.com/tguidoux/openaws/pkgs/v1/sns/delivery"
)

type fixture struct {
	engine  *sns.Engine
	fake    *delivery.Fake
	handler http.Handler
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	fake := delivery.NewFake(100)
	providers := map[string]delivery.Provider{"FAKE": fake, "sqs": fake, "sms": fake}
	e, err := sns.New(memory.New(), sns.Options{Region: "us-east-1", AccountID: "123456789012", Secret: "s", Providers: providers})
	require.NoError(t, err)
	srv := ui.NewServer(0, e, fake, credentials.NewMemoryCredentialStore(), "http://localhost:9420", "us-east-1", "123456789012", true, log)
	srv.SetAuth(sharedui.Auth{Open: true}) // sign-in is covered in pkgs/v1/server/ui
	return &fixture{engine: e, fake: fake, handler: srv.Handler()}
}

func (f *fixture) get(t *testing.T, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func (f *fixture) post(t *testing.T, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://example.com")
	req.Host = "example.com"
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func TestPagesRender(t *testing.T) {
	f := newFixture(t)
	topic, err := f.engine.CreateTopic("orders", nil, nil)
	require.NoError(t, err)
	res, err := f.engine.Subscribe(topic.ARN, "sqs", "arn:aws:sqs:us-east-1:123456789012:q", nil)
	require.NoError(t, err)
	app, err := f.engine.CreatePlatformApplication("flutter", sns.PlatformFake, nil)
	require.NoError(t, err)
	_, err = f.engine.CreatePlatformEndpoint(app.ARN, "tok", "", map[string]string{"UserId": "alice"})
	require.NoError(t, err)
	_, err = f.engine.CreateAppKey(sns.AppKeyInput{ApplicationARNs: []string{app.ARN}, Topics: []string{"orders"}})
	require.NoError(t, err)
	_, err = f.engine.Publish(&sns.PublishInput{TargetUserID: "alice", Message: "hi"})
	require.NoError(t, err)
	f.engine.Flush()

	for path, want := range map[string]string{
		"/":              "orders",
		"/topics/orders": "arn:aws:sqs:us-east-1:123456789012:q",
		"/subscriptions": "orders",
		"/subscriptions/view?arn=" + url.QueryEscape(res.Subscription.ARN): "RawMessageDelivery",
		"/mobile":                   "flutter",
		"/mobile/apps/FAKE/flutter": "alice",
		"/users?id=alice":           "tok",
		"/appkeys":                  "osk_",
		"/send":                     "Send test notification",
		"/deliveries":               "success",
		"/inbox":                    "hi",
		"/sms":                      "Default SMS type",
		"/credentials":              "Credentials",
		"/metrics":                  "Metrics",
	} {
		rec := f.get(t, path)
		assert.Equal(t, http.StatusOK, rec.Code, path)
		assert.Contains(t, rec.Body.String(), want, path)
	}
	assert.Equal(t, http.StatusNotFound, f.get(t, "/topics/missing").Code)
}

func TestTopicForms(t *testing.T) {
	f := newFixture(t)
	rec := f.post(t, "/topics", url.Values{"name": {"events"}, "fifo": {"on"}, "contentDedup": {"on"}})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Equal(t, "/topics/events.fifo?success=Topic+created", rec.Header().Get("Location"))

	rec = f.post(t, "/topics", url.Values{"name": {"news"}})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	rec = f.post(t, "/topics/news/subscriptions", url.Values{"protocol": {"sqs"}, "endpoint": {"arn:aws:sqs:us-east-1:123456789012:q"},
		"filterPolicy": {`{"kind":["a"]}`}})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Contains(t, rec.Header().Get("Location"), "success=")
	rec = f.post(t, "/topics/news/publish", url.Values{"message": {"m"}, "attributes": {"kind=a\nn=number:3"}})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Contains(t, rec.Header().Get("Location"), "Published")
	f.engine.Flush()
	assert.Len(t, f.fake.Messages(), 1)

	rec = f.post(t, "/topics/news/publish", url.Values{"message": {"m"}, "attributes": {"broken"}})
	assert.Contains(t, rec.Header().Get("Location"), "error=")
	rec = f.post(t, "/topics/news/delete", nil)
	assert.Equal(t, "/?success=Topic+deleted", rec.Header().Get("Location"))
}

func TestMobileForms(t *testing.T) {
	f := newFixture(t)
	rec := f.post(t, "/mobile/apps", url.Values{"name": {"android"}, "platform": {"GCM"}, "credential": {"not json"}})
	assert.Contains(t, rec.Header().Get("Location"), "error=", "FCM credentials are validated")

	rec = f.post(t, "/mobile/vapid", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `<option value="WEBPUSH" selected>`)

	rec = f.post(t, "/mobile/apps", url.Values{"name": {"dev"}, "platform": {"FAKE"}})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Contains(t, rec.Header().Get("Location"), "/mobile/apps/FAKE/dev")
	rec = f.post(t, "/mobile/apps/FAKE/dev/endpoints", url.Values{"token": {"device-1"}, "userId": {"bob"}})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	eps, err := f.engine.UserEndpoints("bob")
	require.NoError(t, err)
	require.Len(t, eps, 1)

	rec = f.post(t, "/send", url.Values{"mode": {"user"}, "target": {"bob"}, "subject": {"T"}, "message": {"B"}, "data": {`{"route":"/x"}`}})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Contains(t, rec.Header().Get("Location"), "/deliveries?messageId=")
	f.engine.Flush()
	require.Len(t, f.fake.Messages(), 1)
	assert.JSONEq(t, `{"title":"T","body":"B","data":{"route":"/x"}}`, f.fake.Messages()[0].Body)

	rec = f.post(t, "/mobile/endpoints/toggle", url.Values{"arn": {eps[0].ARN}})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	ep, _ := f.engine.GetEndpoint(eps[0].ARN)
	assert.False(t, ep.Enabled)
}

func TestAppKeyFormShowsSecretsOnce(t *testing.T) {
	f := newFixture(t)
	app, err := f.engine.CreatePlatformApplication("flutter", sns.PlatformFake, nil)
	require.NoError(t, err)
	rec := f.post(t, "/appkeys", url.Values{"apps": {app.ARN}, "topics": {"news, alerts-*"}, "description": {"mobile"}})
	require.Equal(t, http.StatusOK, rec.Code, "secrets are rendered, never put in a redirect URL")
	body := rec.Body.String()
	assert.Contains(t, body, "New app key")
	assert.Contains(t, body, "User secret")
	keys, err := f.engine.ListAppKeys()
	require.NoError(t, err)
	require.Len(t, keys, 1)
	assert.Equal(t, []string{"news", "alerts-*"}, keys[0].Topics)

	rec = f.get(t, "/appkeys")
	assert.NotContains(t, rec.Body.String(), "New app key")

	rec = f.post(t, "/appkeys/"+keys[0].ID+"/usertoken", url.Values{"userId": {"alice"}})
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "User token for alice")
}
