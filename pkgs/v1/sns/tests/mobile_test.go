package tests

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/sns"
	"github.com/tguidoux/openaws/pkgs/v1/sns/delivery"
)

func TestPlatformApplicationCredentialsAreHidden(t *testing.T) {
	f := newFixture(t)
	app, err := f.e.CreatePlatformApplication("ios", sns.PlatformAPNS, map[string]string{
		"PlatformCredential": "-----BEGIN PRIVATE KEY-----secret", "PlatformPrincipal": "KEYID",
		"ApplePlatformTeamID": "TEAM", "ApplePlatformBundleID": "com.example.app",
	})
	require.NoError(t, err)
	assert.Equal(t, "arn:aws:sns:us-east-1:123456789012:app/APNS/ios", app.ARN)
	assert.NotContains(t, app.Credential, "secret", "credentials are encrypted at rest")

	attrs, err := f.e.PlatformApplicationAttributes(app.ARN)
	require.NoError(t, err)
	assert.NotContains(t, attrs, "PlatformCredential")
	assert.NotContains(t, attrs, "PlatformPrincipal")
	assert.Equal(t, "TEAM", attrs["ApplePlatformTeamID"])
	assert.Equal(t, "Token", attrs["AuthenticationMethod"])
	assert.Equal(t, "true", attrs["Enabled"])

	_, err = f.e.CreatePlatformApplication("ios", sns.PlatformAPNS, map[string]string{
		"PlatformCredential": "x", "PlatformPrincipal": "y", "ApplePlatformTeamID": "T", "ApplePlatformBundleID": "B",
	})
	assert.Equal(t, "InvalidParameter", errCode(err), "names are unique per platform")
	_, err = f.e.CreatePlatformApplication("android", sns.PlatformGCM, nil)
	assert.Equal(t, "InvalidParameter", errCode(err), "GCM needs a credential")
	_, err = f.e.CreatePlatformApplication("x", "BAIDU", nil)
	assert.Equal(t, "InvalidParameter", errCode(err))
}

func TestEndpointLifecycle(t *testing.T) {
	f := newFixture(t)
	app := f.fakeApp(t, "dev")
	ep, err := f.e.CreatePlatformEndpoint(app.ARN, "token-1", "user data", map[string]string{"UserId": "alice"})
	require.NoError(t, err)
	assert.True(t, ep.Enabled)
	assert.Contains(t, ep.ARN, ":endpoint/FAKE/dev/")

	same, err := f.e.CreatePlatformEndpoint(app.ARN, "token-1", "user data", nil)
	require.NoError(t, err, "CreatePlatformEndpoint is idempotent per token")
	assert.Equal(t, ep.ARN, same.ARN)
	_, err = f.e.CreatePlatformEndpoint(app.ARN, "token-1", "other data", nil)
	assert.Equal(t, "InvalidParameter", errCode(err))

	require.NoError(t, f.e.SetEndpointAttributes(ep.ARN, map[string]string{"Token": "token-2", "Enabled": "false"}))
	got, err := f.e.GetEndpoint(ep.ARN)
	require.NoError(t, err)
	assert.Equal(t, "token-2", got.Token)
	assert.False(t, got.Enabled)
	assert.Equal(t, map[string]string{"Token": "token-2", "Enabled": "false", "CustomUserData": "user data", "UserId": "alice"}, got.Attributes())

	_, err = f.e.Publish(&sns.PublishInput{TargetARN: ep.ARN, Message: "m"})
	assert.Equal(t, "EndpointDisabled", errCode(err))

	eps, _, err := f.e.ListEndpointsByPlatformApplication(app.ARN, sns.Page{})
	require.NoError(t, err)
	assert.Len(t, eps, 1)

	require.NoError(t, f.e.DeleteEndpoint(ep.ARN))
	_, err = f.e.GetEndpoint(ep.ARN)
	assert.Equal(t, "NotFound", errCode(err))
	users, err := f.e.UserEndpoints("alice")
	require.NoError(t, err)
	assert.Empty(t, users)
}

