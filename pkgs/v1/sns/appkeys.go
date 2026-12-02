package sns

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// AppKeyPrefix starts every app key.
const AppKeyPrefix = "osk_"

// AppKeyInput configures a new app key.
type AppKeyInput struct {
	// ApplicationARNs are the platform applications devices may register to.
	ApplicationARNs []string
	// Topics are the topic names (or path.Match patterns) devices may
	// subscribe themselves to.
	Topics      []string
	Description string
	// AllowUnverifiedUserIDs lets devices set any UserId without a user
	// token signed by your backend. Only for development.
	AllowUnverifiedUserIDs bool
}

// CreatedAppKey is the result of CreateAppKey: the secrets are only
// returned once.
type CreatedAppKey struct {
	*AppKey
	// Key is the public app key embedded in mobile apps.
	Key string
	// UserSecret signs user tokens on your backend (see UserToken).
	UserSecret string
}

type storedAppKey struct {
	AppKey
	UserSecret             string `json:"userSecret"` // encrypted
	AllowUnverifiedUserIDs bool   `json:"allowUnverifiedUserIds,omitempty"`
}

// CreateAppKey creates an app key.
func (e *Engine) CreateAppKey(in AppKeyInput) (*CreatedAppKey, error) {
	if len(in.ApplicationARNs) == 0 {
		return nil, errInvalidParameter("at least one platform application is required")
	}
	for _, arn := range in.ApplicationARNs {
		if _, err := e.GetPlatformApplication(arn); err != nil {
			return nil, err
		}
	}
	for _, t := range in.Topics {
		if _, err := path.Match(t, "x"); err != nil || t == "" {
			return nil, errInvalidParameter("Topics: invalid topic pattern %q", t)
		}
	}
	key := AppKeyPrefix + randomHex(24)
	userSecret := randomHex(32)
	encSecret, err := e.encrypt(userSecret)
	if err != nil {
		return nil, err
	}
	k := storedAppKey{
		AppKey: AppKey{
			ID: newUUID(), Prefix: key[:len(AppKeyPrefix)+6], Hash: sha256Hex(key),
			ApplicationARNs: in.ApplicationARNs, Topics: in.Topics, Description: in.Description, CreatedAt: e.now(),
		},
		UserSecret: encSecret, AllowUnverifiedUserIDs: in.AllowUnverifiedUserIDs,
	}
	err = e.store.Update(func(tx kv.Tx) error {
		if err := kv.PutJSON(tx, bucketAppKeys, k.ID, &k); err != nil {
			return err
		}
		return tx.Put(bucketAppKeyHashes, k.Hash, []byte(k.ID))
	})
	if err != nil {
		return nil, err
	}
	return &CreatedAppKey{AppKey: &k.AppKey, Key: key, UserSecret: userSecret}, nil
}

// AppKeyInfo is an app key listing entry.
type AppKeyInfo struct {
	AppKey
	AllowUnverifiedUserIDs bool
}

// ListAppKeys lists app keys (without secrets), newest first.
func (e *Engine) ListAppKeys() ([]*AppKeyInfo, error) {
	var keys []*storedAppKey
	err := e.store.View(func(r kv.Reader) error {
		var err error
		keys, err = kv.ListJSON[*storedAppKey](r, bucketAppKeys, "")
		return err
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].CreatedAt.After(keys[j].CreatedAt) })
	out := make([]*AppKeyInfo, len(keys))
	for i, k := range keys {
		out[i] = &AppKeyInfo{AppKey: k.AppKey, AllowUnverifiedUserIDs: k.AllowUnverifiedUserIDs}
	}
	return out, nil
}

// DeleteAppKey revokes an app key.
func (e *Engine) DeleteAppKey(id string) error {
	return e.store.Update(func(tx kv.Tx) error {
		var k storedAppKey
		if err := kv.GetJSON(tx, bucketAppKeys, id, &k); err != nil {
			if isNotFound(err) {
				return errNotFound("App key does not exist")
			}
			return err
		}
		if err := tx.Delete(bucketAppKeyHashes, k.Hash); err != nil {
			return err
		}
		return tx.Delete(bucketAppKeys, id)
	})
}

// AppKeyUserToken mints a user token for an app key (the same value your
// backend computes with UserToken and the key's user secret).
func (e *Engine) AppKeyUserToken(id, userID string, ttl time.Duration) (string, error) {
	var k storedAppKey
	err := e.store.View(func(r kv.Reader) error { return kv.GetJSON(r, bucketAppKeys, id, &k) })
	if isNotFound(err) {
		return "", errNotFound("App key does not exist")
	}
	if err != nil {
		return "", err
	}
	secret, err := e.decrypt(k.UserSecret)
	if err != nil {
		return "", err
	}
	if ttl <= 0 {
		ttl = 30 * 24 * time.Hour
	}
	return UserToken(secret, userID, e.now().Add(ttl)), nil
}

