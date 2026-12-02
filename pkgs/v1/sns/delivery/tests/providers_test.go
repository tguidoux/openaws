package tests

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/sns/delivery"
)

func serviceAccountJSON(t *testing.T, tokenURL string) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	sa, _ := json.Marshal(map[string]string{
		"type": "service_account", "project_id": "demo-project", "client_email": "push@demo.iam.gserviceaccount.com",
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), "token_uri": tokenURL,
	})
	return string(sa)
}

func TestFCMDeliver(t *testing.T) {
	var tokenCalls atomic.Int32
	var sent map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			tokenCalls.Add(1)
			_ = r.ParseForm()
			assert.Equal(t, "urn:ietf:params:oauth:grant-type:jwt-bearer", r.Form.Get("grant_type"))
			assert.Len(t, strings.Split(r.Form.Get("assertion"), "."), 3)
			_, _ = io.WriteString(w, `{"access_token":"ya29.token","expires_in":3600}`)
		case "/v1/projects/demo-project/messages:send":
			assert.Equal(t, "Bearer ya29.token", r.Header.Get("Authorization"))
			sent = nil
			_ = json.NewDecoder(r.Body).Decode(&sent)
			msg := sent["message"].(map[string]any)
			if msg["token"] == "dead-token" {
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"error":{"code":404,"status":"NOT_FOUND","message":"Requested entity was not found.","details":[{"@type":"type.googleapis.com/google.firebase.fcm.v1.FcmError","errorCode":"UNREGISTERED"}]}}`)
				return
			}
			_, _ = io.WriteString(w, `{"name":"projects/demo-project/messages/1"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cred := serviceAccountJSON(t, srv.URL+"/token")
	require.NoError(t, delivery.ValidateFCMCredential(cred))
	p := delivery.NewFCM(delivery.FCMOptions{BaseURL: srv.URL})
	msg := &delivery.Message{Protocol: "application", Platform: "GCM", Target: "device-token", Credential: cred,
		Body: `{"notification":{"title":"Hi","body":"There","android_channel_id":"news"},"data":{"orderId":"42","n":1},"priority":"high","time_to_live":60}`}
	require.NoError(t, p.Deliver(context.Background(), msg))
	m := sent["message"].(map[string]any)
	assert.Equal(t, "device-token", m["token"])
	assert.Equal(t, map[string]any{"title": "Hi", "body": "There"}, m["notification"])
	assert.Equal(t, map[string]any{"orderId": "42", "n": "1"}, m["data"], "FCM data values are strings")
	android := m["android"].(map[string]any)
	assert.Equal(t, "HIGH", android["priority"])
	assert.Equal(t, "60s", android["ttl"])
	assert.Equal(t, map[string]any{"channel_id": "news"}, android["notification"])

	msg.Body = `{"fcmV1Message":{"message":{"notification":{"title":"v1"},"apns":{"payload":{"aps":{"badge":1}}}}}}`
	require.NoError(t, p.Deliver(context.Background(), msg))
	m = sent["message"].(map[string]any)
	assert.Equal(t, "device-token", m["token"])
	assert.Contains(t, m, "apns")
	assert.Equal(t, int32(1), tokenCalls.Load(), "OAuth tokens are cached")

	msg.Target = "dead-token"
	err := p.Deliver(context.Background(), msg)
	assert.True(t, delivery.IsInvalidEndpoint(err), "UNREGISTERED disables the endpoint: %v", err)

	err = p.Deliver(context.Background(), &delivery.Message{Target: "t", Credential: "{}", Body: `{"data":{"a":"b"}}`})
	assert.True(t, delivery.IsPermanent(err))
	_, err = delivery.FCMMessage(`{"priority":"high"}`, "t")
	assert.Error(t, err)
}

func p8Key(t *testing.T) (string, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), key
}

func verifyES256JWT(t *testing.T, jwt string, pub *ecdsa.PublicKey) (map[string]any, map[string]any) {
	t.Helper()
	parts := strings.Split(jwt, ".")
	require.Len(t, parts, 3)
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	require.NoError(t, err)
	require.Len(t, sig, 64)
	h := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	assert.True(t, ecdsa.Verify(pub, h[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])), "valid ES256 signature")
	var header, claims map[string]any
	hb, _ := base64.RawURLEncoding.DecodeString(parts[0])
	cb, _ := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, json.Unmarshal(hb, &header))
	require.NoError(t, json.Unmarshal(cb, &claims))
	return header, claims
}

