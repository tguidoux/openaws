package main

import (
	"net/http"
	"strings"

	"github.com/tguidoux/openaws/apps/go/s3/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/s3"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

// iamActions maps S3 operations to the IAM actions AWS authorizes them as
// when they differ from the operation name.
var iamActions = map[string]string{
	"HeadBucket":              "ListBucket",
	"ListObjects":             "ListBucket",
	"ListObjectsV2":           "ListBucket",
	"ListObjectVersions":      "ListBucketVersions",
	"ListBuckets":             "ListAllMyBuckets",
	"ListMultipartUploads":    "ListBucketMultipartUploads",
	"HeadObject":              "GetObject",
	"CopyObject":              "PutObject",
	"CreateMultipartUpload":   "PutObject",
	"UploadPart":              "PutObject",
	"UploadPartCopy":          "PutObject",
	"CompleteMultipartUpload": "PutObject",
	"AbortMultipartUpload":    "AbortMultipartUpload",
	"ListParts":               "ListMultipartUploadParts",
	"DeleteObjects":           "DeleteObject",
	"GetBucketCors":           "GetBucketCORS",
	"PutBucketCors":           "PutBucketCORS",
	"DeleteBucketCors":        "PutBucketCORS",
	"DeleteBucketTagging":     "PutBucketTagging",
	"GetBucketVersioning":     "GetBucketVersioning",
	"GetObjectAttributes":     "GetObjectAttributes",
}

// versionedActions are authorized as <Action>Version when a versionId is
// given (s3:GetObjectVersion, s3:DeleteObjectVersion, ...).
var versionedActions = map[string]bool{
	"GetObject": true, "DeleteObject": true, "GetObjectTagging": true,
	"PutObjectTagging": true, "DeleteObjectTagging": true, "GetObjectAcl": true, "GetObjectAttributes": true,
}

// resourceMapper describes OpenS3 requests for OpenIAM. Requests are
// authorized as "s3:<Action>" (AWS IAM action names: ListBucket,
// GetObject, PutObject, ...) on the bucket ARN (arn:aws:s3:::<bucket>) for
// bucket operations or the object ARN (arn:aws:s3:::<bucket>/<key>) for
// object operations. The bucket policy is the resource-based policy and the
// s3:prefix, s3:delimiter, s3:max-keys and s3:x-amz-copy-source condition
// keys are set. CopyObject and UploadPartCopy also authorize s3:GetObject
// (s3:GetObjectVersion with a versionId) on the x-amz-copy-source object,
// with the source bucket policy.
func resourceMapper(engine *s3.Engine, baseDomains []string) iamauth.Mapper {
	return func(r *http.Request, _ []byte) (*iamauth.Target, error) {
		op := handlers.Operation(r, baseDomains)
		if op == "" || op == "PreflightCORS" || op == "BucketSubresource" || op == "ObjectSubresource" {
			return nil, nil
		}
		action := op
		if a, ok := iamActions[op]; ok {
			action = a
		}
		q := r.URL.Query()
		if q.Get("versionId") != "" && versionedActions[action] {
			action += "Version"
		}
		t := &iamauth.Target{Action: action, Context: iampolicy.Context{}}
		bucket, key := handlers.Target(r, baseDomains)
		if bucket == "" {
			return t, nil
		}
		res := iamauth.Resource{ARN: s3.BucketArn(bucket)}
		if key != "" && op != "DeleteObjects" {
			res.ARN = s3.ObjectArn(bucket, key)
		}
		if op == "DeleteObjects" {
			res.ARN = s3.ObjectArn(bucket, "*")
		}
		if b, err := engine.GetBucket(r.Context(), bucket); err == nil {
			res.Policy = b.Policy
			if key == "" {
				res.Tags = b.Tags
			}
		}
		t.Resources = []iamauth.Resource{res}
		if op == "CopyObject" || op == "UploadPartCopy" {
			if src, ok := copySourceResource(r, engine); ok {
				t.Resources = append(t.Resources, src)
			}
		}
		for param, condKey := range map[string]string{"prefix": "s3:prefix", "delimiter": "s3:delimiter", "max-keys": "s3:max-keys", "versionId": "s3:VersionId"} {
			if v := q.Get(param); v != "" || (param == "prefix" && q.Has("prefix")) {
				t.Context.Set(condKey, v)
			}
		}
		if src := r.Header.Get("x-amz-copy-source"); src != "" {
			t.Context.Set("s3:x-amz-copy-source", strings.TrimPrefix(src, "/"))
		}
		if v := r.Header.Get("x-amz-metadata-directive"); v != "" {
			t.Context.Set("s3:x-amz-metadata-directive", v)
		}
		if v := r.Header.Get("x-amz-storage-class"); v != "" {
			t.Context.Set("s3:x-amz-storage-class", v)
		}
		if v := r.Header.Get("x-amz-content-sha256"); v != "" {
			t.Context.Set("s3:x-amz-content-sha256", v)
		}
		if strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256") {
			t.Context.Set("s3:authType", "REST-HEADER")
			t.Context.Set("s3:signatureversion", "AWS4-HMAC-SHA256")
		} else if q.Get("X-Amz-Algorithm") != "" {
			t.Context.Set("s3:authType", "REST-QUERY-STRING")
			t.Context.Set("s3:signatureversion", "AWS4-HMAC-SHA256")
		}
		return t, nil
	}
}

