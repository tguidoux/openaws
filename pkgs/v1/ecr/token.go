package ecr

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

// AuthorizationToken is the ECR token returned by GetAuthorizationToken:
// the value clients use as the password of `docker login` (HTTP Basic
// "AWS:<token>").
type AuthorizationToken struct {
	Token      string
	ExpiresAt  time.Time
	ProxyURL   string
	AccessKeyID string
}

// NewAuthorizationToken issues an HMAC-signed token bound to an access
// key. The token is "<base64url(accessKeyID:expiry:signature)>"; no secret
// is stored, the signature is verified with the server secret.
func (e *Engine) NewAuthorizationToken(accessKeyID string) (*AuthorizationToken, error) {
	if len(e.opts.Secret) == 0 {
		return nil, fmt.Errorf("ecr: a server secret is required to sign authorization tokens")
	}
	expiresAt := e.now().Add(time.Duration(e.opts.AuthTokenTTLHours) * time.Hour)
	payload := fmt.Sprintf("%s:%d", accessKeyID, expiresAt.Unix())
	mac := hmac.New(sha256.New, e.opts.Secret)
	mac.Write([]byte(payload))
	sig := hex.EncodeToString(mac.Sum(nil))
	token := base64.RawURLEncoding.EncodeToString([]byte(payload + ":" + sig))
	return &AuthorizationToken{
		Token: token, ExpiresAt: expiresAt, ProxyURL: e.opts.NodeAddress, AccessKeyID: accessKeyID,
	}, nil
}

// VerifyAuthorizationToken checks a token and returns the access key it was
// issued for.
func (e *Engine) VerifyAuthorizationToken(token string) (string, error) {
	if len(e.opts.Secret) == 0 {
		return "", fmt.Errorf("ecr: a server secret is required to verify authorization tokens")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(token))
	if err != nil {
		return "", fmt.Errorf("invalid authorization token")
	}
	parts := strings.Split(string(raw), ":")
	if len(parts) != 3 {
		return "", fmt.Errorf("invalid authorization token")
	}
	accessKeyID, expiry, sig := parts[0], parts[1], parts[2]
	payload := accessKeyID + ":" + expiry
	mac := hmac.New(sha256.New, e.opts.Secret)
	mac.Write([]byte(payload))
	want := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(want), []byte(sig)) {
		return "", fmt.Errorf("invalid authorization token")
	}
	var unix int64
	if _, err := fmt.Sscanf(expiry, "%d", &unix); err != nil {
		return "", fmt.Errorf("invalid authorization token")
	}
	if e.now().Unix() > unix {
		return "", fmt.Errorf("the authorization token is expired")
	}
	return accessKeyID, nil
}
