package delivery

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// APNs hosts.
const (
	APNSProductionURL = "https://api.push.apple.com"
	APNSSandboxURL    = "https://api.sandbox.push.apple.com"
)

// APNSOptions configures the Apple Push Notification service provider.
type APNSOptions struct {
	// BaseURL overrides the APNs host (tests). Empty uses production or
	// sandbox from the platform.
	BaseURL string
	// Client overrides the HTTP client.
	Client *http.Client
}

// APNS delivers to APNS and APNS_SANDBOX endpoints with token-based
// authentication, like AWS SNS: PlatformCredential is the .p8 signing key,
// PlatformPrincipal the key ID, and the ApplePlatformTeamID and
// ApplePlatformBundleID attributes identify the team and app (topic).
type APNS struct {
	opts   APNSOptions
	client *http.Client
	mu     sync.Mutex
	jwts   map[string]cachedToken
}

// NewAPNS creates the APNs provider.
func NewAPNS(opts APNSOptions) *APNS {
	c := opts.Client
	if c == nil {
		c = &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{
			ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
			MaxIdleConnsPerHost: 4, IdleConnTimeout: 5 * time.Minute,
		}}
	}
	return &APNS{opts: opts, client: c, jwts: map[string]cachedToken{}}
}

func parseP8(key string) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(key))
	if block == nil {
		return nil, errors.New("PlatformCredential is not a PEM .p8 key")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parsing .p8 key: %w", err)
	}
	ek, ok := k.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New(".p8 key must be an EC P-256 key")
	}
	return ek, nil
}

// ValidateAPNSCredential checks a .p8 key without network calls.
func ValidateAPNSCredential(key string) error {
	_, err := parseP8(key)
	return err
}

// providerToken returns a cached APNs provider JWT (valid up to 1h; renewed
// every 50 minutes as Apple recommends).
func (a *APNS) providerToken(p8, keyID, teamID string) (string, error) {
	cacheKey := fmt.Sprintf("%x", sha256.Sum256([]byte(p8+"|"+keyID+"|"+teamID)))
	a.mu.Lock()
	defer a.mu.Unlock()
	if t, ok := a.jwts[cacheKey]; ok && time.Now().Before(t.expires) {
		return t.value, nil
	}
	key, err := parseP8(p8)
	if err != nil {
		return "", Permanent(err)
	}
	tok, err := signJWT(map[string]any{"alg": "ES256", "kid": keyID}, map[string]any{"iss": teamID, "iat": time.Now().Unix()},
		func(b []byte) ([]byte, error) { return signES256(key, b) })
	if err != nil {
		return "", Permanent(err)
	}
	a.jwts[cacheKey] = cachedToken{value: tok, expires: time.Now().Add(50 * time.Minute)}
	return tok, nil
}

// signES256 returns the raw r||s JWS signature.
func signES256(key *ecdsa.PrivateKey, data []byte) ([]byte, error) {
	h := sha256.Sum256(data)
	r, s, err := ecdsa.Sign(rand.Reader, key, h[:])
	if err != nil {
		return nil, err
	}
	out := make([]byte, 64)
	r.FillBytes(out[:32])
	s.FillBytes(out[32:])
	return out, nil
}

// apnsPushType infers apns-push-type: the AWS.SNS.MOBILE.APNS.PUSH_TYPE
// attribute, else "background" for content-available-only payloads, else
// "alert".
func apnsPushType(msg *Message, payload map[string]any) string {
	if a, ok := msg.MessageAttributes["AWS.SNS.MOBILE.APNS.PUSH_TYPE"]; ok && a.StringValue != "" {
		return a.StringValue
	}
	aps, _ := payload["aps"].(map[string]any)
	if aps != nil {
		_, alert := aps["alert"]
		_, badge := aps["badge"]
		_, sound := aps["sound"]
		if ca, ok := aps["content-available"].(float64); ok && ca == 1 && !alert && !badge && !sound {
			return "background"
		}
	}
	return "alert"
}

// Deliver implements Provider.
func (a *APNS) Deliver(ctx context.Context, msg *Message) error {
	var payload map[string]any
	if err := json.Unmarshal([]byte(msg.Body), &payload); err != nil {
		return Permanent(fmt.Errorf("APNS payload is not JSON: %v", err))
	}
	if _, ok := payload["aps"]; !ok {
		return Permanent(errors.New("APNS payload needs an aps dictionary"))
	}
	if len(msg.Body) > 4096 {
		return Permanent(errors.New("APNS payload exceeds 4096 bytes"))
	}
	teamID, bundleID := msg.AppAttributes["ApplePlatformTeamID"], msg.AppAttributes["ApplePlatformBundleID"]
	if teamID == "" || bundleID == "" || msg.Principal == "" {
		return Permanent(errors.New("APNS application needs ApplePlatformTeamID, ApplePlatformBundleID and PlatformPrincipal (key ID)"))
	}
	jwt, err := a.providerToken(msg.Credential, msg.Principal, teamID)
	if err != nil {
		return err
	}
	base := a.opts.BaseURL
	if base == "" {
		base = APNSProductionURL
		if msg.Platform == "APNS_SANDBOX" {
			base = APNSSandboxURL
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+"/3/device/"+msg.Target, bytes.NewReader([]byte(msg.Body)))
	if err != nil {
		return Permanent(err)
	}
	pushType := apnsPushType(msg, payload)
	topic := bundleID
	switch pushType {
	case "voip":
		topic += ".voip"
	case "complication":
		topic += ".complication"
	case "fileprovider":
		topic += ".pushkit.fileprovider"
	case "location":
		topic += ".location-query"
	case "liveactivity":
		topic += ".push-type.liveactivity"
	}
	req.Header.Set("authorization", "bearer "+jwt)
	req.Header.Set("apns-topic", topic)
	req.Header.Set("apns-push-type", pushType)
	if pushType == "background" {
		req.Header.Set("apns-priority", "5")
	} else {
		req.Header.Set("apns-priority", "10")
	}
	if p, ok := msg.MessageAttributes["AWS.SNS.MOBILE.APNS.PRIORITY"]; ok {
		req.Header.Set("apns-priority", p.StringValue)
	}
	if ttl, ok := msg.MessageAttributes["AWS.SNS.MOBILE.APNS.TTL"]; ok {
		if n, err := strconv.ParseInt(ttl.StringValue, 10, 64); err == nil {
			req.Header.Set("apns-expiration", strconv.FormatInt(time.Now().Unix()+n, 10))
		}
	}
	if c, ok := msg.MessageAttributes["AWS.SNS.MOBILE.APNS.COLLAPSE_ID"]; ok {
		req.Header.Set("apns-collapse-id", c.StringValue)
	}
	req.Header.Set("content-type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	var e struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(body, &e)
	text := fmt.Sprintf("APNs %d %s", resp.StatusCode, e.Reason)
	switch e.Reason {
	case "BadDeviceToken", "Unregistered", "DeviceTokenNotForTopic":
		return InvalidEndpoint("%s", text)
	case "ExpiredProviderToken", "InvalidProviderToken":
		a.mu.Lock()
		a.jwts = map[string]cachedToken{}
		a.mu.Unlock()
		if e.Reason == "InvalidProviderToken" {
			return Permanent(errors.New(text))
		}
		return errors.New(text)
	}
	if resp.StatusCode == http.StatusGone {
		return InvalidEndpoint("%s", text)
	}
	return HTTPStatusError(resp.StatusCode, text)
}
