// Package ecr is the OpenECR domain engine: repositories, images, tags,
// manifests, repository and registry policies, lifecycle policies, image
// scanning state, pull-through cache rules and registry settings, persisted
// in the shared kv store (pkgs/v1/common/kv). Image blobs (layers, configs)
// live in a pluggable blob store (pkgs/v1/ecr/blob). Wire-protocol concerns
// (AWS JSON 1.1, OCI Distribution) live in apps/go/ecr/server.
package ecr

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/ecr/blob"
)

// kv buckets.
const (
	bucketRepositories = "ecr.repositories"
	bucketImages       = "ecr.images"     // key: <repo>/<digest>
	bucketTags         = "ecr.tags"       // key: <repo>/<tag> -> digest
	bucketUploads      = "ecr.uploads"    // key: <uploadID>
	bucketPolicies     = "ecr.policies"    // key: <repo> (repository policy)
	bucketLifecycle    = "ecr.lifecycle"   // key: <repo>
	bucketPreviews     = "ecr.previews"    // key: <repo>/<id>
	bucketScans        = "ecr.scans"      // key: <repo>/<digest>
	bucketResTags      = "ecr.resourcetags" // key: <arn>
	bucketRegistry     = "ecr.registry"   // singleton keys
	bucketPullThrough  = "ecr.pullthrough" // key: <ecrRepoPrefix>
)

// Options configures an Engine.
type Options struct {
	// Region and AccountID are used in resource ARNs.
	Region    string
	AccountID string
	// Secret signs the ECR authorization tokens (GetAuthorizationToken).
	Secret []byte
	// AuthTokenTTLHours is how long an authorization token is valid
	// (default 12, like AWS).
	AuthTokenTTLHours int
	// NodeAddress is the external host:port of the registry endpoint; it
	// builds repositoryUri and proxyEndpoint.
	NodeAddress string
	// Blobs stores image layers and configs. Required.
	Blobs blob.Store
	// MaxUploadSizeBytes bounds a single blob upload (0 = unlimited).
	MaxUploadSizeBytes int64
	// Now overrides the clock (tests).
	Now func() time.Time
}

// Engine implements the OpenECR domain operations. It is safe for
// concurrent use.
type Engine struct {
	store kv.Store
	opts  Options
	blobs blob.Store
	// uploadMu serialises upload session state transitions.
	uploadMu sync.Mutex
}

// New creates an engine on store with the given blob store.
func New(store kv.Store, opts Options) (*Engine, error) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.AuthTokenTTLHours <= 0 {
		opts.AuthTokenTTLHours = 12
	}
	if opts.Blobs == nil {
		return nil, fmt.Errorf("ecr: a blob store is required")
	}
	return &Engine{store: store, blobs: opts.Blobs, opts: opts}, nil
}

// Store returns the underlying kv store.
func (e *Engine) Store() kv.Store { return e.store }

// Blobs returns the blob store.
func (e *Engine) Blobs() blob.Store { return e.blobs }

// Region returns the configured region.
func (e *Engine) Region() string { return e.opts.Region }

// AccountID returns the configured account ID.
func (e *Engine) AccountID() string { return e.opts.AccountID }

// NodeAddress returns the external registry address.
func (e *Engine) NodeAddress() string { return e.opts.NodeAddress }

func (e *Engine) now() time.Time { return e.opts.Now().UTC() }

// RepositoryArn returns the ARN of a repository.
func (e *Engine) RepositoryArn(name string) string {
	return fmt.Sprintf("arn:aws:ecr:%s:%s:repository/%s", e.opts.Region, e.opts.AccountID, name)
}

// RegistryArn returns the ARN of the registry.
func (e *Engine) RegistryArn() string {
	return fmt.Sprintf("arn:aws:ecr:%s:%s:registry", e.opts.Region, e.opts.AccountID)
}

// RepositoryURI returns the push/pull URI of a repository
// (<nodeAddress>/<name>, like <account>.dkr.ecr.<region>.amazonaws.com/<name>).
func (e *Engine) RepositoryURI(name string) string {
	return e.opts.NodeAddress + "/" + name
}

// key helpers.

func repoKey(name string) string { return name }

func imageKey(repo, digest string) string { return repo + "/" + digest }

func tagKey(repo, tag string) string { return repo + "/" + tag }

func scanKey(repo, digest string) string { return repo + "/" + digest }

// validateRepositoryName checks the ECR repository name rules: lowercase
// letters, digits, hyphens, underscores, periods and forward slashes (2 to
// 256 characters, no consecutive slashes, no leading/trailing slash).
func validateRepositoryName(name string) error {
	if len(name) < 2 || len(name) > 256 {
		return badRequest("The repository name must be between 2 and 256 characters long")
	}
	if strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") || strings.Contains(name, "//") {
		return badRequest("The repository name cannot begin, end, or contain consecutive slashes")
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '/' || c == '.') {
			return badRequest("The repository name can only contain lowercase letters, numbers, hyphens, underscores, periods and slashes")
		}
	}
	// Each path segment must be 2-256 characters and start with a letter
	// or number (the ECR rules).
	for _, segment := range strings.Split(name, "/") {
		if segment == "" || len(segment) > 256 {
			return badRequest("The repository name must be between 2 and 256 characters long")
		}
		c := segment[0]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return badRequest("The repository name must start with a letter or number")
		}
	}
	return nil
}
