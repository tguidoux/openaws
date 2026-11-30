package main

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/s3"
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
		require.Len(t, target.Resources, 1, tc.target)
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
}
