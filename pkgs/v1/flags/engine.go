// Package flags is the OpenFlags domain engine: AWS AppConfig resources
// (applications, environments, configuration profiles, hosted configuration
// versions, deployment strategies, deployments, tags), the AppConfigData
// session protocol, and the OpenFlags extensions (flag management helpers,
// server-side evaluation, SDK keys, audit log).
//
// Everything is persisted in the shared kv store (pkgs/v1/common/kv), so
// OpenFlags runs on memory, SQLite, Badger or PostgreSQL. Wire-protocol
// concerns live in apps/go/flags/server.
package flags

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/id"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// kv buckets.
const (
	bucketApps     = "flags.apps"
	bucketEnvs     = "flags.envs"
	bucketProfiles = "flags.profiles"
	bucketVersions = "flags.versions"
	// bucketRetired keeps deleted versions an environment still serves.
	bucketRetired     = "flags.versions.retired"
	bucketStrategies  = "flags.strategies"
	bucketDeployments = "flags.deployments"
	bucketInProgress  = "flags.deployments.inprogress"
	bucketActive      = "flags.active"
	bucketTags        = "flags.tags"
	bucketSDKKeys     = "flags.sdkkeys"
	bucketSDKKeyHash  = "flags.sdkkeys.hash"
	bucketAudit       = "flags.audit"
	bucketCounters    = "flags.counters"
)

// Options configures an Engine.
type Options struct {
	// Region and AccountID are used in resource ARNs.
	Region    string
	AccountID string
	// Secret signs AppConfigData configuration tokens.
	Secret []byte
	// PollIntervalSeconds is the default AppConfigData poll interval
	// (NextPollIntervalInSeconds). Defaults to 60.
	PollIntervalSeconds int
	// AuditRetention caps the number of audit events kept (default 10000).
	AuditRetention int
	// Now overrides the clock (tests).
	Now func() time.Time
}

// Engine implements the OpenFlags domain operations. It is safe for
// concurrent use.
type Engine struct {
	store kv.Store
	opts  Options
	// deployMu serialises deployment state transitions (StartDeployment,
	// StopDeployment and the progress ticker).
	deployMu sync.Mutex
}

// New creates an engine on store and installs the predefined deployment
// strategies.
func New(store kv.Store, opts Options) (*Engine, error) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.PollIntervalSeconds <= 0 {
		opts.PollIntervalSeconds = 60
	}
	if opts.AuditRetention <= 0 {
		opts.AuditRetention = 10000
	}
	if len(opts.Secret) == 0 {
		return nil, fmt.Errorf("flags: a secret is required to sign configuration tokens")
	}
	e := &Engine{store: store, opts: opts}
	if err := e.installPredefinedStrategies(); err != nil {
		return nil, err
	}
	return e, nil
}

// Store returns the underlying kv store.
func (e *Engine) Store() kv.Store { return e.store }

// Region returns the configured region.
func (e *Engine) Region() string { return e.opts.Region }

func (e *Engine) now() time.Time { return e.opts.Now().UTC() }

type actorKey struct{}

// WithActor records who performs the operations made with ctx (an access
// key ID, "ui", ...). It appears in the audit log and CreatedBy fields.
func WithActor(ctx context.Context, actor string) context.Context {
	return context.WithValue(ctx, actorKey{}, actor)
}

// ActorFrom returns the actor stored in ctx ("anonymous" when unset).
func ActorFrom(ctx context.Context) string {
	if a, ok := ctx.Value(actorKey{}).(string); ok && a != "" {
		return a
	}
	return "anonymous"
}

const idAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

// newID returns a 7-character lowercase alphanumeric ID, the AppConfig ID
// format.
func newID() string {
	b := make([]byte, 7)
	if _, err := rand.Read(b); err != nil {
		return id.NewHexID()[:7]
	}
	for i := range b {
		b[i] = idAlphabet[int(b[i])%len(idAlphabet)]
	}
	return string(b)
}

func key(parts ...string) string { return strings.Join(parts, "/") }

func numKey(n int) string { return fmt.Sprintf("%010d", n) }

// nextCounter increments and returns a named counter inside tx.
func nextCounter(tx kv.Tx, name string) (int, error) {
	n := 0
	data, err := tx.Get(bucketCounters, name)
	switch {
	case err == nil:
		n, _ = strconv.Atoi(string(data))
	case err != kv.ErrNotFound:
		return 0, err
	}
	n++
	return n, tx.Put(bucketCounters, name, []byte(strconv.Itoa(n)))
}

