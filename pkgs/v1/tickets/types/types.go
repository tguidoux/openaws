package types

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"sync/atomic"
	"time"
)

// Wire protocol constants (AWS JSON 1.1).
const (
	// JSONContentType is the AWS JSON 1.1 content type.
	JSONContentType = "application/x-amz-json-1.1"
	// TargetPrefix prefixes every X-Amz-Target header value.
	TargetPrefix = "OpenTickets."
	// ServiceName is the ARN service namespace and SigV4 signing name.
	ServiceName = "tickets"
)

// Timestamp is a time.Time serialized as fractional epoch seconds, the AWS
// JSON 1.1 encoding for timestamp members.
type Timestamp struct {
	time.Time
}

// NewTimestamp wraps t. Returns nil for the zero time so optional
// timestamps are omitted from JSON.
func NewTimestamp(t time.Time) *Timestamp {
	if t.IsZero() {
		return nil
	}
	return &Timestamp{Time: t.UTC()}
}

// MarshalJSON implements json.Marshaler.
func (t Timestamp) MarshalJSON() ([]byte, error) {
	secs := float64(t.UnixMilli()) / 1000
	return []byte(strconv.FormatFloat(secs, 'f', 3, 64)), nil
}

// UnmarshalJSON accepts epoch seconds (number) or RFC 3339 strings.
func (t *Timestamp) UnmarshalJSON(data []byte) error {
	var f float64
	if err := json.Unmarshal(data, &f); err == nil {
		sec, frac := math.Modf(f)
		t.Time = time.Unix(int64(sec), int64(math.Round(frac*1e3))*int64(time.Millisecond)).UTC()
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return fmt.Errorf("invalid timestamp %s", string(data))
	}
	parsed, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return fmt.Errorf("invalid timestamp %q: %w", s, err)
	}
	t.Time = parsed.UTC()
	return nil
}

// TimeOf returns the wrapped time, or the zero time for nil.
func TimeOf(t *Timestamp) time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.Time
}

// nowFunc is the injectable clock used by the domain engine.
var nowFunc atomic.Pointer[func() time.Time]

// Now returns the current UTC time (millisecond precision, matching the wire
// encoding) from the injectable clock.
func Now() time.Time {
	if f := nowFunc.Load(); f != nil {
		return (*f)().UTC().Truncate(time.Millisecond)
	}
	return time.Now().UTC().Truncate(time.Millisecond)
}

// SetNowFunc overrides the clock (tests only). Pass nil to restore.
func SetNowFunc(f func() time.Time) {
	if f == nil {
		nowFunc.Store(nil)
		return
	}
	nowFunc.Store(&f)
}

// Pagination defaults shared by every List action.
const (
	DefaultMaxResults = 50
	MaxMaxResults     = 250
)

// EncodeNextToken encodes an opaque pagination offset.
func EncodeNextToken(offset int) string {
	return base64.RawURLEncoding.EncodeToString([]byte("o:" + strconv.Itoa(offset)))
}

// DecodeNextToken decodes a token from EncodeNextToken; empty means 0.
func DecodeNextToken(token string) (int, error) {
	if token == "" {
		return 0, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) < 3 || string(raw[:2]) != "o:" {
		return 0, NewValidationError("The NextToken value is not valid")
	}
	n, err := strconv.Atoi(string(raw[2:]))
	if err != nil || n < 0 {
		return 0, NewValidationError("The NextToken value is not valid")
	}
	return n, nil
}

// EncodeKeyToken encodes a pagination cursor that names the last key
// returned. Lists whose records are stored in their listing order use it to
// read one page instead of every record.
func EncodeKeyToken(key string) string {
	return base64.RawURLEncoding.EncodeToString([]byte("k:" + key))
}

// DecodeKeyToken decodes a token from EncodeKeyToken. ok is false for any
// other token (including the offset tokens of EncodeNextToken).
func DecodeKeyToken(token string) (key string, ok bool) {
	if token == "" {
		return "", true
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) < 3 || string(raw[:2]) != "k:" {
		return "", false
	}
	return string(raw[2:]), true
}

// PageLimit returns the number of items a page holds for maxResults.
func PageLimit(maxResults int) (int, error) {
	if maxResults < 0 || maxResults > MaxMaxResults {
		return 0, NewValidationError("1 validation error detected: Value '%d' at 'maxResults' failed to satisfy constraint: Member must have value between 1 and %d", maxResults, MaxMaxResults)
	}
	if maxResults == 0 {
		maxResults = DefaultMaxResults
	}
	return maxResults, nil
}

// Paginate slices items according to nextToken/maxResults and returns the
// page plus the token for the following page ("" when exhausted).
func Paginate[T any](items []T, nextToken string, maxResults int) ([]T, string, error) {
	offset, err := DecodeNextToken(nextToken)
	if err != nil {
		return nil, "", err
	}
	if maxResults < 0 || maxResults > MaxMaxResults {
		return nil, "", NewValidationError("1 validation error detected: Value '%d' at 'maxResults' failed to satisfy constraint: Member must have value between 1 and %d", maxResults, MaxMaxResults)
	}
	if maxResults == 0 {
		maxResults = DefaultMaxResults
	}
	if offset > len(items) {
		return nil, "", NewValidationError("The NextToken value is not valid")
	}
	end := min(offset+maxResults, len(items))
	next := ""
	if end < len(items) {
		next = EncodeNextToken(end)
	}
	return items[offset:end], next, nil
}

type callerKey struct{}

// Caller identifies who performs a request. AccessKeyID is set from the
// SigV4 credential by the auth middleware; MemberID is set by the web UI
// (acting member) and takes precedence over the access key lookup.
type Caller struct {
	AccessKeyID string
	Name        string
	MemberID    string
}

// WithCaller attaches the caller to ctx.
func WithCaller(ctx context.Context, c Caller) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

// CallerFrom returns the caller attached to ctx, if any.
func CallerFrom(ctx context.Context) (Caller, bool) {
	c, ok := ctx.Value(callerKey{}).(Caller)
	return c, ok
}

// Tag is an AWS resource tag.
type Tag struct {
	Key   string `json:"Key"`
	Value string `json:"Value"`
}
