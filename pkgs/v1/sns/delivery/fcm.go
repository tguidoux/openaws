package delivery

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// FCMOptions configures the Firebase Cloud Messaging (HTTP v1) provider.
type FCMOptions struct {
	// BaseURL overrides https://fcm.googleapis.com (tests).
	BaseURL string
	// TokenURL overrides the service account token_uri (tests).
	TokenURL string
	// Client overrides the HTTP client.
	Client *http.Client
}

// FCM delivers to GCM platform endpoints through the FCM HTTP v1 API. The
// platform application credential is a Firebase service account JSON key
// (like AWS SNS "token-based" FCM authentication); FCM reaches Android,
// iOS (through APNs) and web clients registered with Firebase.
type FCM struct {
	opts   FCMOptions
	client *http.Client
	mu     sync.Mutex
	tokens map[string]cachedToken
}

type cachedToken struct {
	value   string
	expires time.Time
}

// NewFCM creates the FCM provider.
func NewFCM(opts FCMOptions) *FCM {
	c := opts.Client
	if c == nil {
		c = &http.Client{Timeout: 15 * time.Second}
	}
	if opts.BaseURL == "" {
		opts.BaseURL = "https://fcm.googleapis.com"
	}
	return &FCM{opts: opts, client: c, tokens: map[string]cachedToken{}}
}

type serviceAccount struct {
	ProjectID   string `json:"project_id"`
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
}

func parseServiceAccount(cred string) (*serviceAccount, *rsa.PrivateKey, error) {
	var sa serviceAccount
	if err := json.Unmarshal([]byte(cred), &sa); err != nil {
		return nil, nil, errors.New("PlatformCredential is not a Firebase service account JSON key")
	}
	if sa.ProjectID == "" || sa.ClientEmail == "" || sa.PrivateKey == "" {
		return nil, nil, errors.New("service account JSON needs project_id, client_email and private_key")
	}
	block, _ := pem.Decode([]byte(sa.PrivateKey))
	if block == nil {
		return nil, nil, errors.New("service account private_key is not PEM")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		if k1, err1 := x509.ParsePKCS1PrivateKey(block.Bytes); err1 == nil {
			return &sa, k1, nil
		}
		return nil, nil, fmt.Errorf("service account private_key: %w", err)
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, nil, errors.New("service account private_key must be RSA")
	}
	return &sa, rk, nil
}

// ValidateFCMCredential checks a service account JSON key without network calls.
func ValidateFCMCredential(cred string) error {
	_, _, err := parseServiceAccount(cred)
	return err
}

func b64url(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// signJWT returns a compact RS256/ES256 JWT.
func signJWT(header, claims map[string]any, sign func([]byte) ([]byte, error)) (string, error) {
	h, _ := json.Marshal(header)
	c, _ := json.Marshal(claims)
	input := b64url(h) + "." + b64url(c)
	sig, err := sign([]byte(input))
	if err != nil {
		return "", err
	}
	return input + "." + b64url(sig), nil
}

func (f *FCM) accessToken(ctx context.Context, cred string) (string, string, error) {
	sa, key, err := parseServiceAccount(cred)
	if err != nil {
		return "", "", Permanent(err)
	}
	cacheKey := fmt.Sprintf("%x", sha256.Sum256([]byte(cred)))
	f.mu.Lock()
	if t, ok := f.tokens[cacheKey]; ok && time.Now().Before(t.expires) {
		f.mu.Unlock()
		return t.value, sa.ProjectID, nil
	}
	f.mu.Unlock()

	tokenURL := sa.TokenURI
	if f.opts.TokenURL != "" {
		tokenURL = f.opts.TokenURL
	}
	if tokenURL == "" {
		tokenURL = "https://oauth2.googleapis.com/token"
	}
	now := time.Now()
	assertion, err := signJWT(map[string]any{"alg": "RS256", "typ": "JWT"}, map[string]any{
		"iss": sa.ClientEmail, "scope": "https://www.googleapis.com/auth/firebase.messaging",
		"aud": tokenURL, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	}, func(b []byte) ([]byte, error) {
		h := sha256.Sum256(b)
		return rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, h[:])
	})
	if err != nil {
		return "", "", Permanent(err)
	}
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {assertion}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", "", Permanent(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := f.client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode != http.StatusOK {
		return "", "", HTTPStatusError(resp.StatusCode, "FCM OAuth token: "+string(body))
	}
	var tok struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &tok); err != nil || tok.AccessToken == "" {
		return "", "", errors.New("FCM OAuth token: invalid response")
	}
	if tok.ExpiresIn <= 0 {
		tok.ExpiresIn = 3600
	}
	f.mu.Lock()
	f.tokens[cacheKey] = cachedToken{value: tok.AccessToken, expires: now.Add(time.Duration(tok.ExpiresIn-60) * time.Second)}
	f.mu.Unlock()
	return tok.AccessToken, sa.ProjectID, nil
}