// Page is one page of a list operation.
type Page[T any] struct {
	Items     []T
	NextToken string
}

// maxPageSize is the AppConfig MaxResults upper bound.
const maxPageSize = 50

// paginate slices items with AppConfig MaxResults / NextToken semantics.
// Tokens are opaque base64 offsets.
func paginate[T any](items []T, maxResults int, nextToken string) (Page[T], error) {
	if maxResults <= 0 || maxResults > maxPageSize {
		maxResults = maxPageSize
	}
	start := 0
	if nextToken != "" {
		raw, err := base64.RawURLEncoding.DecodeString(nextToken)
		if err != nil {
			return Page[T]{}, badRequest("invalid NextToken")
		}
		start, err = strconv.Atoi(string(raw))
		if err != nil || start < 0 || start > len(items) {
			return Page[T]{}, badRequest("invalid NextToken")
		}
	}
	end := min(start+maxResults, len(items))
	page := Page[T]{Items: items[start:end]}
	if end < len(items) {
		page.NextToken = base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(end)))
	}
	if page.Items == nil {
		page.Items = []T{}
	}
	return page, nil
}

// pageNewestFirst reads one page of the records of bucket stored under
// prefix, newest first (keys are zero-padded sequence numbers, so descending
// key order is newest first). Only the records of the page are decoded.
//
// The token is the key of the last record returned; tokens issued before
// this format (offsets) are still accepted.
func pageNewestFirst[T any](r kv.Reader, bucket, prefix, nextToken string, maxResults int, keep func(*T) bool) (Page[T], error) {
	if maxResults <= 0 || maxResults > maxPageSize {
		maxResults = maxPageSize
	}
	before := ""
	skip := 0
	if nextToken != "" {
		raw, err := base64.RawURLEncoding.DecodeString(nextToken)
		if err != nil {
			return Page[T]{}, badRequest("invalid NextToken")
		}
		if n, err := strconv.Atoi(string(raw)); err == nil && n >= 0 {
			skip = n
		} else {
			before = string(raw)
		}
	}
	items := make([]T, 0, maxResults)
	page := Page[T]{Items: items}
	lastKey := ""
	err := r.ScanReverse(bucket, prefix, func(en kv.Entry, _ func(string)) error {
		if before != "" && en.Key >= before {
			return nil
		}
		if skip > 0 {
			skip--
			return nil
		}
		var v T
		if err := json.Unmarshal(en.Value, &v); err != nil {
			return fmt.Errorf("decoding %s/%s: %w", bucket, en.Key, err)
		}
		if keep != nil && !keep(&v) {
			return nil
		}
		if len(page.Items) == maxResults {
			page.NextToken = base64.RawURLEncoding.EncodeToString([]byte(lastKey))
			return kv.ErrStopScan
		}
		page.Items = append(page.Items, v)
		lastKey = en.Key
		return nil
	})
	if errors.Is(err, kv.ErrStopScan) {
		err = nil
	}
	if err != nil {
		return Page[T]{}, err
	}
	return page, nil
}

// ARN helpers.

// ApplicationArn returns the ARN of an application.
func (e *Engine) ApplicationArn(appID string) string {
	return fmt.Sprintf("arn:aws:appconfig:%s:%s:application/%s", e.opts.Region, e.opts.AccountID, appID)
}

// EnvironmentArn returns the ARN of an environment.
func (e *Engine) EnvironmentArn(appID, envID string) string {
	return e.ApplicationArn(appID) + "/environment/" + envID
}

// ProfileArn returns the ARN of a configuration profile.
func (e *Engine) ProfileArn(appID, profileID string) string {
	return e.ApplicationArn(appID) + "/configurationprofile/" + profileID
}

// StrategyArn returns the ARN of a deployment strategy.
func (e *Engine) StrategyArn(id string) string {
	return fmt.Sprintf("arn:aws:appconfig:%s:%s:deploymentstrategy/%s", e.opts.Region, e.opts.AccountID, id)
}

// DeploymentArn returns the ARN of a deployment.
func (e *Engine) DeploymentArn(appID, envID string, number int) string {
	return e.EnvironmentArn(appID, envID) + "/deployment/" + strconv.Itoa(number)
}

func validateName(name string) error {
	if strings.TrimSpace(name) == "" || len(name) > 128 {
		return badRequest("Name must be between 1 and 128 characters")
	}
	return nil
}

func validateDescription(d string) error {
	if len(d) > 1024 {
		return badRequest("Description must be at most 1024 characters")
	}
	return nil
}