func TestAPNSDeliver(t *testing.T) {
	p8, key := p8Key(t)
	var got *http.Request
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		if strings.HasSuffix(r.URL.Path, "/bad") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"reason":"BadDeviceToken"}`)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	require.NoError(t, delivery.ValidateAPNSCredential(p8))
	p := delivery.NewAPNS(delivery.APNSOptions{BaseURL: srv.URL})
	msg := &delivery.Message{
		Platform: "APNS", Target: "abc123", Credential: p8, Principal: "KEY123",
		AppAttributes: map[string]string{"ApplePlatformTeamID": "TEAM1", "ApplePlatformBundleID": "com.example.app"},
		Body:          `{"aps":{"alert":"hello"}}`,
	}
	require.NoError(t, p.Deliver(context.Background(), msg))
	assert.Equal(t, "/3/device/abc123", got.URL.Path)
	assert.Equal(t, "com.example.app", got.Header.Get("apns-topic"))
	assert.Equal(t, "alert", got.Header.Get("apns-push-type"))
	assert.Equal(t, "10", got.Header.Get("apns-priority"))
	assert.Equal(t, `{"aps":{"alert":"hello"}}`, body)
	header, claims := verifyES256JWT(t, strings.TrimPrefix(got.Header.Get("authorization"), "bearer "), &key.PublicKey)
	assert.Equal(t, "KEY123", header["kid"])
	assert.Equal(t, "TEAM1", claims["iss"])

	msg.Body = `{"aps":{"content-available":1}}`
	require.NoError(t, p.Deliver(context.Background(), msg))
	assert.Equal(t, "background", got.Header.Get("apns-push-type"))
	assert.Equal(t, "5", got.Header.Get("apns-priority"))

	msg.MessageAttributes = map[string]delivery.Attribute{"AWS.SNS.MOBILE.APNS.PUSH_TYPE": {StringValue: "voip"}}
	require.NoError(t, p.Deliver(context.Background(), msg))
	assert.Equal(t, "com.example.app.voip", got.Header.Get("apns-topic"))

	msg.Target = "bad"
	assert.True(t, delivery.IsInvalidEndpoint(p.Deliver(context.Background(), msg)))

	msg.Body = `{"notaps":1}`
	assert.True(t, delivery.IsPermanent(p.Deliver(context.Background(), msg)))
}

// decryptWebPush is the user-agent side of RFC 8291.
func decryptWebPush(t *testing.T, uaKey *ecdh.PrivateKey, auth, body []byte) string {
	t.Helper()
	salt := body[:16]
	assert.Equal(t, uint32(4096), binary.BigEndian.Uint32(body[16:20]))
	idlen := int(body[20])
	asPub := body[21 : 21+idlen]
	asKey, err := ecdh.P256().NewPublicKey(asPub)
	require.NoError(t, err)
	shared, err := uaKey.ECDH(asKey)
	require.NoError(t, err)
	info := append(append([]byte("WebPush: info\x00"), uaKey.PublicKey().Bytes()...), asPub...)
	ikm, err := hkdf.Key(sha256.New, shared, auth, string(info), 32)
	require.NoError(t, err)
	cek, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, body[21+idlen:], nil)
	require.NoError(t, err)
	require.Equal(t, byte(0x02), plain[len(plain)-1])
	return string(plain[:len(plain)-1])
}

func pushSubscription(endpoint string, uaKey *ecdh.PrivateKey, auth []byte) string {
	sub, _ := json.Marshal(map[string]any{"endpoint": endpoint, "keys": map[string]string{
		"p256dh": base64.RawURLEncoding.EncodeToString(uaKey.PublicKey().Bytes()), "auth": base64.RawURLEncoding.EncodeToString(auth),
	}})
	return string(sub)
}

func TestWebPushDeliver(t *testing.T) {
	uaKey, err := ecdh.P256().GenerateKey(rand.Reader)
	require.NoError(t, err)
	auth := make([]byte, 16)
	_, _ = rand.Read(auth)

	var got *http.Request
	var body []byte
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		body, _ = io.ReadAll(r.Body)
		if r.URL.Path == "/gone" {
			w.WriteHeader(http.StatusGone)
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	priv, pub, err := delivery.GenerateVAPIDKeys()
	require.NoError(t, err)
	require.NoError(t, delivery.ValidateVAPIDKeys(priv, pub))
	_, otherPub, _ := delivery.GenerateVAPIDKeys()
	assert.Error(t, delivery.ValidateVAPIDKeys(priv, otherPub))

	p := delivery.NewWebPush(delivery.WebPushOptions{Client: srv.Client()})
	msg := &delivery.Message{Platform: "WEBPUSH", Target: pushSubscription(srv.URL+"/push/1", uaKey, auth), Credential: priv, Principal: pub,
		AppAttributes: map[string]string{"VapidSubject": "mailto:ops@example.com"}, Body: `{"title":"Hi","body":"There"}`}
	require.NoError(t, p.Deliver(context.Background(), msg))
	assert.Equal(t, "aes128gcm", got.Header.Get("Content-Encoding"))
	assert.Equal(t, "86400", got.Header.Get("TTL"))
	assert.Equal(t, `{"title":"Hi","body":"There"}`, decryptWebPush(t, uaKey, auth, body))

	vapid := got.Header.Get("Authorization")
	require.True(t, strings.HasPrefix(vapid, "vapid t="))
	parts := strings.Split(vapid, ", ")
	require.Len(t, parts, 2)
	assert.Equal(t, "k="+pub, parts[1])
	pubBytes, _ := base64.RawURLEncoding.DecodeString(pub)
	ecdhPub, err := ecdh.P256().NewPublicKey(pubBytes)
	require.NoError(t, err)
	raw := ecdhPub.Bytes()
	ecdsaPub := &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(raw[1:33]), Y: new(big.Int).SetBytes(raw[33:])}
	_, claims := verifyES256JWT(t, strings.TrimPrefix(parts[0], "vapid t="), ecdsaPub)
	u, _ := url.Parse(srv.URL)
	assert.Equal(t, "https://"+u.Host, claims["aud"])
	assert.Equal(t, "mailto:ops@example.com", claims["sub"])

	msg.Target = pushSubscription(srv.URL+"/gone", uaKey, auth)
	assert.True(t, delivery.IsInvalidEndpoint(p.Deliver(context.Background(), msg)))
	msg.Target = "not json"
	assert.True(t, delivery.IsInvalidEndpoint(p.Deliver(context.Background(), msg)))
}

func TestHTTPDeliver(t *testing.T) {
	var got *http.Request
	var body string
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		w.WriteHeader(status)
	}))
	defer srv.Close()

	p := delivery.NewHTTP(delivery.HTTPOptions{AllowPrivateNetworks: true})
	msg := &delivery.Message{Target: srv.URL + "/hook", Body: `{"Type":"Notification"}`, Headers: map[string]string{"x-amz-sns-message-type": "Notification"}}
	require.NoError(t, p.Deliver(context.Background(), msg))
	assert.Equal(t, "Notification", got.Header.Get("x-amz-sns-message-type"))
	assert.Equal(t, "text/plain; charset=UTF-8", got.Header.Get("Content-Type"))
	assert.Equal(t, `{"Type":"Notification"}`, body)

	status = http.StatusInternalServerError
	err := p.Deliver(context.Background(), msg)
	require.Error(t, err)
	assert.False(t, delivery.IsPermanent(err), "5xx is retried")

	strict := delivery.NewHTTP(delivery.HTTPOptions{})
	err = strict.Deliver(context.Background(), msg)
	require.Error(t, err)
	assert.True(t, delivery.IsPermanent(err), "private addresses are refused without allowPrivateNetworks: %v", err)
}

func TestSQSDeliver(t *testing.T) {
	var got *http.Request
	var in map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		in = nil
		_ = json.NewDecoder(r.Body).Decode(&in)
		if strings.HasSuffix(in["QueueUrl"].(string), "/missing") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"__type":"com.amazonaws.sqs#QueueDoesNotExist","message":"no"}`)
			return
		}
		_, _ = io.WriteString(w, `{"MessageId":"1"}`)
	}))
	defer srv.Close()

	p := delivery.NewSQS(delivery.SQSOptions{Endpoint: srv.URL, AccessKeyID: "AKID", SecretAccessKey: "secret"})
	msg := &delivery.Message{Target: "arn:aws:sqs:eu-west-1:111122223333:orders.fifo", Body: "hello", GroupID: "g", DeduplicationID: "d", Raw: true,
		MessageAttributes: map[string]delivery.Attribute{"kind": {DataType: "String", StringValue: "x"}, "AWS.SNS.SMS.SMSType": {DataType: "String", StringValue: "y"}}}
	require.NoError(t, p.Deliver(context.Background(), msg))
	assert.Equal(t, "AmazonSQS.SendMessage", got.Header.Get("X-Amz-Target"))
	assert.Contains(t, got.Header.Get("Authorization"), "Credential=AKID/")
	assert.Contains(t, got.Header.Get("Authorization"), "/eu-west-1/sqs/aws4_request")
	assert.Equal(t, srv.URL+"/111122223333/orders.fifo", in["QueueUrl"])
	assert.Equal(t, "hello", in["MessageBody"])
	assert.Equal(t, "g", in["MessageGroupId"])
	assert.Equal(t, map[string]any{"kind": map[string]any{"DataType": "String", "StringValue": "x"}}, in["MessageAttributes"])

	msg.Target = "arn:aws:sqs:eu-west-1:111122223333:missing"
	assert.True(t, delivery.IsPermanent(p.Deliver(context.Background(), msg)))
	msg.Target = "not-an-arn"
	assert.True(t, delivery.IsPermanent(p.Deliver(context.Background(), msg)))
}

