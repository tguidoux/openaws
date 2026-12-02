package tests

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/sns/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/sns"
	"github.com/tguidoux/openaws/pkgs/v1/sns/delivery"
)

type fixture struct {
	t      *testing.T
	engine *sns.Engine
	fake   *delivery.Fake
	srv    *httptest.Server
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	fake := delivery.NewFake(100)
	providers := map[string]delivery.Provider{}
	for _, k := range []string{"http", "https", "sqs", "email", "email-json", "sms", "GCM", "APNS", "APNS_SANDBOX", "WEBPUSH", "FAKE"} {
		providers[k] = fake
	}
	e, err := sns.New(memory.New(), sns.Options{Region: "us-east-1", AccountID: "123456789012", Secret: "s", PublicURL: "http://sns.test", Providers: providers})
	require.NoError(t, err)
	h := handlers.NewHandler(e, logger.New("test", logger.UncontextualLoggerType), handlers.Options{CORSAllowedOrigins: []string{"http://app.test"}})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &fixture{t: t, engine: e, fake: fake, srv: srv}
}

// query sends a Query protocol request.
func (f *fixture) query(action string, kv ...string) (int, string) {
	f.t.Helper()
	form := url.Values{"Action": {action}, "Version": {"2010-03-31"}}
	for i := 0; i < len(kv); i += 2 {
		form.Set(kv[i], kv[i+1])
	}
	resp, err := http.Post(f.srv.URL+"/", "application/x-www-form-urlencoded", strings.NewReader(form.Encode()))
	require.NoError(f.t, err)
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

// jsonCall sends a JSON 1.0 protocol request.
func (f *fixture) jsonCall(action string, in any) (int, map[string]any) {
	f.t.Helper()
	data, _ := json.Marshal(in)
	req, _ := http.NewRequest(http.MethodPost, f.srv.URL+"/", bytes.NewReader(data))
	req.Header.Set("X-Amz-Target", "AmazonSNS."+action)
	req.Header.Set("Content-Type", "application/x-amz-json-1.0")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(f.t, err)
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (f *fixture) ext(method, path, appKey string, in any) (int, map[string]any) {
	f.t.Helper()
	var body io.Reader
	if in != nil {
		data, _ := json.Marshal(in)
		body = bytes.NewReader(data)
	}
	req, _ := http.NewRequest(method, f.srv.URL+path, body)
	if appKey != "" {
		req.Header.Set(handlers.AppKeyHeader, appKey)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(f.t, err)
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func xmlValue(body, tag string) string {
	m := regexp.MustCompile("<" + tag + ">([^<]*)</" + tag + ">").FindStringSubmatch(body)
	if m == nil {
		return ""
	}
	return m[1]
}

func TestQueryTopicAndPublish(t *testing.T) {
	f := newFixture(t)
	status, body := f.query("CreateTopic", "Name", "orders",
		"Attributes.entry.1.key", "DisplayName", "Attributes.entry.1.value", "Orders",
		"Tags.member.1.Key", "team", "Tags.member.1.Value", "shop")
	require.Equal(t, http.StatusOK, status, body)
	assert.Contains(t, body, `<CreateTopicResponse xmlns="http://sns.amazonaws.com/doc/2010-03-31/">`)
	topicARN := xmlValue(body, "TopicArn")
	assert.Equal(t, "arn:aws:sns:us-east-1:123456789012:orders", topicARN)
	assert.NotEmpty(t, xmlValue(body, "RequestId"))

	status, body = f.query("GetTopicAttributes", "TopicArn", topicARN)
	require.Equal(t, http.StatusOK, status)
	assert.Contains(t, body, "<entry><key>DisplayName</key><value>Orders</value></entry>")

	status, body = f.query("ListTagsForResource", "ResourceArn", topicARN)
	require.Equal(t, http.StatusOK, status)
	assert.Contains(t, body, "<Tags><member><Key>team</Key><Value>shop</Value></member></Tags>")

	status, body = f.query("Subscribe", "TopicArn", topicARN, "Protocol", "sqs", "Endpoint", "arn:aws:sqs:us-east-1:123456789012:q",
		"Attributes.entry.1.key", "RawMessageDelivery", "Attributes.entry.1.value", "true")
	require.Equal(t, http.StatusOK, status, body)
	subARN := xmlValue(body, "SubscriptionArn")
	assert.True(t, strings.HasPrefix(subARN, topicARN+":"))

	status, body = f.query("Publish", "TopicArn", topicARN, "Message", "hello", "Subject", "s",
		"MessageAttributes.entry.1.Name", "kind", "MessageAttributes.entry.1.Value.DataType", "String",
		"MessageAttributes.entry.1.Value.StringValue", "created")
	require.Equal(t, http.StatusOK, status, body)
	assert.NotEmpty(t, xmlValue(body, "MessageId"))
	f.engine.Flush()
	msgs := f.fake.Messages()
	require.Len(t, msgs, 1)
	assert.Equal(t, "hello", msgs[0].Body)

	status, body = f.query("ListSubscriptionsByTopic", "TopicArn", topicARN)
	require.Equal(t, http.StatusOK, status)
	assert.Contains(t, body, "<Protocol>sqs</Protocol>")

	status, body = f.query("GetSubscriptionAttributes", "SubscriptionArn", subARN)
	require.Equal(t, http.StatusOK, status)
	assert.Contains(t, body, "<key>RawMessageDelivery</key><value>true</value>")

	status, _ = f.query("Unsubscribe", "SubscriptionArn", subARN)
	assert.Equal(t, http.StatusOK, status)
	status, _ = f.query("DeleteTopic", "TopicArn", topicARN)
	assert.Equal(t, http.StatusOK, status)
}

func TestQueryErrors(t *testing.T) {
	f := newFixture(t)
	status, body := f.query("Bogus")
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "InvalidAction", xmlValue(body, "Code"))
	assert.Contains(t, body, "<ErrorResponse")

	status, body = f.query("GetTopicAttributes", "TopicArn", "arn:aws:sns:us-east-1:123456789012:missing")
	assert.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, "NotFound", xmlValue(body, "Code"))
	assert.Equal(t, "Sender", xmlValue(body, "Type"))

	status, body = f.query("CreateTopic")
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "InvalidParameter", xmlValue(body, "Code"))
}

func TestQueryPublishBatch(t *testing.T) {
	f := newFixture(t)
	_, body := f.query("CreateTopic", "Name", "batch")
	arn := xmlValue(body, "TopicArn")
	status, body := f.query("PublishBatch", "TopicArn", arn,
		"PublishBatchRequestEntries.member.1.Id", "a", "PublishBatchRequestEntries.member.1.Message", "one",
		"PublishBatchRequestEntries.member.2.Id", "b", "PublishBatchRequestEntries.member.2.Message", "",
		"PublishBatchRequestEntries.member.2.Subject", "x")
	require.Equal(t, http.StatusOK, status, body)
	assert.Contains(t, body, "<Successful><member><Id>a</Id>")
	assert.Contains(t, body, "<Failed><member><Id>b</Id><Code>InvalidParameter</Code>")
}

func TestQueryMobilePush(t *testing.T) {
	f := newFixture(t)
	status, body := f.query("CreatePlatformApplication", "Name", "dev", "Platform", "FAKE")
	require.Equal(t, http.StatusOK, status, body)
	appARN := xmlValue(body, "PlatformApplicationArn")
	status, body = f.query("CreatePlatformEndpoint", "PlatformApplicationArn", appARN, "Token", "device-1", "CustomUserData", "alice's phone",
		"Attributes.entry.1.key", "UserId", "Attributes.entry.1.value", "alice")
	require.Equal(t, http.StatusOK, status, body)
	epARN := xmlValue(body, "EndpointArn")

	status, body = f.query("GetEndpointAttributes", "EndpointArn", epARN)
	require.Equal(t, http.StatusOK, status)
	assert.Contains(t, body, "<key>Token</key><value>device-1</value>")
	assert.Contains(t, body, "<key>UserId</key><value>alice</value>")

	status, body = f.query("Publish", "TargetArn", epARN, "MessageStructure", "json", "Message", `{"default":"hi","FAKE":"{\"custom\":true}"}`)
	require.Equal(t, http.StatusOK, status, body)
	status, body = f.query("Publish", "TargetUserId", "alice", "Message", "for alice")
	require.Equal(t, http.StatusOK, status, body)
	f.engine.Flush()
	msgs := f.fake.Messages()
	require.Len(t, msgs, 2)
	assert.Equal(t, `{"custom":true}`, msgs[1].Body)
	assert.Contains(t, msgs[0].Body, "for alice")

	status, body = f.query("ListEndpointsByPlatformApplication", "PlatformApplicationArn", appARN)
	require.Equal(t, http.StatusOK, status)
	assert.Contains(t, body, epARN)
	status, body = f.query("ListPlatformApplications")
	require.Equal(t, http.StatusOK, status)
	assert.Contains(t, body, appARN)
	status, _ = f.query("DeletePlatformApplication", "PlatformApplicationArn", appARN)
	assert.Equal(t, http.StatusOK, status)
}

func TestQuerySMS(t *testing.T) {
	f := newFixture(t)
	require.NoError(t, f.engine.OptOut("+15555550100"))
	status, body := f.query("CheckIfPhoneNumberIsOptedOut", "phoneNumber", "+15555550100")
	require.Equal(t, http.StatusOK, status, body)
	assert.Equal(t, "true", xmlValue(body, "isOptedOut"))
	status, body = f.query("ListPhoneNumbersOptedOut")
	require.Equal(t, http.StatusOK, status)
	assert.Contains(t, body, "<phoneNumbers><member>+15555550100</member></phoneNumbers>")
	status, _ = f.query("OptInPhoneNumber", "phoneNumber", "+15555550100")
	assert.Equal(t, http.StatusOK, status)
	status, _ = f.query("SetSMSAttributes", "attributes.entry.1.key", "DefaultSMSType", "attributes.entry.1.value", "Transactional")
	assert.Equal(t, http.StatusOK, status)
	_, body = f.query("GetSMSAttributes")
	assert.Contains(t, body, "<key>DefaultSMSType</key><value>Transactional</value>")
}

func TestJSONProtocol(t *testing.T) {
	f := newFixture(t)
	status, out := f.jsonCall("CreateTopic", map[string]any{"Name": "j", "Tags": []map[string]string{{"Key": "a", "Value": "b"}}})
	require.Equal(t, http.StatusOK, status, out)
	arn := out["TopicArn"].(string)
	status, out = f.jsonCall("Subscribe", map[string]any{"TopicArn": arn, "Protocol": "sqs", "Endpoint": "arn:aws:sqs:us-east-1:123456789012:q"})
	require.Equal(t, http.StatusOK, status, out)
	status, out = f.jsonCall("Publish", map[string]any{"TopicArn": arn, "Message": "m",
		"MessageAttributes": map[string]any{"n": map[string]string{"DataType": "Number", "StringValue": "5"}}})
	require.Equal(t, http.StatusOK, status, out)
	assert.NotEmpty(t, out["MessageId"])
	status, out = f.jsonCall("ListTopics", map[string]any{})
	require.Equal(t, http.StatusOK, status)
	assert.Len(t, out["Topics"], 1)
	status, out = f.jsonCall("GetTopicAttributes", map[string]any{"TopicArn": arn})
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, arn, out["Attributes"].(map[string]any)["TopicArn"])

	status, out = f.jsonCall("GetTopicAttributes", map[string]any{"TopicArn": arn + "x"})
	assert.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, "com.amazonaws.sns#NotFound", out["__type"])
	status, out = f.jsonCall("Nope", map[string]any{})
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "com.amazonaws.sns#UnknownOperationException", out["__type"])
}

