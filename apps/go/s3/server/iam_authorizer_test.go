package main

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/s3"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

func TestS3ResourceMapper(t *testing.T) {
	engine := s3.New(memory.New(), s3.Options{Region: "us-east-1", AccountID: "123456789012"})
	_, err := engine.CreateBucket(context.Background(), "photos", "")
	require.NoError(t, err)
	policy := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::photos/*"}]}`
	require.NoError(t, engine.PutBucketPolicy(context.Background(), "photos", policy))
	mapper := resourceMapper(engine, []string{"s3.localhost"})

	for _, tc := range []struct {
		method, target, action, resource string
		copySource                       string
	}{
		{"GET", "/", "ListAllMyBuckets", "", ""},
		{"GET", "/photos?list-type=2&prefix=2024/", "ListBucket", "arn:aws:s3:::photos", ""},
		{"HEAD", "/photos", "ListBucket", "arn:aws:s3:::photos", ""},
		{"GET", "/photos?versions", "ListBucketVersions", "arn:aws:s3:::photos", ""},
		{"GET", "/photos/a/b.jpg", "GetObject", "arn:aws:s3:::photos/a/b.jpg", ""},
		{"GET", "/photos/a.jpg?versionId=v1", "GetObjectVersion", "arn:aws:s3:::photos/a.jpg", ""},
		{"HEAD", "/photos/a.jpg", "GetObject", "arn:aws:s3:::photos/a.jpg", ""},
		{"PUT", "/photos/a.jpg", "PutObject", "arn:aws:s3:::photos/a.jpg", ""},
		{"PUT", "/photos/a.jpg?uploadId=1&partNumber=1", "PutObject", "arn:aws:s3:::photos/a.jpg", ""},
		{"DELETE", "/photos/a.jpg", "DeleteObject", "arn:aws:s3:::photos/a.jpg", ""},
		{"POST", "/photos?delete", "DeleteObject", "arn:aws:s3:::photos/*", ""},
		{"PUT", "/photos?policy", "PutBucketPolicy", "arn:aws:s3:::photos", ""},
		{"PUT", "/photos/copy.jpg", "PutObject", "arn:aws:s3:::photos/copy.jpg", "/photos/a.jpg"},
		{"GET", "http://photos.s3.localhost/x.jpg", "GetObject", "arn:aws:s3:::photos/x.jpg", ""},
	} {
		r := httptest.NewRequest(tc.method, tc.target, nil)
		if tc.copySource != "" {
			r.Header.Set("x-amz-copy-source", tc.copySource)
		}
		target, err := mapper(r, nil)
		require.NoError(t, err, tc.target)
		require.NotNil(t, target, tc.target)
		assert.Equal(t, tc.action, target.Action, tc.method+" "+tc.target)
		if tc.resource == "" {
			assert.Empty(t, target.Resources)
			continue
		}
		if tc.copySource != "" {
			require.Len(t, target.Resources, 2, tc.target)
			assert.Equal(t, iamauth.Resource{ARN: "arn:aws:s3:::photos/a.jpg", Policy: policy, Action: "GetObject"}, target.Resources[1])
		} else {
			require.Len(t, target.Resources, 1, tc.target)
		}
		assert.Equal(t, tc.resource, target.Resources[0].ARN, tc.target)
		assert.Equal(t, policy, target.Resources[0].Policy, tc.target)
		if tc.copySource != "" {
			assert.Equal(t, []string{"photos/a.jpg"}, target.Context.Get("s3:x-amz-copy-source"))
		}
	}

	r := httptest.NewRequest("GET", "/photos?list-type=2&prefix=2024/", nil)
	target, _ := mapper(r, nil)
	assert.Equal(t, []string{"2024/"}, target.Context.Get("s3:prefix"))

	target, err = mapper(httptest.NewRequest("OPTIONS", "/photos/a", nil), nil)
	require.NoError(t, err)
	assert.Nil(t, target)

	// S3 Control tagging on the account-prefixed host: s3:<Op> on the bucket ARN.
	require.NoError(t, engine.PutBucketTagging(context.Background(), "photos", map[string]string{"env": "dev"}))
	for method, action := range map[string]string{"GET": "ListTagsForResource", "POST": "TagResource", "DELETE": "UntagResource"} {
		r := httptest.NewRequest(method, "http://123456789012.s3.localhost/v20180820/tags/arn%3Aaws%3As3%3A%3A%3Aphotos", nil)
		r.Header.Set("x-amz-account-id", "123456789012")
		target, err := mapper(r, nil)
		require.NoError(t, err)
		require.NotNil(t, target)
		assert.Equal(t, action, target.Action)
		require.Len(t, target.Resources, 1)
		assert.Equal(t, "arn:aws:s3:::photos", target.Resources[0].ARN)
		assert.Equal(t, policy, target.Resources[0].Policy)
		assert.Equal(t, map[string]string{"env": "dev"}, target.Resources[0].Tags)
	}
}

func TestS3CopySourceAuthorization(t *testing.T) {
	ctx := context.Background()
	engine := s3.New(memory.New(), s3.Options{Region: "us-east-1", AccountID: "123456789012"})
	for _, b := range []string{"alice", "secrets", "locked"} {
		_, err := engine.CreateBucket(ctx, b, "")
		require.NoError(t, err)
	}
	require.NoError(t, engine.PutBucketPolicy(ctx, "locked", `{"Version":"2012-10-17","Statement":[{"Effect":"Deny",
		"Principal":"*","Action":"s3:GetObject*","Resource":"arn:aws:s3:::locked/*"}]}`))
	a := &iamauth.Authorizer{Service: "s3", Account: "123456789012", Map: resourceMapper(engine, []string{"s3.localhost"})}

	user := func(stmts string) *iampolicy.Identity {
		return &iampolicy.Identity{Type: "User", ARN: "arn:aws:iam::123456789012:user/alice", Account: "123456789012",
			UserID: "AIDAALICE", UserName: "alice", Policies: []string{`{"Version":"2012-10-17","Statement":[` + stmts + `]}`}}
	}
	putOnly := user(`{"Effect":"Allow","Action":"s3:PutObject","Resource":"arn:aws:s3:::alice/*"}`)
	putAndGet := user(`{"Effect":"Allow","Action":"s3:PutObject","Resource":"arn:aws:s3:::alice/*"},
		{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::*/*"}`)
	putAndGetVersion := user(`{"Effect":"Allow","Action":"s3:PutObject","Resource":"arn:aws:s3:::alice/*"},
		{"Effect":"Allow","Action":["s3:GetObject","s3:GetObjectVersion"],"Resource":"arn:aws:s3:::*/*"}`)
	explicitDeny := user(`{"Effect":"Allow","Action":["s3:PutObject","s3:GetObject"],"Resource":"*"},
		{"Effect":"Deny","Action":"s3:GetObject","Resource":"arn:aws:s3:::secrets/*"}`)
	putOnSecretsOnly := user(`{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::secrets/*"}`)

	for _, tc := range []struct {
		name, target, source string
		id                   *iampolicy.Identity
		denied               string
	}{
		{"copy without GetObject on source", "/alice/loot", "/secrets/db.json", putOnly, "s3:GetObject"},
		{"copy with PutObject and GetObject", "/alice/loot", "/secrets/db.json", putAndGet, ""},
		{"copy without PutObject on destination", "/alice/loot", "/secrets/db.json", putOnSecretsOnly, "s3:PutObject"},
		{"copy with explicit deny on source", "/alice/loot", "secrets/db.json", explicitDeny, "s3:GetObject"},
		{"copy denied by source bucket policy", "/alice/loot", "/locked/a", putAndGet, "s3:GetObject"},
		{"copy of a version needs GetObjectVersion", "/alice/loot", "/secrets/db.json?versionId=v1", putAndGet, "s3:GetObjectVersion"},
		{"copy of a version with GetObjectVersion", "/alice/loot", "/secrets/db.json?versionId=v1", putAndGetVersion, ""},
		{"copy source is URL-decoded", "/alice/loot", "/secrets/a%20b.json", putOnly, "arn:aws:s3:::secrets/a b.json"},
		{"upload part copy without GetObject on source", "/alice/loot?uploadId=u&partNumber=1", "/secrets/db.json", putOnly, "s3:GetObject"},
		{"upload part copy with both", "/alice/loot?uploadId=u&partNumber=1", "/secrets/db.json", putAndGet, ""},
		{"upload part copy of a version", "/alice/loot?uploadId=u&partNumber=1", "/secrets/db.json?versionId=v1", putAndGet, "s3:GetObjectVersion"},
		{"copy from a missing bucket", "/alice/loot", "/nobucket/a", putOnly, "s3:GetObject"},
	} {
		r := httptest.NewRequest("PUT", tc.target, nil)
		r.Header.Set("x-amz-copy-source", tc.source)
		err := a.Authorize(r, nil, tc.id)
		if tc.denied == "" {
			assert.NoError(t, err, tc.name)
			continue
		}
		var ae *middleware.AuthError
		require.True(t, errors.As(err, &ae), tc.name)
		assert.Equal(t, "AccessDenied", ae.Code, tc.name)
		assert.Contains(t, ae.Message, tc.denied, tc.name)
	}
}