func TestDirectPushPayloads(t *testing.T) {
	f := newFixture(t)
	gcm, err := f.e.CreatePlatformApplication("android", sns.PlatformGCM, map[string]string{"PlatformCredential": `{"project_id":"p"}`})
	require.NoError(t, err)
	apns, err := f.e.CreatePlatformApplication("ios", sns.PlatformAPNSSandbox, map[string]string{
		"PlatformCredential": "k", "PlatformPrincipal": "id", "ApplePlatformTeamID": "T", "ApplePlatformBundleID": "B",
	})
	require.NoError(t, err)
	a, err := f.e.CreatePlatformEndpoint(gcm.ARN, "fcm-token", "", nil)
	require.NoError(t, err)
	i, err := f.e.CreatePlatformEndpoint(apns.ARN, "apns-token", "", nil)
	require.NoError(t, err)

	_, err = f.e.Publish(&sns.PublishInput{TargetARN: a.ARN, Message: "Your order shipped", Subject: "Orders"})
	require.NoError(t, err)
	_, err = f.e.Publish(&sns.PublishInput{TargetARN: i.ARN, Message: "Your order shipped", Subject: "Orders"})
	require.NoError(t, err)
	_, err = f.e.Publish(&sns.PublishInput{TargetARN: i.ARN, MessageStructure: "json",
		Message: `{"default":"d","APNS":"{\"aps\":{\"content-available\":1}}"}`})
	require.NoError(t, err)
	f.e.Flush()

	msgs := f.rec.all()
	require.Len(t, msgs, 3)
	assert.Equal(t, "GCM", msgs[0].Platform)
	assert.Equal(t, "fcm-token", msgs[0].Target)
	assert.Equal(t, `{"project_id":"p"}`, msgs[0].Credential, "providers get decrypted credentials")
	assert.JSONEq(t, `{"notification":{"title":"Orders","body":"Your order shipped"},"data":{"default":"Your order shipped"}}`, msgs[0].Body)
	assert.JSONEq(t, `{"aps":{"alert":{"title":"Orders","body":"Your order shipped"},"sound":"default"}}`, msgs[1].Body)
	assert.Equal(t, "B", msgs[1].AppAttributes["ApplePlatformBundleID"])
	assert.JSONEq(t, `{"aps":{"content-available":1}}`, msgs[2].Body, "APNS_SANDBOX falls back to the APNS entry")
}

func TestInvalidTokenDisablesEndpoint(t *testing.T) {
	f := newFixture(t)
	app := f.fakeApp(t, "dev")
	ep, err := f.e.CreatePlatformEndpoint(app.ARN, "stale", "", nil)
	require.NoError(t, err)
	f.rec.fail = func(m *delivery.Message) error {
		if m.Target == "stale" {
			return delivery.InvalidEndpoint("Unregistered")
		}
		return nil
	}
	_, err = f.e.Publish(&sns.PublishInput{TargetARN: ep.ARN, Message: "m"})
	require.NoError(t, err)
	f.e.Flush()
	got, err := f.e.GetEndpoint(ep.ARN)
	require.NoError(t, err)
	assert.False(t, got.Enabled, "AWS disables endpoints whose token is invalid")
	assert.Contains(t, got.DisabledReason, "Unregistered")

	// Re-registering the token (app restart) re-enables it.
	again, err := f.e.RegisterDevice(app.ARN, "stale", "", nil)
	require.NoError(t, err)
	assert.Equal(t, ep.ARN, again.ARN)
	assert.True(t, again.Enabled)
}

func TestTopicFanOutToDevices(t *testing.T) {
	f := newFixture(t)
	app := f.fakeApp(t, "dev")
	topic := f.topic(t, "news", nil)
	var arns []string
	for _, tok := range []string{"d1", "d2", "d3"} {
		ep, err := f.e.CreatePlatformEndpoint(app.ARN, tok, "", nil)
		require.NoError(t, err)
		_, err = f.e.Subscribe(topic.ARN, "application", ep.ARN, nil)
		require.NoError(t, err)
		arns = append(arns, ep.ARN)
	}
	require.NoError(t, f.e.SetEndpointAttributes(arns[2], map[string]string{"Enabled": "false"}))
	out, err := f.e.Publish(&sns.PublishInput{TopicARN: topic.ARN, Message: "breaking"})
	require.NoError(t, err)
	assert.Equal(t, 2, out.Deliveries, "disabled endpoints are skipped")
	f.e.Flush()
	assert.Len(t, f.rec.all(), 2)

	_, err = f.e.Subscribe(topic.ARN, "application", f.e.TopicARN("x"), nil)
	assert.Equal(t, "InvalidParameter", errCode(err))
}

