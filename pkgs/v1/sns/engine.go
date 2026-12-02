// Package sns holds the domain logic of the OpenSNS service: topics,
// subscriptions (with filter policies), platform applications and endpoints
// (mobile push), app keys for device self-registration, SMS opt-outs, and the
// durable delivery pipeline (retries, dead-letter queues, delivery log).
// Wire-protocol concerns live in apps/go/sns/server; delivery providers
// (FCM, APNs, Web Push, HTTP, SQS, SMTP, SMS) live in the delivery package.
package sns

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/sns/delivery"
)

// kv buckets.
const (
	bucketTopics         = "sns_topics"
	bucketSubscriptions  = "sns_subscriptions"   // <topicName>/<subID>
	bucketApps           = "sns_apps"            // <platform>/<name>
	bucketEndpoints      = "sns_endpoints"       // <platform>/<app>/<endpointID>
	bucketEndpointTokens = "sns_endpoint_tokens" // <platform>/<app>/<sha256(token)> -> endpointID
	bucketUserEndpoints  = "sns_user_endpoints"  // <userID>\x00<endpointARN>
	bucketAppKeys        = "sns_app_keys"        // <id>
	bucketAppKeyHashes   = "sns_app_key_hashes"  // <sha256(key)> -> id
	bucketDedup          = "sns_dedup"           // <topicName>/<dedupID>
	bucketQueue          = "sns_delivery_queue"  // <due>/<taskID>
	bucketLog            = "sns_delivery_log"    // <inverted time>/<recordID>
	bucketLogIndex       = "sns_delivery_log_ix" // <recordID> -> log key
	bucketOptOut         = "sns_sms_optout"      // <phone>
	bucketSettings       = "sns_settings"        // sms attributes, signing key
)

// Options configures an Engine.
type Options struct {
	// Region is the AWS region used in ARNs.
	Region string
	// AccountID is the AWS account ID used in ARNs.
	AccountID string
	// Secret encrypts platform credentials at rest (required).
	Secret string
	// PublicURL is the base URL of the API as seen by subscribers
	// (SubscribeURL, UnsubscribeURL and SigningCertURL).
	PublicURL string
	// Providers deliver messages, keyed by subscription protocol ("http",
	// "https", "sqs", "email", "email-json", "sms") or platform ("GCM", "APNS",
	// "APNS_SANDBOX", "WEBPUSH", "FAKE"). Missing providers fail deliveries.
	Providers map[string]delivery.Provider
	// Workers is the number of concurrent deliveries (default 16).
	Workers int
	// PollInterval is how often the pipeline looks for due deliveries
	// (default 250ms; publishes wake it immediately).
	PollInterval time.Duration
	// RetryBaseDelay is the first retry delay (default 1s), doubled per
	// attempt up to RetryMaxDelay (default 5m).
	RetryBaseDelay time.Duration
	// RetryMaxDelay caps the retry delay.
	RetryMaxDelay time.Duration
	// MaxAttempts is the number of delivery attempts before a message is
	// dead-lettered or dropped (default 10; a subscription DeliveryPolicy
	// numRetries overrides it for HTTP/S).
	MaxAttempts int
	// LogSize is the number of delivery log records kept (default 1000).
	LogSize int
	// Log receives pipeline errors (optional).
	Log logger.LoggerInterface
	// Now returns the current time (tests).
	Now func() time.Time
}

// Engine is the domain engine of the OpenSNS service. It stores its state
// in the shared transactional kv store (pkgs/v1/common/kv).
type Engine struct {
	store kv.Store
	opts  Options
	aead  cipher.AEAD

	signer *signer

	wake     chan struct{}
	stop     chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup
	mu       sync.Mutex
	started  bool
	inflight map[string]bool
	logMu    sync.Mutex
	seq      atomic.Int64
}

