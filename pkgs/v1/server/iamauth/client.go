package iamauth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

// maxCacheEntries bounds the client cache.
const maxCacheEntries = 10000

// Client calls the OpenIAM internal API. It implements
// middleware.KeyResolver and caches answers (including rejections, so unknown
// keys do not hammer OpenIAM) for Config.CacheSeconds.
type Client struct {
	baseURL string
	token   string
	http    *http.Client
	ttl     time.Duration
	now     func() time.Time

	mu    sync.Mutex
	cache map[string]cacheEntry
}

type cacheEntry struct {
	key      []byte
	identity *iampolicy.Identity
	err      error
	expires  time.Time
}

// NewClient creates a client for the OpenIAM API at cfg.URL, authenticated
// with the shared openaws token.
func NewClient(cfg Config, token string) *Client {
	return &Client{
		baseURL: strings.TrimRight(cfg.URL, "/"), token: token,
		http: &http.Client{Timeout: 5 * time.Second}, ttl: cfg.cacheTTL(), now: time.Now,
		cache: map[string]cacheEntry{},
	}
}

// SigningKey implements middleware.KeyResolver.
func (c *Client) SigningKey(ctx context.Context, accessKeyID, sessionToken, date, region, service string) ([]byte, *iampolicy.Identity, error) {
	cacheKey := strings.Join([]string{"k", accessKeyID, hashOf(sessionToken), date, region, service}, "\x00")
	if e, ok := c.get(cacheKey); ok {
		return e.key, e.identity, e.err
	}
	var resp AuthResponse
	err := c.post(ctx, "signing-key", SigningKeyRequest{
		AccessKeyID: accessKeyID, SessionToken: sessionToken, Date: date, Region: region, Service: service,
	}, &resp)
	var key []byte
	if err == nil {
		if key, err = hex.DecodeString(resp.SigningKey); err != nil || resp.Identity == nil {
			err = fmt.Errorf("invalid OpenIAM response")
		}
	}
	c.put(cacheKey, cacheEntry{key: key, identity: resp.Identity, err: err}, resp.Identity)
	return key, resp.Identity, err
}

// AuthenticateSecret implements middleware.KeyResolver.
func (c *Client) AuthenticateSecret(ctx context.Context, accessKeyID, secret, sessionToken string) (*iampolicy.Identity, error) {
	cacheKey := strings.Join([]string{"s", accessKeyID, hashOf(secret), hashOf(sessionToken)}, "\x00")
	if e, ok := c.get(cacheKey); ok {
		return e.identity, e.err
	}
	var resp AuthResponse
	err := c.post(ctx, "authenticate", SecretRequest{AccessKeyID: accessKeyID, SecretAccessKey: secret, SessionToken: sessionToken}, &resp)
	if err == nil && resp.Identity == nil {
		err = fmt.Errorf("invalid OpenIAM response")
	}
	c.put(cacheKey, cacheEntry{identity: resp.Identity, err: err}, resp.Identity)
	return resp.Identity, err
}

func hashOf(s string) string {
	if s == "" {
		return ""
	}
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func (c *Client) get(k string) (cacheEntry, bool) {
	if c.ttl <= 0 {
		return cacheEntry{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.cache[k]
	if !ok || c.now().After(e.expires) {
		delete(c.cache, k)
		return cacheEntry{}, false
	}
	return e, true
}

// put caches successful answers and authentication rejections, but never
// transport failures (OpenIAM unavailable), which are retried.
func (c *Client) put(k string, e cacheEntry, id *iampolicy.Identity) {
	if c.ttl <= 0 {
		return
	}
	if e.err != nil {
		if _, rejected := e.err.(*middleware.AuthError); !rejected {
			return
		}
	}
	e.expires = c.now().Add(c.ttl)
	if id != nil && id.Expiration != nil && id.Expiration.Before(e.expires) {
		e.expires = *id.Expiration
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.cache) >= maxCacheEntries {
		now := c.now()
		for key, v := range c.cache {
			if now.After(v.expires) {
				delete(c.cache, key)
			}
		}
		if len(c.cache) >= maxCacheEntries {
			c.cache = map[string]cacheEntry{}
		}
	}
	c.cache[k] = e
}

func (c *Client) post(ctx context.Context, endpoint string, in, out any) error {
	data, err := json.Marshal(in)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+InternalPathPrefix+endpoint, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("calling OpenIAM: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("reading OpenIAM response: %w", err)
	}
	if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusNotFound {
		var e ErrorResponse
		if json.Unmarshal(body, &e) == nil && e.Code != "" {
			return &middleware.AuthError{Code: e.Code, Message: e.Message}
		}
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("OpenIAM returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return json.Unmarshal(body, out)
}
