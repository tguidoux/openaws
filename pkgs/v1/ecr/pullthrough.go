package ecr

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/ecr/blob"
)

// UpstreamCredentials are the credentials used to fetch from an upstream
// registry (Docker Hub, GHCR, Quay, ...): a Docker-style
// Basic auth (username/password) or a bearer token.
type UpstreamCredentials struct {
	Username string
	Password string
	Token    string
}

// UpstreamRegistry is a remote OCI registry the pull-through cache fetches
// from.
type UpstreamRegistry interface {
	// GetManifest fetches a manifest by tag or digest.
	GetManifest(ctx context.Context, repository, reference string) (mediaType string, body []byte, err error)
	// GetBlob fetches a blob by digest.
	GetBlob(ctx context.Context, repository, digest string) (io.ReadCloser, error)
	// HasBlob reports whether the upstream has a blob (HEAD).
	HasBlob(ctx context.Context, repository, digest string) (bool, error)
}

// HTTPUpstream is an UpstreamRegistry over the OCI Distribution API of a
// remote registry.
type HTTPUpstream struct {
	BaseURL string // e.g. "https://registry-1.docker.io"
	// Credentials authenticate against the upstream (anonymous when nil).
	Credentials *UpstreamCredentials
	// Token fetches a bearer token for the upstream (Docker Hub style);
	// nil when the upstream uses basic auth or is anonymous.
	TokenURL string
	// Realm is the WWW-Authenticate realm of the upstream.
	Realm string
	// Client is the HTTP client (default http.DefaultClient).
	Client *http.Client

	token     string
	tokenExp  time.Time
}

// NewHTTPUpstream creates an upstream registry client.
func NewHTTPUpstream(baseURL string, creds *UpstreamCredentials) *HTTPUpstream {
	return &HTTPUpstream{BaseURL: strings.TrimSuffix(baseURL, "/"), Credentials: creds, Client: http.DefaultClient}
}

// authHeader returns the Authorization header for the upstream.
func (u *HTTPUpstream) authHeader(ctx context.Context) (string, error) {
	if u.Credentials == nil {
		return "", nil
	}
	if u.Credentials.Token != "" {
		return "Bearer " + u.Credentials.Token, nil
	}
	if u.Credentials.Username != "" {
		return "Basic " + basicAuth(u.Credentials.Username, u.Credentials.Password), nil
	}
	return "", nil
}

func basicAuth(username, password string) string {
	return base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
}

// GetManifest fetches a manifest by tag or digest.
func (u *HTTPUpstream) GetManifest(ctx context.Context, repository, reference string) (string, []byte, error) {
	url := fmt.Sprintf("%s/v2/%s/manifests/%s", u.BaseURL, repository, reference)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Accept", strings.Join([]string{
		MediaTypeDockerSchema2Manifest, MediaTypeDockerList, MediaTypeOCIManifest, MediaTypeOCIIndex,
	}, ", "))
	if auth, err := u.authHeader(ctx); err == nil && auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := u.Client.Do(req)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", nil, notFound(CodeManifestNotFound, "The manifest %s does not exist in the upstream repository %s", reference, repository)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return "", nil, deniedUpstream(resp)
	}
	if resp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("upstream returned %d for %s", resp.StatusCode, url)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxManifestSize))
	if err != nil {
		return "", nil, err
	}
	return resp.Header.Get("Content-Type"), body, nil
}

// deniedUpstream converts an upstream 401 into a domain error.
func deniedUpstream(resp *http.Response) error {
	return &Error{Code: CodeDenied, Message: "The upstream registry denied the request: " + resp.Status}
}

// maxManifestSize bounds a manifest fetch (manifests are small; 4 MiB is
// generous).
const maxManifestSize = 4 << 20

// GetBlob fetches a blob by digest.
func (u *HTTPUpstream) GetBlob(ctx context.Context, repository, digest string) (io.ReadCloser, error) {
	url := fmt.Sprintf("%s/v2/%s/blobs/%s", u.BaseURL, repository, digest)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if auth, err := u.authHeader(ctx); err == nil && auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := u.Client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		resp.Body.Close()
		return nil, notFound(CodeBlobNotFound, "The blob %s does not exist in the upstream repository %s", digest, repository)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("upstream returned %d for %s", resp.StatusCode, url)
	}
	return resp.Body, nil
}

// HasBlob reports whether the upstream has a blob.
func (u *HTTPUpstream) HasBlob(ctx context.Context, repository, digest string) (bool, error) {
	url := fmt.Sprintf("%s/v2/%s/blobs/%s", u.BaseURL, repository, digest)
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
	if err != nil {
		return false, err
	}
	if auth, err := u.authHeader(ctx); err == nil && auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := u.Client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK, nil
}

// ---------------------------------------------------------------------------
// Pull-through cache rules
// ---------------------------------------------------------------------------