func TestSubscriptionConfirmationLink(t *testing.T) {
	f := newFixture(t)
	topic, err := f.engine.CreateTopic("hooks", nil, nil)
	require.NoError(t, err)
	res, err := f.engine.Subscribe(topic.ARN, "https", "https://example.com/hook", nil)
	require.NoError(t, err)
	f.engine.Flush()
	var env map[string]string
	require.NoError(t, json.Unmarshal([]byte(f.fake.Messages()[0].Body), &env))
	subscribeURL := strings.Replace(env["SubscribeURL"], "http://sns.test", f.srv.URL, 1)

	resp, err := http.Get(subscribeURL)
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	assert.Equal(t, res.Subscription.ARN, xmlValue(string(body), "SubscriptionArn"))

	sub, err := f.engine.GetSubscription(res.Subscription.ARN)
	require.NoError(t, err)
	assert.False(t, sub.Pending)

	resp, err = http.Get(f.srv.URL + sns.SigningCertPath)
	require.NoError(t, err)
	cert, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	assert.Contains(t, string(cert), "BEGIN CERTIFICATE")
}

func TestDeviceAPI(t *testing.T) {
	f := newFixture(t)
	app, err := f.engine.CreatePlatformApplication("flutter", sns.PlatformFake, nil)
	require.NoError(t, err)
	_, err = f.engine.CreateTopic("news", nil, nil)
	require.NoError(t, err)
	key, err := f.engine.CreateAppKey(sns.AppKeyInput{ApplicationARNs: []string{app.ARN}, Topics: []string{"news"}})
	require.NoError(t, err)

	status, out := f.ext(http.MethodGet, "/opensns/v1/device/config", "", nil)
	assert.Equal(t, http.StatusUnauthorized, status)
	assert.Equal(t, "AuthorizationError", out["code"])

	status, out = f.ext(http.MethodGet, "/opensns/v1/device/config", key.Key, nil)
	require.Equal(t, http.StatusOK, status, out)
	assert.Equal(t, []any{"news"}, out["topics"])
	assert.Equal(t, app.ARN, out["applications"].([]any)[0].(map[string]any)["platformApplicationArn"])

	userToken := sns.UserToken(key.UserSecret, "alice", f.fakeExpiry())
	status, out = f.ext(http.MethodPost, "/opensns/v1/device/register", key.Key, map[string]any{
		"platformApplicationArn": app.ARN, "token": "tok-1", "userId": "alice", "userToken": userToken, "topics": []string{"news"},
	})
	require.Equal(t, http.StatusOK, status, out)
	epARN := out["endpointArn"].(string)
	assert.Equal(t, "alice", out["userId"])
	assert.Len(t, out["subscriptionArns"], 1)

	status, out = f.ext(http.MethodPost, "/opensns/v1/device/subscriptions/list", key.Key, map[string]any{"endpointArn": epARN, "token": "tok-1"})
	require.Equal(t, http.StatusOK, status, out)
	assert.Equal(t, []any{"news"}, out["topics"])

	status, out = f.ext(http.MethodPost, "/opensns/v1/users/alice/publish", "", map[string]any{"message": "hello alice", "subject": "Hi"})
	require.Equal(t, http.StatusOK, status, out)
	assert.Equal(t, float64(1), out["deliveries"])
	f.engine.Flush()
	require.Len(t, f.fake.Messages(), 1)
	assert.JSONEq(t, `{"title":"Hi","body":"hello alice"}`, f.fake.Messages()[0].Body)

	status, out = f.ext(http.MethodGet, "/opensns/v1/users/alice/endpoints", "", nil)
	require.Equal(t, http.StatusOK, status)
	assert.Len(t, out["endpoints"], 1)
	status, out = f.ext(http.MethodGet, "/opensns/v1/deliveries?userId=alice", "", nil)
	require.Equal(t, http.StatusOK, status)
	assert.Len(t, out["deliveries"], 1)

	status, out = f.ext(http.MethodPost, "/opensns/v1/device/deregister", key.Key, map[string]any{"endpointArn": epARN, "token": "wrong"})
	assert.Equal(t, http.StatusForbidden, status, out)
	status, _ = f.ext(http.MethodPost, "/opensns/v1/device/deregister", key.Key, map[string]any{"endpointArn": epARN, "token": "tok-1"})
	assert.Equal(t, http.StatusOK, status)

	status, out = f.ext(http.MethodPost, "/opensns/v1/appkeys/"+key.ID+"/usertoken", "", map[string]any{"userId": "bob"})
	require.Equal(t, http.StatusOK, status, out)
	assert.NotEmpty(t, out["userToken"])

	status, _ = f.ext(http.MethodGet, "/opensns/v1/nope", "", nil)
	assert.Equal(t, http.StatusNotFound, status)
}

