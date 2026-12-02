package integration

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsecr "github.com/aws/aws-sdk-go-v2/service/ecr"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/ecr/server/handlers"
)

// TestRegistry_GoContainerRegistryPushPull pushes and pulls a multi-layer
// image with go-containerregistry: the client behind crane, rules_oci's
// oci_push and the k8s tooling that deploys from OpenECR.
func TestRegistry_GoContainerRegistryPushPull(t *testing.T) {
	s := NewServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	_, err := s.ECR.CreateRepository(ctx, &awsecr.CreateRepositoryInput{RepositoryName: aws.String("source/apps/go/demo")})
	require.NoError(t, err)
	tok, err := s.ECR.GetAuthorizationToken(ctx, &awsecr.GetAuthorizationTokenInput{})
	require.NoError(t, err)
	raw, err := base64.StdEncoding.DecodeString(*tok.AuthorizationData[0].AuthorizationToken)
	require.NoError(t, err)
	user, pass, _ := strings.Cut(string(raw), ":")
	auth := remote.WithAuth(&authn.Basic{Username: user, Password: pass})

	img, err := random.Image(4<<20, 3)
	require.NoError(t, err)
	ref, err := name.ParseReference(strings.TrimPrefix(s.URL, "http://")+"/source/apps/go/demo:latest", name.Insecure)
	require.NoError(t, err)
	require.NoError(t, remote.Write(ref, img, remote.WithContext(ctx), auth))

	got, err := remote.Image(ref, remote.WithContext(ctx), auth)
	require.NoError(t, err)
	want, err := img.Digest()
	require.NoError(t, err)
	gotDigest, err := got.Digest()
	require.NoError(t, err)
	require.Equal(t, want, gotDigest)
}

// TestRegistry_StaticKeyLoginAndCreateOnPush: `docker login -u <AccessKeyId>
// -p <secret>` (no 12-hour token) pushes into a repository that does not
// exist yet; a wrong secret is rejected.
func TestRegistry_StaticKeyLoginAndCreateOnPush(t *testing.T) {
	s := NewServerWithOptions(t, handlers.Options{CreateOnPush: true})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	host := strings.TrimPrefix(s.URL, "http://")
	ref, err := name.ParseReference(host+"/source/apps/go/created-on-push:v1", name.Insecure)
	require.NoError(t, err)
	img, err := random.Image(1<<20, 2)
	require.NoError(t, err)

	bad := remote.WithAuth(&authn.Basic{Username: AccessKeyID, Password: "wrong"})
	require.Error(t, remote.Write(ref, img, remote.WithContext(ctx), bad))

	good := remote.WithAuth(&authn.Basic{Username: AccessKeyID, Password: SecretAccessKey})
	require.NoError(t, remote.Write(ref, img, remote.WithContext(ctx), good))

	repo, err := s.ECR.DescribeRepositories(ctx, &awsecr.DescribeRepositoriesInput{RepositoryNames: []string{"source/apps/go/created-on-push"}})
	require.NoError(t, err)
	require.Len(t, repo.Repositories, 1)
	got, err := remote.Image(ref, remote.WithContext(ctx), good)
	require.NoError(t, err)
	want, _ := img.Digest()
	gotDigest, _ := got.Digest()
	require.Equal(t, want, gotDigest)
}

// TestRegistry_NoCreateOnPushByDefault: pushing to a missing repository
// still fails unless createOnPush is on.
func TestRegistry_NoCreateOnPushByDefault(t *testing.T) {
	s := NewServerWithOptions(t, handlers.Options{KeyAuth: nil})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tok, err := s.ECR.GetAuthorizationToken(ctx, &awsecr.GetAuthorizationTokenInput{})
	require.NoError(t, err)
	raw, _ := base64.StdEncoding.DecodeString(*tok.AuthorizationData[0].AuthorizationToken)
	user, pass, _ := strings.Cut(string(raw), ":")
	ref, err := name.ParseReference(strings.TrimPrefix(s.URL, "http://")+"/missing/repo:v1", name.Insecure)
	require.NoError(t, err)
	img, err := random.Image(1024, 1)
	require.NoError(t, err)
	require.Error(t, remote.Write(ref, img, remote.WithContext(ctx), remote.WithAuth(&authn.Basic{Username: user, Password: pass})))
}