// anonymousDenied are the actions never served to anonymous callers, even
// when a bucket policy grants them to "*": bucket administration (policy,
// ACLs, deletion, ...) and account-level actions.
var anonymousDenied = map[string]bool{
	"CreateBucket": true, "DeleteBucket": true, "ListAllMyBuckets": true, "GetBucketLocation": true,
	"GetBucketPolicy": true, "PutBucketPolicy": true, "DeleteBucketPolicy": true,
	"GetBucketAcl": true, "PutBucketAcl": true, "GetObjectAcl": true, "PutObjectAcl": true, "GetObjectVersionAcl": true,
	"PutBucketVersioning": true, "PutBucketTagging": true, "PutBucketCORS": true,
	"GetBucketOwnershipControls": true, "GetEncryptionConfiguration": true, "GetBucketPublicAccessBlock": true,
	"GetBucketEncryption": true, "GetPublicAccessBlock": true,
	"ListTagsForResource": true, "TagResource": true, "UntagResource": true,
}

// anonymousAuthorizer authorizes unsigned requests (no credentials at all)
// as the anonymous principal, like AWS: only bucket policy statements that
// grant Principal "*" (or {"AWS": "*"}) allow them, an explicit Deny wins,
// identity-based policies never apply and bucket administration is always
// denied (anonymousDenied). Requests the mapper does not describe, S3
// Control requests and requests without a bucket are denied.
//
// GetObject/HeadObject callers that may not s3:ListBucket the bucket get
// 403 AccessDenied instead of 404 NoSuchKey for missing keys
// (handlers.WithHiddenMissingKeys), like AWS.
func anonymousAuthorizer(engine *s3.Engine, region, account string, baseDomains []string) func(r *http.Request) (*http.Request, error) {
	authz := &iamauth.Authorizer{Service: "s3", Account: account}
	mapper := resourceMapper(engine, baseDomains)
	deny := func(r *http.Request, action string) error {
		res := "*"
		if bucket, key := handlers.Target(r, baseDomains); key != "" {
			res = s3.ObjectArn(bucket, key)
		} else if bucket != "" {
			res = s3.BucketArn(bucket)
		}
		return &middleware.AuthError{Code: "AccessDenied", Message: iampolicy.DenyMessage(
			iamauth.AnonymousPrincipal, "s3:"+action, res, iampolicy.DecisionImplicitDeny)}
	}
	return func(r *http.Request) (*http.Request, error) {
		if handlers.IsControlRequest(r) {
			return nil, deny(r, "*")
		}
		t, err := mapper(r, nil)
		if err != nil {
			return nil, err
		}
		if t == nil || t.Action == "" {
			// Not an API call: the handler answers it (unknown operation).
			return r, nil
		}
		if anonymousDenied[t.Action] || len(t.Resources) == 0 {
			return nil, deny(r, t.Action)
		}
		t.Context.Set("aws:RequestedRegion", region)
		if err := authz.CheckAnonymous(r, t.Action, t.Resources, t.Context); err != nil {
			return nil, err
		}
		if t.Action == "GetObject" || t.Action == "GetObjectVersion" {
			bucket, _ := handlers.Target(r, baseDomains)
			list := []iamauth.Resource{{ARN: s3.BucketArn(bucket), Policy: t.Resources[0].Policy}}
			if authz.CheckAnonymous(r, "ListBucket", list, iampolicy.Context{}) != nil {
				r = r.WithContext(handlers.WithHiddenMissingKeys(r.Context()))
			}
		}
		return r, nil
	}
}

// copySourceResource returns the x-amz-copy-source object of a copy, checked
// as s3:GetObject (s3:GetObjectVersion with a versionId) with the source
// bucket policy. An unparsable copy source is rejected by the handler with
// the same parser, so it needs no resource.
func copySourceResource(r *http.Request, engine *s3.Engine) (iamauth.Resource, bool) {
	bucket, key, versionID, err := handlers.ParseCopySource(r.Header.Get("x-amz-copy-source"))
	if err != nil {
		return iamauth.Resource{}, false
	}
	res := iamauth.Resource{ARN: s3.ObjectArn(bucket, key), Action: "GetObject"}
	if versionID != "" {
		res.Action = "GetObjectVersion"
	}
	if b, err := engine.GetBucket(r.Context(), bucket); err == nil {
		res.Policy = b.Policy
	}
	return res, true
}
