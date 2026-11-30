package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/ecr"
	"github.com/tguidoux/openaws/pkgs/v1/ecr/blob"
)

func TestECRResourceMapper(t *testing.T) {
	engine, err := ecr.New(memory.New(), ecr.Options{
		Region: "us-east-1", AccountID: "123456789012",
		Secret: []byte("s"), Blobs: blob.NewMemory(),
	})
	require.NoError(t, err)
	_, err = engine.CreateRepository(nil, ecr.CreateRepositoryInput{RepositoryName: "my-app", Tags: map[string]string{"team": "web"}})
	require.NoError(t, err)
	mapper := resourceMapper(engine)
	repoARN := "arn:aws:ecr:us-east-1:123456789012:repository/my-app"

	for _, tc := range []struct {
		method, path, body, action string
		resources                 []string
	}{
		{"POST", "/", `{"repositoryName":"my-app","imageTag":"v1"}`, "PutImage", []string{repoARN}},
		{"POST", "/", `{"repositoryName":"my-app"}`, "DescribeImages", []string{repoARN}},
		{"POST", "/", `{"repositoryNames":["my-app","other"]}`, "DescribeRepositories", []string{repoARN, "arn:aws:ecr:us-east-1:123456789012:repository/other"}},
		{"POST", "/", `{}`, "DescribeRegistry", nil},
		{"POST", "/", `{"resourceArn":"` + repoARN + `","tags":{"env":"prod"}}`, "TagResource", []string{repoARN}},
	} {
		r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		r.Header.Set("X-Amz-Target", "AmazonEC2ContainerRegistry_V20150921."+tc.action)
		target, err := mapper(r, []byte(tc.body))
		require.NoError(t, err, tc.action)
		require.NotNil(t, target, tc.action)
		assert.Equal(t, tc.action, target.Action)
		var got []string
		for _, res := range target.Resources {
			got = append(got, res.ARN)
		}
		assert.Equal(t, tc.resources, got, tc.action)
	}

	// Repository tags are exposed as aws:ResourceTag/*.
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"repositoryName":"my-app"}`))
	r.Header.Set("X-Amz-Target", "AmazonEC2ContainerRegistry_V20150921.DescribeImages")
	target, err := mapper(r, []byte(`{"repositoryName":"my-app"}`))
	require.NoError(t, err)
	require.Len(t, target.Resources, 1)
	assert.Equal(t, map[string]string{"team": "web"}, target.Resources[0].Tags)

	// Requests without an action are left to the handler.
	target, err = mapper(httptest.NewRequest(http.MethodGet, "/v2/", nil), nil)
	require.NoError(t, err)
	assert.Nil(t, target, "the /v2/ endpoint is authenticated by the registry token")
}