// UserToken computes the token that proves a device acts for userID:
// "<expiry unix>.<hex HMAC-SHA256(userSecret, userID + "." + expiry)>".
// Compute it on your backend after authenticating the user, and pass it to
// the app with the user ID.
func UserToken(userSecret, userID string, expires time.Time) string {
	exp := strconv.FormatInt(expires.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(userSecret))
	mac.Write([]byte(userID + "." + exp))
	return exp + "." + hex.EncodeToString(mac.Sum(nil))
}

func (e *Engine) verifyUserToken(secret, userID, token string) bool {
	exp, sig, ok := strings.Cut(token, ".")
	if !ok {
		return false
	}
	n, err := strconv.ParseInt(exp, 10, 64)
	if err != nil || e.now().Unix() > n {
		return false
	}
	want := UserToken(secret, userID, time.Unix(n, 0))
	_, wantSig, _ := strings.Cut(want, ".")
	return hmac.Equal([]byte(sig), []byte(wantSig))
}

// DeviceClient is an authenticated app key.
type DeviceClient struct {
	engine *Engine
	key    storedAppKey
}

func errUnauthorizedKey() error {
	return &Error{Code: "AuthorizationError", Message: "Invalid app key", Status: http.StatusUnauthorized}
}

// AuthenticateAppKey resolves a public app key.
func (e *Engine) AuthenticateAppKey(key string) (*DeviceClient, error) {
	if !strings.HasPrefix(key, AppKeyPrefix) {
		return nil, errUnauthorizedKey()
	}
	hash := sha256Hex(key)
	var k storedAppKey
	err := e.store.View(func(r kv.Reader) error {
		id, err := r.Get(bucketAppKeyHashes, hash)
		if err != nil {
			return err
		}
		return kv.GetJSON(r, bucketAppKeys, string(id), &k)
	})
	if err != nil {
		if isNotFound(err) {
			return nil, errUnauthorizedKey()
		}
		return nil, err
	}
	if !hmac.Equal([]byte(k.Hash), []byte(hash)) {
		return nil, errUnauthorizedKey()
	}
	return &DeviceClient{engine: e, key: k}, nil
}

// KeyID returns the app key ID.
func (c *DeviceClient) KeyID() string { return c.key.ID }

