package ecr

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// AuthorizationToken is the ECR token returned by GetAuthorizationToken:
// the value clients use as the password of `docker login` (HTTP Basic
// "AWS:<token>").
type AuthorizationToken struct {
	Token       string
	ExpiresAt   time.Time
	ProxyURL    string
	AccessKeyID string
}

// AuthorizationTokenInput describes the caller a token is issued for.
type AuthorizationTokenInput struct {
	// AccessKeyID is the access key of the caller of GetAuthorizationToken.
	AccessKeyID string
	// SessionToken is the session token of temporary (STS) credentials, so
	// the registry can resolve the caller again on every request.
	SessionToken string
	// NotAfter caps the token lifetime (the expiration of temporary
	// credentials, or of the token a /v2/token Bearer token is derived from).
	NotAfter time.Time
}

// AuthorizationClaims are the contents of a valid authorization token.
type AuthorizationClaims struct {
	AccessKeyID  string
	SessionToken string
	ExpiresAt    time.Time
}

// tokenPayload is the encrypted part of a token.
type tokenPayload struct {
	AccessKeyID  string `json:"k"`
	SessionToken string `json:"t,omitempty"`
	ExpiresAt    int64  `json:"e"`
}

// errInvalidToken is returned for every malformed or forged token.
var errInvalidToken = fmt.Errorf("invalid authorization token")

// NewAuthorizationToken issues a token bound to an access key.
func (e *Engine) NewAuthorizationToken(accessKeyID string) (*AuthorizationToken, error) {
	return e.IssueAuthorizationToken(AuthorizationTokenInput{AccessKeyID: accessKeyID})
}

// IssueAuthorizationToken issues a token bound to the caller's access key
// (and session token). The claims are sealed with AES-256-GCM under a key
// derived from the server secret: the token is opaque (the session token is
// not readable) and cannot be forged or altered without the secret.
func (e *Engine) IssueAuthorizationToken(in AuthorizationTokenInput) (*AuthorizationToken, error) {
	if in.AccessKeyID == "" {
		return nil, fmt.Errorf("ecr: an access key is required to issue an authorization token")
	}
	aead, err := e.tokenAEAD()
	if err != nil {
		return nil, err
	}
	expiresAt := e.now().Add(time.Duration(e.opts.AuthTokenTTLHours) * time.Hour)
	if !in.NotAfter.IsZero() && in.NotAfter.Before(expiresAt) {
		expiresAt = in.NotAfter.UTC()
	}
	plaintext, err := json.Marshal(tokenPayload{AccessKeyID: in.AccessKeyID, SessionToken: in.SessionToken, ExpiresAt: expiresAt.Unix()})
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("ecr: generating token nonce: %w", err)
	}
	sealed := aead.Seal(nonce, nonce, plaintext, nil)
	return &AuthorizationToken{
		Token:       base64.RawURLEncoding.EncodeToString(sealed),
		ExpiresAt:   time.Unix(expiresAt.Unix(), 0).UTC(),
		ProxyURL:    e.opts.NodeAddress,
		AccessKeyID: in.AccessKeyID,
	}, nil
}

// ParseAuthorizationToken checks a token (integrity and expiry) and returns
// its claims.
func (e *Engine) ParseAuthorizationToken(token string) (*AuthorizationClaims, error) {
	aead, err := e.tokenAEAD()
	if err != nil {
		return nil, err
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(token))
	if err != nil || len(raw) < aead.NonceSize()+aead.Overhead() {
		return nil, errInvalidToken
	}
	plaintext, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], nil)
	if err != nil {
		return nil, errInvalidToken
	}
	var p tokenPayload
	if err := json.Unmarshal(plaintext, &p); err != nil || p.AccessKeyID == "" {
		return nil, errInvalidToken
	}
	if e.now().Unix() > p.ExpiresAt {
		return nil, fmt.Errorf("the authorization token is expired")
	}
	return &AuthorizationClaims{
		AccessKeyID: p.AccessKeyID, SessionToken: p.SessionToken, ExpiresAt: time.Unix(p.ExpiresAt, 0).UTC(),
	}, nil
}

// VerifyAuthorizationToken checks a token and returns the access key it was
// issued for.
func (e *Engine) VerifyAuthorizationToken(token string) (string, error) {
	c, err := e.ParseAuthorizationToken(token)
	if err != nil {
		return "", err
	}
	return c.AccessKeyID, nil
}

// tokenAEAD returns the cipher sealing authorization tokens.
func (e *Engine) tokenAEAD() (cipher.AEAD, error) {
	if len(e.opts.Secret) == 0 {
		return nil, fmt.Errorf("ecr: a server secret is required to sign authorization tokens")
	}
	mac := hmac.New(sha256.New, e.opts.Secret)
	mac.Write([]byte("openecr authorization token v2"))
	block, err := aes.NewCipher(mac.Sum(nil))
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
