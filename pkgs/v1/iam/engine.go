// Package iam holds the domain logic of OpenIAM: users, groups, roles,
// customer managed and AWS managed policies, inline policies, permissions
// boundaries, access keys, tags and STS temporary credentials, stored in the
// shared transactional kv store (pkgs/v1/common/kv). It resolves access keys
// into identities with their effective policies, which the iam-server API and
// every openaws service (through pkgs/v1/server/iamauth) evaluate with
// pkgs/v1/common/iampolicy. Wire-protocol concerns live in apps/go/iam/server.
package iam

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// kv buckets.
const (
	bucketUsers    = "iam_users"
	bucketGroups   = "iam_groups"
	bucketRoles    = "iam_roles"
	bucketPolicies = "iam_policies"
	bucketKeys     = "iam_access_keys"
	bucketSessions = "iam_sessions"

	bucketInstanceProfiles = "iam_instance_profiles"
	// bucketPolicyUse counts, per managed policy ARN, how many entities
	// attach it and how many use it as a permissions boundary, so policy
	// listings do not decode every user, group and role.
	bucketPolicyUse = "iam_policy_use"
)

// policyUse is the value stored in bucketPolicyUse.
type policyUse struct {
	Attached   int `json:"attached"`
	Boundaries int `json:"boundaries"`
}

// Limits (AWS IAM quotas).
const (
	MaxAccessKeysPerUser = 2
	MaxPolicyVersions    = 5
	MaxAttachedPolicies  = 20
	MaxGroupsPerUser     = 10
	MaxTagsPerResource   = 50
	DefaultMaxItems      = 100
)

// Options configures an Engine.
type Options struct {
	// Region is the region recorded on access keys.
	Region string
	// AccountID is the AWS account ID used in ARNs.
	AccountID string
	// Partition is the ARN partition (default "aws").
	Partition string
	// RootCredentials holds the access keys of the account root user (keys
	// created in the UI, with the admin API or by the console onboarding).
	// Nil means there are no root keys.
	RootCredentials credentials.CredentialStore
	// Now overrides the clock (tests).
	Now func() time.Time
	// OIDCRootCAs are the roots trusted when fetching OIDC discovery
	// documents (nil: the system roots). Provider thumbprints are accepted
	// in addition, as on AWS.
	OIDCRootCAs *x509.CertPool
	// WebIdentityRateLimit is the number of AssumeRoleWithWebIdentity calls
	// allowed per minute for one provider and subject (default 60).
	WebIdentityRateLimit int
}

// Engine is the OpenIAM domain engine.
type Engine struct {
	store       kv.Store
	opts        Options
	jwks        jwksCache
	webIdentity rateLimiter
}

// New creates an Engine on store.
func New(store kv.Store, opts Options) *Engine {
	if opts.Partition == "" {
		opts.Partition = "aws"
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.WebIdentityRateLimit <= 0 {
		opts.WebIdentityRateLimit = 60
	}
	return &Engine{
		store: store, opts: opts,
		jwks:        jwksCache{entries: map[string]*jwksEntry{}},
		webIdentity: rateLimiter{limit: opts.WebIdentityRateLimit, window: time.Minute, hits: map[string][]time.Time{}},
	}
}

// AccountID returns the account of the engine.
func (e *Engine) AccountID() string { return e.opts.AccountID }

// Region returns the default region.
func (e *Engine) Region() string { return e.opts.Region }

// Partition returns the ARN partition.
func (e *Engine) Partition() string { return e.opts.Partition }

func (e *Engine) now() time.Time { return e.opts.Now().UTC().Truncate(time.Second) }

// RootARN returns the ARN of the account root user.
func (e *Engine) RootARN() string {
	return fmt.Sprintf("arn:%s:iam::%s:root", e.opts.Partition, e.opts.AccountID)
}

func (e *Engine) arn(resourceType, path, name string) string {
	return fmt.Sprintf("arn:%s:iam::%s:%s%s%s", e.opts.Partition, e.opts.AccountID, resourceType, path, name)
}

// UserARN returns the ARN of a user.
func (e *Engine) UserARN(path, name string) string { return e.arn("user", path, name) }

// GroupARN returns the ARN of a group.
func (e *Engine) GroupARN(path, name string) string { return e.arn("group", path, name) }

// RoleARN returns the ARN of a role.
func (e *Engine) RoleARN(path, name string) string { return e.arn("role", path, name) }

// PolicyARN returns the ARN of a customer managed policy.
func (e *Engine) PolicyARN(path, name string) string { return e.arn("policy", path, name) }

// ---------------------------------------------------------------------------
// Errors
// ---------------------------------------------------------------------------

// Error is an IAM API error with its AWS error code and HTTP status.
type Error struct {
	Code    string
	Message string
	Status  int
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func newError(status int, code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...), Status: status}
}

