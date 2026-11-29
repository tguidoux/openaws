// Package intake serves the non-AWS metric intakes of OpenCloudWatch on the
// API port: the Datadog HTTP API (/api/v1/series, /api/v2/series,
// /api/v1/distribution_points, /api/beta/sketches, /api/v1/validate and the
// agent's check_run / metadata endpoints), OTLP/HTTP (/v1/metrics) and
// Prometheus remote_write (/api/v1/write). The OTLP/gRPC and DogStatsD
// listeners (packages otlpgrpc and statsdudp) reuse its Sink.
//
// Authentication uses openaws access keys, sent as the Datadog DD-API-KEY
// header (or api_key query parameter), OTLP "Authorization: Bearer <key>" /
// "api-key" headers, or remote_write basic auth (access key ID / secret).
// The key is the credential's secret access key or "<accessKeyId>:<secret>"
// (see Authenticator); data is stored in the credential's account.
package intake

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"

	cwmetrics "github.com/tguidoux/openaws/apps/go/cloudwatch/server/metrics"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
)

// Intake names (used in metrics and logs).
const (
	Datadog     = "datadog"
	OTLPHTTP    = "otlp_http"
	OTLPGRPC    = "otlp_grpc"
	RemoteWrite = "remote_write"
	StatsD      = "statsd"
)

// Sink stores converted data points and records the intake metrics.
type Sink struct {
	Engine *cloudwatch.Engine
	Log    logger.LoggerInterface
}

// Store writes data points for an account.
func (s *Sink) Store(ctx context.Context, intake, account string, data []model.Datum) (cloudwatch.PutResult, error) {
	if len(data) == 0 {
		return cloudwatch.PutResult{}, nil
	}
	res, err := s.Engine.Put(ctx, account, data)
	if err != nil {
		return res, err
	}
	cwmetrics.IngestedPoints.WithLabelValues(intake).Add(float64(res.Accepted))
	if res.Dropped > 0 {
		cwmetrics.DroppedPoints.WithLabelValues(intake, "out_of_range").Add(float64(res.Dropped))
	}
	return res, nil
}

// Authenticator resolves the account of an intake API key. A key is an
// openaws credential given as its secret access key, as
// "<accessKeyId>:<secretAccessKey>", or (when AcceptAccessKeyID is set) as
// its access key ID alone.
type Authenticator struct {
	// Credentials validates keys. When nil, authentication is disabled and
	// every request goes to DefaultAccount.
	Credentials credentials.CredentialStore
	// DefaultAccount is used when authentication is disabled.
	DefaultAccount string
	// AcceptAccessKeyID also accepts the (non-secret) access key ID as a key.
	AcceptAccessKeyID bool
	// IAM, when set, authenticates keys with OpenIAM instead of Credentials:
	// keys must be "<accessKeyId>:<secretAccessKey>" (or remote_write basic
	// auth), and the caller must be allowed the cloudwatch:PutMetricData
	// action (or the action of the endpoint). It returns the account.
	IAM func(ctx context.Context, keyID, secret string) (string, error)

	mu        sync.Mutex
	bySecret  map[string]string // secret -> credential ID
	refreshed time.Time
}

// secretIndexTTL bounds how often the secret index is rebuilt on a miss.
const secretIndexTTL = 10 * time.Second

// ErrUnauthorized is returned for a missing or unknown key.
var ErrUnauthorized = errors.New("invalid or missing API key")

// Enabled reports whether keys are checked.
func (a *Authenticator) Enabled() bool { return a.Credentials != nil || a.IAM != nil }

// Account validates an API key and returns its account.
func (a *Authenticator) Account(key string) (string, error) {
	return a.AccountContext(context.Background(), key)
}

// AccountContext is Account with a request context (OpenIAM calls).
func (a *Authenticator) AccountContext(ctx context.Context, key string) (string, error) {
	key = strings.TrimSpace(key)
	if a.IAM != nil {
		id, secret, ok := strings.Cut(key, ":")
		if !ok || id == "" || secret == "" {
			return "", ErrUnauthorized
		}
		return a.iamAccount(ctx, id, secret)
	}
	if a.Credentials == nil {
		return a.DefaultAccount, nil
	}
	if key == "" {
		return "", ErrUnauthorized
	}
	if id, secret, ok := strings.Cut(key, ":"); ok {
		return a.AccountWithSecret(id, secret)
	}
	if a.AcceptAccessKeyID {
		if cred, err := a.Credentials.GetByAccessKeyID(key); err == nil && cred != nil {
			return accountOf(cred, a.DefaultAccount), nil
		}
	}
	return a.accountBySecret(key)
}

func (a *Authenticator) iamAccount(ctx context.Context, keyID, secret string) (string, error) {
	account, err := a.IAM(ctx, strings.TrimSpace(keyID), secret)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrUnauthorized, err)
	}
	if account == "" {
		account = a.DefaultAccount
	}
	return account, nil
}