func TestTwilioDeliver(t *testing.T) {
	var form url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, _ := r.BasicAuth()
		assert.Equal(t, "AC1", user)
		assert.Equal(t, "tok", pass)
		assert.Equal(t, "/2010-04-01/Accounts/AC1/Messages.json", r.URL.Path)
		_ = r.ParseForm()
		form = r.PostForm
		if form.Get("To") == "+10000000000" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"code":21211,"message":"invalid To"}`)
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	_, err := delivery.NewTwilio(delivery.TwilioOptions{})
	assert.Error(t, err)
	p, err := delivery.NewTwilio(delivery.TwilioOptions{AccountSID: "AC1", AuthToken: "tok", From: "+15550000000", BaseURL: srv.URL})
	require.NoError(t, err)
	require.NoError(t, p.Deliver(context.Background(), &delivery.Message{Target: "+15551234567", Body: "code 1234"}))
	assert.Equal(t, "+15551234567", form.Get("To"))
	assert.Equal(t, "+15550000000", form.Get("From"))
	assert.Equal(t, "code 1234", form.Get("Body"))
	assert.True(t, delivery.IsInvalidEndpoint(p.Deliver(context.Background(), &delivery.Message{Target: "+10000000000", Body: "x"})))
}

func TestBuildEmail(t *testing.T) {
	raw := string(delivery.BuildEmail("OpenSNS <no-reply@example.com>", &delivery.Message{
		Protocol: "email", Target: "a@example.com", Subject: "Hello\r\nBcc: evil@example.com", Body: "line1\nline2", MessageID: "m1",
	}))
	assert.Contains(t, raw, "To: a@example.com\r\n")
	assert.NotContains(t, raw, "\r\nBcc:", "subjects cannot inject headers")
	assert.Contains(t, raw, "Content-Type: text/plain; charset=UTF-8")
	assert.True(t, strings.HasSuffix(raw, "line1\r\nline2"))
	jsonMail := string(delivery.BuildEmail("a@b.c", &delivery.Message{Protocol: "email-json", Target: "x@y.z", Body: "{}"}))
	assert.Contains(t, jsonMail, "Content-Type: application/json")
	_, err := delivery.NewSMTP(delivery.SMTPOptions{Host: "smtp", From: "bad"})
	assert.Error(t, err)
}

func TestFakeProvider(t *testing.T) {
	f := delivery.NewFake(2)
	ctx := context.Background()
	require.NoError(t, f.Deliver(ctx, &delivery.Message{Target: "a", Body: "1"}))
	require.NoError(t, f.Deliver(ctx, &delivery.Message{Target: "b", Body: "2"}))
	require.NoError(t, f.Deliver(ctx, &delivery.Message{Target: "c", Body: "3"}))
	msgs := f.Messages()
	require.Len(t, msgs, 2)
	assert.Equal(t, "c", msgs[0].Target)
	assert.True(t, delivery.IsInvalidEndpoint(f.Deliver(ctx, &delivery.Message{Target: "invalid-x"})))
	err := f.Deliver(ctx, &delivery.Message{Target: "fail-x"})
	assert.Error(t, err)
	assert.False(t, delivery.IsPermanent(err))
	f.Reset()
	assert.Empty(t, f.Messages())
}
