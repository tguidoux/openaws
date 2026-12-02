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