func TestPublishToUser(t *testing.T) {
	f := newFixture(t)
	android := f.fakeApp(t, "android")
	ios := f.fakeApp(t, "ios")
	_, err := f.e.CreatePlatformEndpoint(android.ARN, "phone", "", map[string]string{"UserId": "alice"})
	require.NoError(t, err)
	_, err = f.e.CreatePlatformEndpoint(ios.ARN, "tablet", "", map[string]string{"UserId": "alice"})
	require.NoError(t, err)
	_, err = f.e.CreatePlatformEndpoint(ios.ARN, "bob-phone", "", map[string]string{"UserId": "bob"})
	require.NoError(t, err)

	out, err := f.e.Publish(&sns.PublishInput{TargetUserID: "alice", Message: "hi alice"})
	require.NoError(t, err)
	assert.Equal(t, 2, out.Deliveries)
	out2, err := f.e.Publish(&sns.PublishInput{TargetARN: f.e.UserARN("bob"), Message: "hi bob"})
	require.NoError(t, err)
	assert.Equal(t, 1, out2.Deliveries)
	f.e.Flush()

	got := map[string]string{}
	for _, m := range f.rec.all() {
		got[m.Target] = m.Body
	}
	assert.Len(t, got, 3)
	assert.Contains(t, got["phone"], "hi alice")
	assert.Contains(t, got["bob-phone"], "hi bob")

	log, err := f.e.DeliveryLog(sns.LogFilter{UserID: "alice"})
	require.NoError(t, err)
	assert.Len(t, log, 2)

	out3, err := f.e.Publish(&sns.PublishInput{TargetUserID: "nobody", Message: "x"})
	require.NoError(t, err)
	assert.Zero(t, out3.Deliveries)
}

func TestDeletePlatformApplicationCascades(t *testing.T) {
	f := newFixture(t)
	app := f.fakeApp(t, "dev")
	ep, err := f.e.CreatePlatformEndpoint(app.ARN, "t", "", map[string]string{"UserId": "u"})
	require.NoError(t, err)
	require.NoError(t, f.e.DeletePlatformApplication(app.ARN))
	_, err = f.e.GetEndpoint(ep.ARN)
	assert.Equal(t, "NotFound", errCode(err))
	users, _ := f.e.UserEndpoints("u")
	assert.Empty(t, users)
}

func TestDisabledApplicationRejectsPublish(t *testing.T) {
	f := newFixture(t)
	app := f.fakeApp(t, "dev")
	ep, err := f.e.CreatePlatformEndpoint(app.ARN, "t", "", nil)
	require.NoError(t, err)
	require.NoError(t, f.e.SetPlatformApplicationAttributes(app.ARN, map[string]string{"Enabled": "false"}))
	_, err = f.e.Publish(&sns.PublishInput{TargetARN: ep.ARN, Message: "m"})
	assert.Equal(t, "PlatformApplicationDisabled", errCode(err))
}