func TestDeviceAPICORS(t *testing.T) {
	f := newFixture(t)
	req, _ := http.NewRequest(http.MethodOptions, f.srv.URL+"/opensns/v1/device/register", nil)
	req.Header.Set("Origin", "http://app.test")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusNoContent, resp.StatusCode)
	assert.Equal(t, "http://app.test", resp.Header.Get("Access-Control-Allow-Origin"))
	assert.Contains(t, resp.Header.Get("Access-Control-Allow-Headers"), handlers.AppKeyHeader)

	req.Header.Set("Origin", "http://evil.test")
	resp, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	assert.Empty(t, resp.Header.Get("Access-Control-Allow-Origin"))
}

func TestIsPublicLink(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/?Action=ConfirmSubscription&TopicArn=x&Token=y", nil)
	assert.True(t, handlers.IsPublicLink(r))
	r = httptest.NewRequest(http.MethodGet, "/?Action=Publish&TopicArn=x", nil)
	assert.False(t, handlers.IsPublicLink(r))
	r = httptest.NewRequest(http.MethodPost, "/?Action=Unsubscribe", nil)
	assert.False(t, handlers.IsPublicLink(r))
	r = httptest.NewRequest(http.MethodGet, "/?Action=Unsubscribe", nil)
	r.Header.Set("Authorization", "AWS4-HMAC-SHA256 ...")
	assert.False(t, handlers.IsPublicLink(r), "signed requests go through SigV4")
}

func TestActionsCoverAWSAPI(t *testing.T) {
	assert.Subset(t, handlers.Actions(), []string{
		"CreateTopic", "Publish", "PublishBatch", "Subscribe", "ConfirmSubscription", "CreatePlatformApplication",
		"CreatePlatformEndpoint", "SetEndpointAttributes", "CheckIfPhoneNumberIsOptedOut", "SetSMSAttributes",
	})
}

func (f *fixture) fakeExpiry() time.Time { return time.Now().Add(time.Hour) }