func errNoSuchEntity(format string, args ...any) *Error {
	return newError(http.StatusNotFound, "NoSuchEntity", format, args...)
}

func errAlreadyExists(format string, args ...any) *Error {
	return newError(http.StatusConflict, "EntityAlreadyExists", format, args...)
}

func errDeleteConflict(format string, args ...any) *Error {
	return newError(http.StatusConflict, "DeleteConflict", format, args...)
}

func errLimitExceeded(format string, args ...any) *Error {
	return newError(http.StatusConflict, "LimitExceeded", format, args...)
}

func errInvalidInput(format string, args ...any) *Error {
	return newError(http.StatusBadRequest, "InvalidInput", format, args...)
}

func errValidation(format string, args ...any) *Error {
	return newError(http.StatusBadRequest, "ValidationError", format, args...)
}

func errMalformedPolicy(msg string) *Error {
	return newError(http.StatusBadRequest, "MalformedPolicyDocument", "%s", msg)
}

// ErrAccessDenied builds an AccessDenied error.
func ErrAccessDenied(format string, args ...any) *Error {
	return newError(http.StatusForbidden, "AccessDenied", format, args...)
}

// AsError converts err into an *Error (ServiceFailure for unknown errors).
func AsError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return newError(http.StatusInternalServerError, "ServiceFailure", "%v", err)
}

// ---------------------------------------------------------------------------
// Validation and identifiers
// ---------------------------------------------------------------------------

var (
	nameRe = regexp.MustCompile(`^[\w+=,.@-]+$`)
	pathRe = regexp.MustCompile(`^/([\x21-\x7E]*/)?$`)
)

func validateName(kind, name string, maxLen int) error {
	if name == "" || len(name) > maxLen || !nameRe.MatchString(name) {
		return errValidation("The specified value for %s is invalid. It must contain only alphanumeric characters and/or the following: +=,.@_- (1-%d characters)", kind, maxLen)
	}
	return nil
}

func normalizePath(path string) (string, error) {
	if path == "" {
		return "/", nil
	}
	if len(path) > 512 || !pathRe.MatchString(path) {
		return "", errValidation("The specified value for path is invalid. It must begin and end with / and contain only printable ASCII characters")
	}
	return path, nil
}

// key is the storage key of a named entity (IAM names are case-insensitive).
func key(name string) string { return strings.ToLower(name) }

const idCharset = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"

// newUniqueID returns an AWS-style unique ID: a 4-letter prefix (AIDA user,
// AGPA group, AROA role, ANPA policy, AKIA access key, ASIA temporary key)
// followed by n random characters.
func newUniqueID(prefix string, n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	for i := range b {
		b[i] = idCharset[int(b[i])%len(idCharset)]
	}
	return prefix + string(b)
}

func newSecret() string {
	b := make([]byte, 30)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return base64.RawStdEncoding.EncodeToString(b)[:40]
}

func randomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return base64.StdEncoding.EncodeToString(b)
}

// HashToken returns the hex SHA-256 of a session token (tokens are stored
// and compared only as hashes).
func HashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

func validatePolicy(doc string, kind iampolicy.Kind) error {
	if _, err := iampolicy.Parse(doc, kind); err != nil {
		return errMalformedPolicy(err.Error())
	}
	return nil
}

// ---------------------------------------------------------------------------
// Tags and pagination
// ---------------------------------------------------------------------------

// Tag is an IAM tag.
type Tag struct {
	Key   string `json:"Key"`
	Value string `json:"Value"`
}

func mergeTags(existing, add []Tag) ([]Tag, error) {
	m := map[string]Tag{}
	order := []string{}
	for _, t := range append(append([]Tag{}, existing...), add...) {
		if t.Key == "" || len(t.Key) > 128 || len(t.Value) > 256 {
			return nil, errInvalidInput("Tag keys must be 1-128 characters and values at most 256 characters")
		}
		if strings.HasPrefix(strings.ToLower(t.Key), "aws:") {
			return nil, errInvalidInput("Tag keys starting with aws: are reserved")
		}
		k := strings.ToLower(t.Key)
		if _, ok := m[k]; !ok {
			order = append(order, k)
		}
		m[k] = t
	}
	if len(order) > MaxTagsPerResource {
		return nil, errLimitExceeded("Cannot exceed quota for TagsPerResource: %d", MaxTagsPerResource)
	}
	out := make([]Tag, 0, len(order))
	for _, k := range order {
		out = append(out, m[k])
	}
	return out, nil
}