func TestAppKeyDeviceRegistration(t *testing.T) {
	f := newFixture(t)
	app := f.fakeApp(t, "flutter")
	other := f.fakeApp(t, "other")
	f.topic(t, "news", nil)
	f.topic(t, "alerts-eu", nil)
	f.topic(t, "admin", nil)

	key, err := f.e.CreateAppKey(sns.AppKeyInput{ApplicationARNs: []string{app.ARN}, Topics: []string{"news", "alerts-*"}, Description: "mobile"})
	require.NoError(t, err)
	assert.True(t, len(key.Key) > 20)
	keys, err := f.e.ListAppKeys()
	require.NoError(t, err)
	require.Len(t, keys, 1)
	assert.NotContains(t, keys[0].Hash, key.Key)

	_, err = f.e.AuthenticateAppKey("osk_nope")
	assert.Equal(t, "AuthorizationError", errCode(err))
	client, err := f.e.AuthenticateAppKey(key.Key)
	require.NoError(t, err)
	apps, topics := client.Config()
	require.Len(t, apps, 1)
	assert.Equal(t, app.ARN, apps[0].ARN)
	assert.Equal(t, []string{"news", "alerts-*"}, topics)

	// User IDs need a token signed with the key's user secret.
	_, _, err = client.Register(sns.RegisterInput{ApplicationARN: app.ARN, Token: "tok", UserID: "alice", UserToken: "bad"})
	assert.Equal(t, "AuthorizationError", errCode(err))
	userToken := sns.UserToken(key.UserSecret, "alice", time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	ep, subs, err := client.Register(sns.RegisterInput{ApplicationARN: app.ARN, Token: "tok", UserID: "alice", UserToken: userToken, Topics: []string{"news"}})
	require.NoError(t, err)
	assert.Equal(t, "alice", ep.UserID)
	assert.Len(t, subs, 1)

	_, _, err = client.Register(sns.RegisterInput{ApplicationARN: other.ARN, Token: "tok"})
	assert.Equal(t, "AuthorizationError", errCode(err), "key is scoped to its applications")
	_, err = client.Subscribe(ep.ARN, "tok", "admin")
	assert.Equal(t, "AuthorizationError", errCode(err), "key is scoped to its topics")
	_, err = client.Subscribe(ep.ARN, "wrong-token", "alerts-eu")
	assert.Equal(t, "AuthorizationError", errCode(err), "devices must prove they own the endpoint")
	_, err = client.Subscribe(ep.ARN, "tok", "alerts-eu")
	require.NoError(t, err)
	got, err := client.Subscriptions(ep.ARN, "tok")
	require.NoError(t, err)
	assert.Equal(t, []string{"alerts-eu", "news"}, got)

	// Token refresh keeps the endpoint ARN and its subscriptions.
	ep2, _, err := client.Register(sns.RegisterInput{ApplicationARN: app.ARN, Token: "tok2", PreviousToken: "tok", UserID: "alice", UserToken: userToken})
	require.NoError(t, err)
	assert.Equal(t, ep.ARN, ep2.ARN)
	assert.Equal(t, "tok2", ep2.Token)

	_, err = f.e.Publish(&sns.PublishInput{TopicARN: f.e.TopicARN("news"), Message: "hello"})
	require.NoError(t, err)
	f.e.Flush()
	require.Len(t, f.rec.all(), 1)
	assert.Equal(t, "tok2", f.rec.all()[0].Target)

	require.NoError(t, client.Unsubscribe(ep.ARN, "tok2", "news"))
	got, _ = client.Subscriptions(ep.ARN, "tok2")
	assert.Equal(t, []string{"alerts-eu"}, got)
	require.NoError(t, client.Deregister(ep.ARN, "tok2"))
	_, err = f.e.GetEndpoint(ep.ARN)
	assert.Equal(t, "NotFound", errCode(err))

	require.NoError(t, f.e.DeleteAppKey(key.ID))
	_, err = f.e.AuthenticateAppKey(key.Key)
	assert.Equal(t, "AuthorizationError", errCode(err))
}

func TestUserTokenExpiry(t *testing.T) {
	f := newFixture(t)
	app := f.fakeApp(t, "flutter")
	key, err := f.e.CreateAppKey(sns.AppKeyInput{ApplicationARNs: []string{app.ARN}})
	require.NoError(t, err)
	client, err := f.e.AuthenticateAppKey(key.Key)
	require.NoError(t, err)
	expired := sns.UserToken(key.UserSecret, "alice", f.clock.Add(-time.Minute))
	_, _, err = client.Register(sns.RegisterInput{ApplicationARN: app.ARN, Token: "t", UserID: "alice", UserToken: expired})
	assert.Equal(t, "AuthorizationError", errCode(err))
	minted, err := f.e.AppKeyUserToken(key.ID, "alice", time.Hour)
	require.NoError(t, err)
	_, _, err = client.Register(sns.RegisterInput{ApplicationARN: app.ARN, Token: "t", UserID: "alice", UserToken: minted})
	require.NoError(t, err)
}

func TestUnverifiedUserIDsKey(t *testing.T) {
	f := newFixture(t)
	app := f.fakeApp(t, "flutter")
	key, err := f.e.CreateAppKey(sns.AppKeyInput{ApplicationARNs: []string{app.ARN}, AllowUnverifiedUserIDs: true})
	require.NoError(t, err)
	client, err := f.e.AuthenticateAppKey(key.Key)
	require.NoError(t, err)
	ep, _, err := client.Register(sns.RegisterInput{ApplicationARN: app.ARN, Token: "t", UserID: "dev-user"})
	require.NoError(t, err)
	assert.Equal(t, "dev-user", ep.UserID)
}

func TestWebPushAppExposesPublicKey(t *testing.T) {
	f := newFixture(t)
	priv, pub, err := delivery.GenerateVAPIDKeys()
	require.NoError(t, err)
	app, err := f.e.CreatePlatformApplication("web", sns.PlatformWebPush, map[string]string{"PlatformCredential": priv, "PlatformPrincipal": pub, "VapidSubject": "mailto:a@b.c"})
	require.NoError(t, err)
	attrs, err := f.e.PlatformApplicationAttributes(app.ARN)
	require.NoError(t, err)
	assert.Equal(t, pub, attrs["VapidPublicKey"])

	key, err := f.e.CreateAppKey(sns.AppKeyInput{ApplicationARNs: []string{app.ARN}})
	require.NoError(t, err)
	client, _ := f.e.AuthenticateAppKey(key.Key)
	apps, _ := client.Config()
	require.Len(t, apps, 1)
	assert.Equal(t, pub, apps[0].VapidPublicKey)

	sub, _ := json.Marshal(map[string]any{"endpoint": "https://push.example.com/x", "keys": map[string]string{"p256dh": "a", "auth": "b"}})
	ep, err := f.e.CreatePlatformEndpoint(app.ARN, string(sub), "", nil)
	require.NoError(t, err)
	_, err = f.e.Publish(&sns.PublishInput{TargetARN: ep.ARN, Message: "hello", Subject: "Title"})
	require.NoError(t, err)
	f.e.Flush()
	require.Len(t, f.rec.all(), 1)
	assert.JSONEq(t, `{"title":"Title","body":"hello"}`, f.rec.all()[0].Body)
}
