package s3

import (
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"time"
)

// Conditions are the read preconditions of GetObject / HeadObject /
// CopyObject (If-Match, If-None-Match, If-Modified-Since,
// If-Unmodified-Since).
type Conditions struct {
	IfMatch           string
	IfNoneMatch       string
	IfModifiedSince   *time.Time
	IfUnmodifiedSince *time.Time
}

// Check evaluates the preconditions against obj following RFC 7232 as S3
// implements it: a failed If-Match / If-Unmodified-Since is
// PreconditionFailed (412); a matched If-None-Match or an unmet
// If-Modified-Since is NotModified (304).
func (c Conditions) Check(obj *Object) error {
	lastModified := obj.LastModified.Truncate(time.Second)
	if c.IfMatch != "" {
		if !ETagMatches(c.IfMatch, obj.ETag) {
			return errPrecondition()
		}
	} else if c.IfUnmodifiedSince != nil && lastModified.After(*c.IfUnmodifiedSince) {
		return errPrecondition()
	}
	if c.IfNoneMatch != "" {
		if ETagMatches(c.IfNoneMatch, obj.ETag) {
			return newErr(CodeNotModified, http.StatusNotModified, "Not Modified")
		}
	} else if c.IfModifiedSince != nil && !lastModified.After(*c.IfModifiedSince) {
		return newErr(CodeNotModified, http.StatusNotModified, "Not Modified")
	}
	return nil
}

func errPrecondition() *Error {
	return newErr(CodePreconditionFailed, http.StatusPreconditionFailed, "At least one of the pre-conditions you specified did not hold")
}

func decodeBase64MD5(v string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(v)
	if err != nil || len(raw) != 16 {
		return "", errInvalidArgument("invalid Content-MD5")
	}
	return hex.EncodeToString(raw), nil
}