// DeviceApplication is a platform application a device may register to.
type DeviceApplication struct {
	ARN      string `json:"platformApplicationArn"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	// VapidPublicKey is set for WEBPUSH applications (browser subscription).
	VapidPublicKey string `json:"vapidPublicKey,omitempty"`
}

// Config returns what the key allows (applications and topic patterns).
func (c *DeviceClient) Config() ([]DeviceApplication, []string) {
	var apps []DeviceApplication
	for _, arn := range c.key.ApplicationARNs {
		app, err := c.engine.GetPlatformApplication(arn)
		if err != nil {
			continue
		}
		apps = append(apps, DeviceApplication{ARN: app.ARN, Name: app.Name, Platform: app.Platform, VapidPublicKey: app.Attributes["VapidPublicKey"]})
	}
	return apps, c.key.Topics
}

// RegisterInput is a device registration.
type RegisterInput struct {
	ApplicationARN string
	Token          string
	// PreviousToken moves an existing endpoint to a refreshed token.
	PreviousToken  string
	UserID         string
	UserToken      string
	CustomUserData string
	// Topics are subscribed after registration (must be allowed by the key).
	Topics []string
}

// Register creates or updates the endpoint of a device and subscribes it to
// the requested topics.
func (c *DeviceClient) Register(in RegisterInput) (*Endpoint, []string, error) {
	if !slices.Contains(c.key.ApplicationARNs, in.ApplicationARN) {
		return nil, nil, errAuthorization("This app key cannot register devices to %s", in.ApplicationARN)
	}
	if in.UserID != "" && !c.key.AllowUnverifiedUserIDs {
		secret, err := c.engine.decrypt(c.key.UserSecret)
		if err != nil {
			return nil, nil, err
		}
		if !c.engine.verifyUserToken(secret, in.UserID, in.UserToken) {
			return nil, nil, errAuthorization("Invalid or expired user token for user %q", in.UserID)
		}
	}
	for _, t := range in.Topics {
		if !c.topicAllowed(t) {
			return nil, nil, errAuthorization("This app key cannot subscribe to topic %q", t)
		}
	}
	attrs := map[string]string{"UserId": in.UserID}
	if in.PreviousToken != "" && in.PreviousToken != in.Token {
		if ep := c.engine.endpointByToken(in.ApplicationARN, in.PreviousToken); ep != nil {
			if existing := c.engine.endpointByToken(in.ApplicationARN, in.Token); existing != nil {
				// The new token already has an endpoint: drop the stale one.
				_ = c.engine.DeleteEndpoint(ep.ARN)
			} else if err := c.engine.SetEndpointAttributes(ep.ARN, map[string]string{"Token": in.Token}); err != nil {
				return nil, nil, err
			}
		}
	}
	ep, err := c.engine.RegisterDevice(in.ApplicationARN, in.Token, in.CustomUserData, attrs)
	if err != nil {
		return nil, nil, err
	}
	var subs []string
	for _, t := range in.Topics {
		arn, err := c.subscribe(ep, t)
		if err != nil {
			return nil, nil, err
		}
		subs = append(subs, arn)
	}
	return ep, subs, nil
}

func (c *DeviceClient) topicAllowed(name string) bool {
	for _, p := range c.key.Topics {
		if ok, _ := path.Match(p, name); ok {
			return true
		}
	}
	return false
}

// owned returns the endpoint if the device proves it holds its token.
func (c *DeviceClient) owned(endpointARN, token string) (*Endpoint, error) {
	ep, err := c.engine.GetEndpoint(endpointARN)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(c.key.ApplicationARNs, ep.ApplicationARN) || !hmac.Equal([]byte(ep.Token), []byte(token)) {
		return nil, errAuthorization("The token does not match this endpoint")
	}
	return ep, nil
}

func (c *DeviceClient) subscribe(ep *Endpoint, topic string) (string, error) {
	res, err := c.engine.Subscribe(c.engine.TopicARN(topic), ProtocolApplication, ep.ARN, nil)
	if err != nil {
		return "", err
	}
	return res.Subscription.ARN, nil
}

// Subscribe subscribes the device to a topic.
func (c *DeviceClient) Subscribe(endpointARN, token, topic string) (string, error) {
	ep, err := c.owned(endpointARN, token)
	if err != nil {
		return "", err
	}
	if !c.topicAllowed(topic) {
		return "", errAuthorization("This app key cannot subscribe to topic %q", topic)
	}
	return c.subscribe(ep, topic)
}

// Unsubscribe removes the device subscription of a topic.
func (c *DeviceClient) Unsubscribe(endpointARN, token, topic string) error {
	if _, err := c.owned(endpointARN, token); err != nil {
		return err
	}
	t, err := c.engine.GetTopic(c.engine.TopicARN(topic))
	if err != nil {
		return err
	}
	subs, err := c.engine.topicSubscriptions(t.Name)
	if err != nil {
		return err
	}
	for _, s := range subs {
		if s.Protocol == ProtocolApplication && s.Endpoint == endpointARN {
			return c.engine.Unsubscribe(s.ARN)
		}
	}
	return nil
}

// Subscriptions lists the topics the device is subscribed to.
func (c *DeviceClient) Subscriptions(endpointARN, token string) ([]string, error) {
	if _, err := c.owned(endpointARN, token); err != nil {
		return nil, err
	}
	var all []*Subscription
	err := c.engine.store.View(func(r kv.Reader) error {
		var err error
		all, err = kv.ListJSON[*Subscription](r, bucketSubscriptions, "")
		return err
	})
	if err != nil {
		return nil, err
	}
	var topics []string
	for _, s := range all {
		if s.Protocol == ProtocolApplication && s.Endpoint == endpointARN {
			topics = append(topics, strings.TrimPrefix(s.TopicARN, c.engine.arnPrefix()))
		}
	}
	sort.Strings(topics)
	return topics, nil
}

// Deregister deletes the device endpoint and its subscriptions.
func (c *DeviceClient) Deregister(endpointARN, token string) error {
	if _, err := c.owned(endpointARN, token); err != nil {
		return err
	}
	if err := c.engine.removeEndpointSubscriptions(endpointARN); err != nil {
		return err
	}
	return c.engine.DeleteEndpoint(endpointARN)
}

func (e *Engine) endpointByToken(appARN, token string) *Endpoint {
	p := e.ParseARN(appARN)
	var ep *Endpoint
	_ = e.store.View(func(r kv.Reader) error {
		id, err := r.Get(bucketEndpointTokens, endpointKey(p.Platform, p.App, sha256Hex(token)))
		if err != nil {
			return err
		}
		var v Endpoint
		if err := kv.GetJSON(r, bucketEndpoints, endpointKey(p.Platform, p.App, string(id)), &v); err != nil {
			return err
		}
		ep = &v
		return nil
	})
	return ep
}

func (e *Engine) removeEndpointSubscriptions(endpointARN string) error {
	return e.store.Update(func(tx kv.Tx) error {
		entries, err := tx.List(bucketSubscriptions, "")
		if err != nil {
			return err
		}
		for _, en := range entries {
			var s Subscription
			if err := kv.GetJSON(tx, bucketSubscriptions, en.Key, &s); err != nil {
				continue
			}
			if s.Protocol == ProtocolApplication && s.Endpoint == endpointARN {
				if err := tx.Delete(bucketSubscriptions, en.Key); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
