package main

import (
	"net/http"
	"strings"

	"github.com/tguidoux/openaws/apps/go/s3/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/s3"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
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