// FCMMessage converts an SNS GCM payload into an FCM v1 message for token.
// It accepts the FCM v1 format ({"fcmV1Message": {"message": {...}}}) and
// the legacy GCM format ({"notification": {...}, "data": {...},
// "priority": "high", "time_to_live": 60}).
func FCMMessage(payload, token string) (map[string]any, error) {
	var doc map[string]any
	if err := json.Unmarshal([]byte(payload), &doc); err != nil {
		return nil, Permanent(fmt.Errorf("GCM payload is not JSON: %v", err))
	}
	if v1, ok := doc["fcmV1Message"].(map[string]any); ok {
		msg, _ := v1["message"].(map[string]any)
		if msg == nil {
			return nil, Permanent(errors.New("fcmV1Message.message is required"))
		}
		msg["token"] = token
		delete(msg, "topic")
		delete(msg, "condition")
		return msg, nil
	}
	msg := map[string]any{"token": token}
	android := map[string]any{}
	if n, ok := doc["notification"].(map[string]any); ok {
		notification := map[string]any{}
		androidNotification := map[string]any{}
		for k, v := range n {
			s := fmt.Sprint(v)
			switch k {
			case "title", "body":
				notification[k] = s
			case "image":
				notification["image"] = s
			case "android_channel_id":
				androidNotification["channel_id"] = s
			case "sound", "icon", "tag", "color", "click_action", "body_loc_key", "title_loc_key":
				androidNotification[k] = s
			}
		}
		if len(notification) > 0 {
			msg["notification"] = notification
		}
		if len(androidNotification) > 0 {
			android["notification"] = androidNotification
		}
	}
	if d, ok := doc["data"].(map[string]any); ok {
		data := map[string]string{}
		for k, v := range d {
			switch t := v.(type) {
			case string:
				data[k] = t
			default:
				b, _ := json.Marshal(t)
				data[k] = string(b)
			}
		}
		msg["data"] = data
	}
	if p, ok := doc["priority"].(string); ok {
		if strings.EqualFold(p, "high") {
			android["priority"] = "HIGH"
		} else {
			android["priority"] = "NORMAL"
		}
	}
	if ttl, ok := doc["time_to_live"].(float64); ok {
		android["ttl"] = strconv.Itoa(int(ttl)) + "s"
	}
	if ck, ok := doc["collapse_key"].(string); ok {
		android["collapse_key"] = ck
	}
	if len(android) > 0 {
		msg["android"] = android
	}
	if _, hasN := msg["notification"]; !hasN {
		if _, hasD := msg["data"]; !hasD {
			return nil, Permanent(errors.New("GCM payload needs notification or data"))
		}
	}
	return msg, nil
}

// Deliver implements Provider.
func (f *FCM) Deliver(ctx context.Context, msg *Message) error {
	fcmMsg, err := FCMMessage(msg.Body, msg.Target)
	if err != nil {
		return err
	}
	token, project, err := f.accessToken(ctx, msg.Credential)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{"message": fcmMsg})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(f.opts.BaseURL, "/")+"/v1/projects/"+url.PathEscape(project)+"/messages:send", bytes.NewReader(body))
	if err != nil {
		return Permanent(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	return fcmError(resp.StatusCode, respBody, f, msg.Credential)
}

func fcmError(status int, body []byte, f *FCM, cred string) error {
	var e struct {
		Error struct {
			Status  string `json:"status"`
			Message string `json:"message"`
			Details []struct {
				ErrorCode string `json:"errorCode"`
			} `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &e)
	code := e.Error.Status
	for _, d := range e.Error.Details {
		if d.ErrorCode != "" {
			code = d.ErrorCode
		}
	}
	text := fmt.Sprintf("FCM %d %s: %s", status, code, e.Error.Message)
	switch code {
	case "UNREGISTERED", "SENDER_ID_MISMATCH":
		return InvalidEndpoint("%s", text)
	case "INVALID_ARGUMENT":
		if strings.Contains(strings.ToLower(e.Error.Message), "registration token") {
			return InvalidEndpoint("%s", text)
		}
		return Permanent(errors.New(text))
	case "THIRD_PARTY_AUTH_ERROR", "PERMISSION_DENIED":
		return Permanent(errors.New(text))
	}
	if status == http.StatusUnauthorized {
		f.mu.Lock()
		delete(f.tokens, fmt.Sprintf("%x", sha256.Sum256([]byte(cred))))
		f.mu.Unlock()
		return errors.New(text)
	}
	if status == http.StatusNotFound {
		return InvalidEndpoint("%s", text)
	}
	return HTTPStatusError(status, text)
}