// AccountWithSecret validates an access key ID and its secret.
func (a *Authenticator) AccountWithSecret(keyID, secret string) (string, error) {
	if a.IAM != nil {
		return a.iamAccount(context.Background(), keyID, secret)
	}
	if a.Credentials == nil {
		return a.DefaultAccount, nil
	}
	cred, err := a.Credentials.GetByAccessKeyID(strings.TrimSpace(keyID))
	if err != nil || cred == nil {
		return "", ErrUnauthorized
	}
	if subtle.ConstantTimeCompare([]byte(cred.SecretAccessKey), []byte(secret)) != 1 {
		return "", ErrUnauthorized
	}
	return accountOf(cred, a.DefaultAccount), nil
}

// accountBySecret finds the credential whose secret is key. The secret index
// is rebuilt (at most every secretIndexTTL) on a miss, and every hit is
// re-validated against the store so deleted keys are rejected immediately.
func (a *Authenticator) accountBySecret(key string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	id, ok := a.bySecret[key]
	if !ok && time.Since(a.refreshed) > secretIndexTTL {
		a.rebuildSecretIndex()
		id, ok = a.bySecret[key]
	}
	if !ok {
		return "", ErrUnauthorized
	}
	cred, err := a.Credentials.Get(id)
	if err != nil || cred == nil || subtle.ConstantTimeCompare([]byte(cred.SecretAccessKey), []byte(key)) != 1 {
		delete(a.bySecret, key)
		return "", ErrUnauthorized
	}
	return accountOf(cred, a.DefaultAccount), nil
}

func (a *Authenticator) rebuildSecretIndex() {
	a.refreshed = time.Now()
	list, err := a.Credentials.List()
	if err != nil {
		return
	}
	idx := make(map[string]string, len(list))
	for _, c := range list {
		full, err := a.Credentials.Get(c.ID)
		if err == nil && full != nil && full.SecretAccessKey != "" {
			idx[full.SecretAccessKey] = full.ID
		}
	}
	a.bySecret = idx
}

func accountOf(c *credentials.Credential, fallback string) string {
	if c.AccountID != "" {
		return c.AccountID
	}
	return fallback
}

// Options configures the HTTP intakes.
type Options struct {
	Sink *Sink
	Auth *Authenticator
	// Namespaces assigned by each intake (unless overridden per metric).
	DatadogNamespace     string
	OTLPNamespace        string
	PrometheusNamespace  string
	OTLPResourceDims     []string
	DatadogEnabled       bool
	OTLPEnabled          bool
	RemoteWriteEnabled   bool
	MaxBodyBytes         int64
	MaxDecompressedBytes int64
}

// Routes registers the enabled intake routes on mux.
func Routes(mux *http.ServeMux, opts Options) {
	if opts.MaxBodyBytes <= 0 {
		opts.MaxBodyBytes = 10 << 20
	}
	if opts.MaxDecompressedBytes <= 0 {
		opts.MaxDecompressedBytes = 64 << 20
	}
	if opts.DatadogEnabled {
		registerDatadog(mux, opts)
	}
	if opts.OTLPEnabled {
		registerOTLP(mux, opts)
	}
	if opts.RemoteWriteEnabled {
		registerRemoteWrite(mux, opts)
	}
}

// readBody reads a request body, undoing Content-Encoding (gzip, deflate, zstd).
func readBody(r *http.Request, maxBody, maxDecompressed int64) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("reading body: %w", err)
	}
	if int64(len(raw)) > maxBody {
		return nil, errTooLarge
	}
	var rd io.Reader
	switch strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding"))) {
	case "", "identity":
		return raw, nil
	case "gzip", "x-gzip":
		gz, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("invalid gzip body: %w", err)
		}
		defer gz.Close()
		rd = gz
	case "deflate":
		zr, err := zlib.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("invalid deflate body: %w", err)
		}
		defer zr.Close()
		rd = zr
	case "zstd":
		zr, err := zstd.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("invalid zstd body: %w", err)
		}
		defer zr.Close()
		rd = zr
	default:
		return nil, fmt.Errorf("unsupported Content-Encoding %q", r.Header.Get("Content-Encoding"))
	}
	out, err := io.ReadAll(io.LimitReader(rd, maxDecompressed+1))
	if err != nil {
		return nil, fmt.Errorf("decompressing body: %w", err)
	}
	if int64(len(out)) > maxDecompressed {
		return nil, errTooLarge
	}
	return out, nil
}

var errTooLarge = errors.New("payload too large")

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func observe(intake, outcome string) {
	cwmetrics.IntakeRequests.WithLabelValues(intake, outcome).Inc()
}