func removeTags(existing []Tag, keys []string) []Tag {
	drop := map[string]bool{}
	for _, k := range keys {
		drop[strings.ToLower(k)] = true
	}
	out := []Tag{}
	for _, t := range existing {
		if !drop[strings.ToLower(t.Key)] {
			out = append(out, t)
		}
	}
	return out
}

// Page is a pagination request (Marker / MaxItems).
type Page struct {
	Marker   string
	MaxItems int
}

// paginate returns the window of items selected by p and the next marker
// ("" when the list is complete).
func paginate[T any](items []T, p Page) ([]T, string, error) {
	start := 0
	if p.Marker != "" {
		n, err := strconv.Atoi(p.Marker)
		if err != nil || n < 0 || n > len(items) {
			return nil, "", errInvalidInput("Invalid Marker")
		}
		start = n
	}
	limit := p.MaxItems
	if limit <= 0 {
		limit = DefaultMaxItems
	}
	if limit > 1000 {
		return nil, "", errValidation("MaxItems must be at most 1000")
	}
	end := start + limit
	if end >= len(items) {
		return items[start:], "", nil
	}
	return items[start:end], strconv.Itoa(end), nil
}

// pageLimit validates MaxItems the way paginate does and returns the
// number of entities a page holds.
func pageLimit(p Page) (int, error) {
	limit := p.MaxItems
	if limit <= 0 {
		limit = DefaultMaxItems
	}
	if limit > 1000 {
		return 0, errValidation("MaxItems must be at most 1000")
	}
	return limit, nil
}

// listPage reads one page of the entities of bucket in key order, starting
// after the key named by marker. It decodes only the entities it returns,
// so listing a page does not read the whole bucket. keep filters without
// keeping the entities it rejects.
//
// The marker is the key of the last entity returned. Markers issued before
// this format (plain offsets) are still accepted: that many entities are
// skipped first.
func listPage[T any](r kv.Reader, bucket, marker string, limit int, keep func(*T) bool) ([]T, string, error) {
	skip := 0
	seek := ""
	if marker != "" {
		if n, err := strconv.Atoi(marker); err == nil && n >= 0 {
			skip = n
		} else {
			seek = marker
		}
	}
	out := make([]T, 0, limit)
	lastKey := ""
	full := false
	err := r.Scan(bucket, "", func(en kv.Entry, _ func(string)) error {
		if seek != "" && en.Key <= seek {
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
		if len(out) == limit {
			full = true
			return kv.ErrStopScan
		}
		out = append(out, v)
		lastKey = en.Key
		return nil
	})
	if errors.Is(err, kv.ErrStopScan) {
		err = nil
	}
	if err != nil {
		return nil, "", err
	}
	if full {
		return out, lastKey, nil
	}
	return out, "", nil
}

// normalizedPathPrefix returns the prefix filterPath applies: "" means no
// filter.
func normalizedPathPrefix(prefix string) string {
	if prefix == "" || prefix == "/" {
		return ""
	}
	return prefix
}

func filterPath[T any](items []T, prefix string, path func(T) string) []T {
	if prefix == "" || prefix == "/" {
		return items
	}
	out := []T{}
	for _, it := range items {
		if strings.HasPrefix(path(it), prefix) {
			out = append(out, it)
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func removeFold(list []string, v string) ([]string, bool) {
	out := make([]string, 0, len(list))
	found := false
	for _, s := range list {
		if strings.EqualFold(s, v) {
			found = true
			continue
		}
		out = append(out, s)
	}
	return out, found
}

func containsFold(list []string, v string) bool {
	for _, s := range list {
		if strings.EqualFold(s, v) {
			return true
		}
	}
	return false
}

func getJSON[T any](r kv.Reader, bucket, k string) (*T, error) {
	var v T
	if err := kv.GetJSON(r, bucket, k, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

func isNotFound(err error) bool { return errors.Is(err, kv.ErrNotFound) }

// AWSCode returns the AWS error code (pkgs/v1/server/iamauth).
func (e *Error) AWSCode() string { return e.Code }

// HTTPStatus returns the HTTP status of the error.
func (e *Error) HTTPStatus() int { return e.Status }

// AWSMessage returns the error message without the code.
func (e *Error) AWSMessage() string { return e.Message }