// New creates an Engine on store. The delivery pipeline starts with Start.
func New(store kv.Store, opts Options) (*Engine, error) {
	if opts.Region == "" || opts.AccountID == "" {
		return nil, errors.New("sns: region and account ID are required")
	}
	if opts.Secret == "" {
		return nil, errors.New("sns: secret is required")
	}
	if opts.Workers <= 0 {
		opts.Workers = 16
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = 250 * time.Millisecond
	}
	if opts.RetryBaseDelay <= 0 {
		opts.RetryBaseDelay = time.Second
	}
	if opts.RetryMaxDelay <= 0 {
		opts.RetryMaxDelay = 5 * time.Minute
	}
	if opts.MaxAttempts <= 0 {
		opts.MaxAttempts = 10
	}
	if opts.LogSize <= 0 {
		opts.LogSize = 1000
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Providers == nil {
		opts.Providers = map[string]delivery.Provider{}
	}
	opts.PublicURL = strings.TrimRight(opts.PublicURL, "/")

	key := sha256.Sum256([]byte("opensns-credentials:" + opts.Secret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, fmt.Errorf("sns: creating cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("sns: creating cipher: %w", err)
	}
	e := &Engine{
		store: store, opts: opts, aead: aead,
		wake: make(chan struct{}, 1), stop: make(chan struct{}), inflight: map[string]bool{},
	}
	if e.signer, err = e.loadSigner(); err != nil {
		return nil, err
	}
	return e, nil
}

// Region returns the engine region.
func (e *Engine) Region() string { return e.opts.Region }

// AccountID returns the engine account ID.
func (e *Engine) AccountID() string { return e.opts.AccountID }

// PublicURL returns the public base URL of the API.
func (e *Engine) PublicURL() string { return e.opts.PublicURL }

func (e *Engine) now() time.Time { return e.opts.Now().UTC() }

func (e *Engine) arnPrefix() string {
	return "arn:aws:sns:" + e.opts.Region + ":" + e.opts.AccountID + ":"
}

// TopicARN returns the ARN of a topic name.
func (e *Engine) TopicARN(name string) string { return e.arnPrefix() + name }

// UserARN returns the virtual ARN that targets every endpoint of a user in
// Publish (OpenSNS extension: arn:aws:sns:<region>:<account>:user/<userId>).
func (e *Engine) UserARN(userID string) string { return e.arnPrefix() + "user/" + userID }

// ARNKind classifies an SNS ARN of this account.
type ARNKind int

// ARN kinds.
const (
	ARNInvalid ARNKind = iota
	ARNTopic
	ARNSubscription
	ARNApplication
	ARNEndpoint
	ARNUser
)

// ParsedARN is a decomposed SNS ARN.
type ParsedARN struct {
	Kind     ARNKind
	Topic    string // topic name (topic, subscription)
	SubID    string
	Platform string // application, endpoint
	App      string
	Endpoint string
	User     string
}

// ParseARN decomposes an SNS ARN of this account (Kind ARNInvalid otherwise).
func (e *Engine) ParseARN(arn string) ParsedARN {
	rest, ok := strings.CutPrefix(arn, e.arnPrefix())
	if !ok || rest == "" {
		return ParsedARN{}
	}
	if r, ok := strings.CutPrefix(rest, "app/"); ok {
		parts := strings.Split(r, "/")
		if len(parts) == 2 && parts[0] != "" && parts[1] != "" {
			return ParsedARN{Kind: ARNApplication, Platform: parts[0], App: parts[1]}
		}
		return ParsedARN{}
	}
	if r, ok := strings.CutPrefix(rest, "endpoint/"); ok {
		parts := strings.Split(r, "/")
		if len(parts) == 3 && parts[0] != "" && parts[1] != "" && parts[2] != "" {
			return ParsedARN{Kind: ARNEndpoint, Platform: parts[0], App: parts[1], Endpoint: parts[2]}
		}
		return ParsedARN{}
	}
	if r, ok := strings.CutPrefix(rest, "user/"); ok && r != "" {
		return ParsedARN{Kind: ARNUser, User: r}
	}
	if topic, sub, ok := strings.Cut(rest, ":"); ok {
		if topic != "" && sub != "" && !strings.Contains(sub, ":") {
			return ParsedARN{Kind: ARNSubscription, Topic: topic, SubID: sub}
		}
		return ParsedARN{}
	}
	if strings.Contains(rest, "/") {
		return ParsedARN{}
	}
	return ParsedARN{Kind: ARNTopic, Topic: rest}
}

// encrypt seals a secret for storage ("" stays "").
func (e *Engine) encrypt(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	nonce := make([]byte, e.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(e.aead.Seal(nonce, nonce, []byte(plain), nil)), nil
}

// decrypt opens a secret sealed by encrypt.
func (e *Engine) decrypt(sealed string) (string, error) {
	if sealed == "" {
		return "", nil
	}
	data, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil || len(data) < e.aead.NonceSize() {
		return "", errors.New("sns: corrupted secret")
	}
	plain, err := e.aead.Open(nil, data[:e.aead.NonceSize()], data[e.aead.NonceSize():], nil)
	if err != nil {
		return "", errors.New("sns: cannot decrypt secret (was the server secret changed?)")
	}
	return string(plain), nil
}

func sha256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("sns: crypto/rand failed: %v", err))
	}
	return hex.EncodeToString(b)
}

func (e *Engine) logf(format string, args ...any) {
	if e.opts.Log != nil {
		e.opts.Log.Errorf(format, args...)
	}
}

func copyMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func isNotFound(err error) bool { return errors.Is(err, kv.ErrNotFound) }

// paginate returns the page of items (sorted by key) after the token, and
// the next token ("" on the last page).
func paginate[T any](items []T, key func(T) string, p Page) ([]T, string) {
	start := 0
	if p.NextToken != "" {
		start = len(items)
		for i, it := range items {
			if key(it) > p.NextToken {
				start = i
				break
			}
		}
	}
	end := start + p.limit()
	if end >= len(items) {
		return items[start:], ""
	}
	return items[start:end], key(items[end-1])
}