// CreatePullThroughCacheRule creates a rule mapping an ECR repository
// prefix to an upstream registry.
func (e *Engine) CreatePullThroughCacheRule(ctx context.Context, prefix, upstreamURL, credentialARN, upstreamRepo string) (*PullThroughRule, error) {
	if err := validateRepositoryName(prefix); err != nil {
		return nil, err
	}
	if upstreamURL == "" {
		return nil, badRequest("The upstream registry URL is required")
	}
	rule := &PullThroughRule{
		ECRRepositoryPrefix: prefix,
		UpstreamRegistryURL: upstreamURL,
		CredentialARN:       credentialARN,
		UpstreamRepository:  upstreamRepo,
		CreatedAt:           e.now(),
		UpdatedAt:           e.now(),
	}
	err := e.store.Update(func(tx kv.Tx) error {
		if _, err := tx.Get(bucketPullThrough, prefix); err == nil {
			return conflict(CodePullThroughExists, "The pull through cache rule with prefix %q already exists", prefix)
		}
		return kv.PutJSON(tx, bucketPullThrough, prefix, rule)
	})
	if err != nil {
		return nil, err
	}
	return rule, nil
}

// DescribePullThroughCacheRules lists the rules (all when prefixes is
// empty).
func (e *Engine) DescribePullThroughCacheRules(ctx context.Context, prefixes []string) ([]PullThroughRule, error) {
	var rules []PullThroughRule
	err := e.store.View(func(r kv.Reader) error {
		var err error
		rules, err = kv.ListJSON[PullThroughRule](r, bucketPullThrough, "")
		return err
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(rules, func(i, j int) bool { return rules[i].ECRRepositoryPrefix < rules[j].ECRRepositoryPrefix })
	if len(prefixes) == 0 {
		return rules, nil
	}
	want := map[string]bool{}
	for _, p := range prefixes {
		want[p] = true
	}
	filtered := rules[:0]
	for _, rule := range rules {
		if want[rule.ECRRepositoryPrefix] {
			filtered = append(filtered, rule)
		}
	}
	return filtered, nil
}

// DeletePullThroughCacheRule removes a rule.
func (e *Engine) DeletePullThroughCacheRule(ctx context.Context, prefix string) error {
	return e.store.Update(func(tx kv.Tx) error {
		if _, err := tx.Get(bucketPullThrough, prefix); err == kv.ErrNotFound {
			return notFound(CodePullThroughNotFound, "The pull through cache rule with prefix %q does not exist", prefix)
		}
		return tx.Delete(bucketPullThrough, prefix)
	})
}

// UpdatePullThroughCacheRule updates the credential ARN of a rule.
func (e *Engine) UpdatePullThroughCacheRule(ctx context.Context, prefix, credentialARN string) (*PullThroughRule, error) {
	var rule *PullThroughRule
	err := e.store.Update(func(tx kv.Tx) error {
		var r PullThroughRule
		if err := kv.GetJSON(tx, bucketPullThrough, prefix, &r); err != nil {
			if err == kv.ErrNotFound {
				return notFound(CodePullThroughNotFound, "The pull through cache rule with prefix %q does not exist", prefix)
			}
			return err
		}
		r.CredentialARN = credentialARN
		r.UpdatedAt = e.now()
		rule = &r
		return kv.PutJSON(tx, bucketPullThrough, prefix, rule)
	})
	return rule, err
}

// ValidatePullThroughCacheRule checks that the upstream registry is
// reachable and the ECR prefix is valid.
func (e *Engine) ValidatePullThroughCacheRule(ctx context.Context, prefix, upstreamURL string) error {
	if err := validateRepositoryName(prefix); err != nil {
		return err
	}
	if upstreamURL == "" {
		return badRequest("The upstream registry URL is required")
	}
	// The upstream must expose the OCI Distribution API.
	upstream := NewHTTPUpstream(upstreamURL, nil)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, upstream.BaseURL+"/v2/", nil)
	if err != nil {
		return err
	}
	resp, err := upstream.Client.Do(req)
	if err != nil {
		return badRequest("The upstream registry %s is not reachable: %v", upstreamURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusUnauthorized {
		return badRequest("The upstream registry %s does not expose the OCI Distribution API (status %d)", upstreamURL, resp.StatusCode)
	}
	return nil
}

// PullThroughRuleFor returns the rule matching a repository path (the
// longest prefix wins), or nil.
func (e *Engine) PullThroughRuleFor(ctx context.Context, repo string) (*PullThroughRule, error) {
	var rules []PullThroughRule
	err := e.store.View(func(r kv.Reader) error {
		var err error
		rules, err = kv.ListJSON[PullThroughRule](r, bucketPullThrough, "")
		return err
	})
	if err != nil {
		return nil, err
	}
	var best *PullThroughRule
	for i := range rules {
		rule := &rules[i]
		if repo == rule.ECRRepositoryPrefix || strings.HasPrefix(repo, rule.ECRRepositoryPrefix+"/") {
			if best == nil || len(rule.ECRRepositoryPrefix) > len(best.ECRRepositoryPrefix) {
				best = rule
			}
		}
	}
	return best, nil
}

// PullThroughUpstream returns the upstream repository of a pull-through
// request: the rule's prefix is stripped from the ECR repository name.
func (r *PullThroughRule) ResolveUpstreamRepository(ecrRepo string) string {
	upstream := strings.TrimPrefix(ecrRepo, r.ECRRepositoryPrefix)
	upstream = strings.TrimPrefix(upstream, "/")
	if r.UpstreamRepository != "" {
		// Rules with an upstream repository alias (ecr-public) map the
		// remainder to <alias>/<remainder>.
		if upstream == "" {
			return r.UpstreamRepository
		}
		return r.UpstreamRepository + "/" + upstream
	}
	return upstream
}

// PullThroughResult is the outcome of a pull-through fetch.
type PullThroughResult struct {
	Repository string // the lazily created ECR repository
	MediaType  string
	Manifest   []byte
	Digest     string
}

// PullThrough fetches a manifest (and its missing blobs) from the upstream
// registry of the matching rule, lazily creating the ECR repository.
func (e *Engine) PullThrough(ctx context.Context, upstream UpstreamRegistry, ecrRepo string) (*PullThroughResult, error) {
	rule, err := e.PullThroughRuleFor(ctx, ecrRepo)
	if err != nil {
		return nil, err
	}
	if rule == nil {
		return nil, notFound(CodeRepositoryNotFound, "The repository with name %q does not exist in the registry", ecrRepo)
	}
	upstreamRepo := rule.ResolveUpstreamRepository(ecrRepo)
	if upstreamRepo == "" {
		return nil, notFound(CodeRepositoryNotFound, "The repository with name %q does not exist in the registry", ecrRepo)
	}
	// Lazily create the repository.
	if _, err := e.GetRepository(ctx, ecrRepo); err != nil {
		if !IsNotFound(err) {
			return nil, err
		}
		if _, err := e.CreateRepository(ctx, CreateRepositoryInput{RepositoryName: ecrRepo}); err != nil {
			return nil, err
		}
	}
	// The reference is the last path component (a tag or a digest).
	_, reference, _ := lastReference(ecrRepo)
	if reference == "" {
		return nil, notFound(CodeManifestNotFound, "A tag or digest is required")
	}
	mediaType, body, err := upstream.GetManifest(ctx, upstreamRepo, reference)
	if err != nil {
		return nil, err
	}
	digest := blob.Digest(body)
	// Fetch the missing blobs referenced by the manifest.
	if err := e.fetchUpstreamBlobs(ctx, upstream, upstreamRepo, body); err != nil {
		return nil, err
	}
	// Store the manifest.
	if _, err := e.PutImage(ctx, PutImageInput{
		RepositoryName: ecrRepo, ImageManifest: string(body), ImageDigest: digest,
		MediaType: mediaType, PullThrough: rule.ECRRepositoryPrefix,
	}); err != nil {
		return nil, err
	}
	return &PullThroughResult{Repository: ecrRepo, MediaType: mediaType, Manifest: body, Digest: digest}, nil
}

// lastReference splits an ECR repository path into the repository and the
// reference (tag or digest) when the path carries one (pull-through
// requests address <prefix>/<upstream-repo>:<tag> or @<digest>).
func lastReference(ecrRepo string) (string, string, bool) {
	if i := strings.Index(ecrRepo, "@"); i >= 0 {
		return ecrRepo[:i], ecrRepo[i+1:], true
	}
	return ecrRepo, "", false
}

// fetchUpstreamBlobs downloads the blobs referenced by a manifest that are
// missing locally.
func (e *Engine) fetchUpstreamBlobs(ctx context.Context, upstream UpstreamRegistry, upstreamRepo string, manifestBody []byte) error {
	var m manifest
	if err := json.Unmarshal(manifestBody, &m); err != nil {
		return err
	}
	fetch := func(digest string) error {
		if err := validateDigest(digest); err != nil {
			return err
		}
		if ok, err := e.blobs.Has(digest); err != nil {
			return err
		} else if ok {
			return nil
		}
		rc, err := upstream.GetBlob(ctx, upstreamRepo, digest)
		if err != nil {
			return err
		}
		defer rc.Close()
		_, _, err = e.blobs.Put(digest, rc)
		return err
	}
	if m.Config.Digest != "" {
		if err := fetch(m.Config.Digest); err != nil {
			return err
		}
	}
	for _, layer := range m.Layers {
		if err := fetch(layer.Digest); err != nil {
			return err
		}
	}
	// Manifest lists/indexes: fetch the child manifests' blobs too.
	for _, child := range m.Manifests {
		if !isManifestMediaType(child.MediaType) {
			continue
		}
		mediaType, body, err := upstream.GetManifest(ctx, upstreamRepo, child.Digest)
		if err != nil {
			return err
		}
		_ = mediaType
		if err := e.fetchUpstreamBlobs(ctx, upstream, upstreamRepo, body); err != nil {
			return err
		}
	}
	return nil
}
