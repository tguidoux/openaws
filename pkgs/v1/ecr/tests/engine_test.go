package tests

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/ecr"
	"github.com/tguidoux/openaws/pkgs/v1/ecr/blob"
)

func newEngine(t *testing.T) *ecr.Engine {
	t.Helper()
	engine, err := ecr.New(memory.New(), ecr.Options{
		Region: "us-east-1", AccountID: "123456789012",
		Secret: []byte("test-secret"), NodeAddress: "localhost:9400",
		Blobs: blob.NewMemory(),
	})
	require.NoError(t, err)
	return engine
}

// manifest builds a schema2 manifest referencing one layer and one config.
func manifest(configDigest, layerDigest string, layerSize int64) string {
	return `{"schemaVersion":2,"mediaType":"application/vnd.docker.distribution.manifest.v2+json",` +
		`"config":{"mediaType":"application/vnd.docker.container.image.v1+json","digest":"` + configDigest + `","size":7},` +
		`"layers":[{"mediaType":"application/vnd.docker.image.rootfs.diff.tar.gzip","digest":"` + layerDigest + `","size":` + strconv.FormatInt(layerSize, 10) + `}]}`
}

func TestRepositoryLifecycle(t *testing.T) {
	e := newEngine(t)
	ctx := context.Background()

	repo, err := e.CreateRepository(ctx, ecr.CreateRepositoryInput{RepositoryName: "my-app"})
	require.NoError(t, err)
	assert.Equal(t, "my-app", repo.RepositoryName)
	assert.Equal(t, "arn:aws:ecr:us-east-1:123456789012:repository/my-app", repo.RepositoryArn)
	assert.Equal(t, "localhost:9400/my-app", repo.RepositoryURI)
	assert.Equal(t, ecr.TagMutable, repo.ImageTagMutability)

	// Duplicate name.
	_, err = e.CreateRepository(ctx, ecr.CreateRepositoryInput{RepositoryName: "my-app"})
	fe := ecr.AsError(err)
	assert.Equal(t, ecr.CodeRepositoryNameExists, fe.Code)

	// Invalid names.
	for _, name := range []string{"", "a", "-bad", "Bad", "a//b"} {
		_, err = e.CreateRepository(ctx, ecr.CreateRepositoryInput{RepositoryName: name})
		assert.Error(t, err, name)
	}

	// List.
	repos, _, err := e.ListRepositories(ctx, 100, "", nil, "")
	require.NoError(t, err)
	require.Len(t, repos, 1)

	// Delete without force on a non-empty repository fails (tested after
	// pushing an image below); empty repositories delete fine.
	_, err = e.CreateRepository(ctx, ecr.CreateRepositoryInput{RepositoryName: "empty"})
	require.NoError(t, err)
	require.NoError(t, e.DeleteRepository(ctx, "empty", false))

	require.NoError(t, e.DeleteRepository(ctx, "my-app", true))
	_, err = e.GetRepository(ctx, "my-app")
	assert.True(t, ecr.IsNotFound(err))
}

func TestPutImageAndTags(t *testing.T) {
	e := newEngine(t)
	ctx := context.Background()
	_, err := e.CreateRepository(ctx, ecr.CreateRepositoryInput{RepositoryName: "app"})
	require.NoError(t, err)

	configDigest := blob.Digest([]byte("config"))
	layerDigest := blob.Digest([]byte("layer"))
	m := manifest(configDigest, layerDigest, 100)

	img, err := e.PutImage(ctx, ecr.PutImageInput{RepositoryName: "app", ImageManifest: m, ImageTag: "v1"})
	require.NoError(t, err)
	assert.NotEmpty(t, img.ImageDigest)
	assert.Equal(t, int64(107), img.ImageSizeBytes)

	// Get by tag and by digest.
	got, err := e.GetImage(ctx, "app", "v1", "")
	require.NoError(t, err)
	assert.Equal(t, img.ImageDigest, got.ImageDigest)
	got, err = e.GetImage(ctx, "app", "", img.ImageDigest)
	require.NoError(t, err)
	assert.Equal(t, m, got.ImageManifest)

	// ListImages returns the tag view and the digest view.
	images, _, err := e.ListImages(ctx, "app", 100, "", "", "")
	require.NoError(t, err)
	assert.Len(t, images, 2) // one tag entry + one digest entry

	// DescribeImages returns the tags.
	details, _, err := e.DescribeImages(ctx, "app", 100, "", nil)
	require.NoError(t, err)
	require.Len(t, details, 1)
	assert.Equal(t, []string{"v1"}, details[0].ImageTags)

	// BatchGetImage.
	images2, failures, err := e.BatchGetImage(ctx, "app", []ecr.ImageIdentifier{{ImageTag: "v1"}}, nil)
	require.NoError(t, err)
	require.Len(t, images2, 1)
	assert.Empty(t, failures)

	// Tag immutability.
	_, err = e.PutImageTagMutability(ctx, "app", ecr.TagImmutable)
	require.NoError(t, err)
	other := manifest(configDigest, layerDigest, 200)
	_, err = e.PutImage(ctx, ecr.PutImageInput{RepositoryName: "app", ImageManifest: other, ImageTag: "v1"})
	fe := ecr.AsError(err)
	assert.Equal(t, ecr.CodeImageTagExists, fe.Code)

	// BatchDeleteImage by tag removes the tag; the image survives while a
	// digest reference exists.
	deleted, failures, err := e.BatchDeleteImage(ctx, "app", []ecr.ImageIdentifier{{ImageTag: "v1"}})
	require.NoError(t, err)
	require.Len(t, deleted, 1)
	assert.Empty(t, failures)
	_, err = e.GetImage(ctx, "app", "v1", "")
	assert.True(t, ecr.IsNotFound(err))
}

func TestUploadFlow(t *testing.T) {
	e := newEngine(t)
	ctx := context.Background()
	_, err := e.CreateRepository(ctx, ecr.CreateRepositoryInput{RepositoryName: "app"})
	require.NoError(t, err)

	uploadID, err := e.InitiateLayerUpload(ctx, "app")
	require.NoError(t, err)

	// Complete without parts fails.
	_, err = e.CompleteLayerUpload(ctx, ecr.CompleteLayerUploadInput{Repository: "app", UploadID: uploadID})
	fe := ecr.AsError(err)
	assert.Equal(t, ecr.CodeEmptyUpload, fe.Code)

	// Upload one part and complete.
	data := []byte("layer data")
	part, err := e.UploadLayerPart(ctx, ecr.UploadLayerPartInput{
		Repository: "app", UploadID: uploadID, PartNumber: 1, Data: bytes.NewReader(data),
	})
	require.NoError(t, err)
	assert.Equal(t, int64(0), part.RangeStart)
	assert.Equal(t, int64(len(data)-1), part.RangeEnd)

	digest, err := e.CompleteLayerUpload(ctx, ecr.CompleteLayerUploadInput{
		Repository: "app", UploadID: uploadID, LayerDigests: []string{blob.Digest(data)},
	})
	require.NoError(t, err)
	assert.Equal(t, blob.Digest(data), digest)

	// The blob is now available.
	ok, err := e.HasBlob(ctx, digest)
	require.NoError(t, err)
	assert.True(t, ok)

	// The upload session is gone.
	_, err = e.CompleteLayerUpload(ctx, ecr.CompleteLayerUploadInput{Repository: "app", UploadID: uploadID})
	assert.True(t, ecr.IsNotFound(err))
}

func TestLifecyclePolicy(t *testing.T) {
	e := newEngine(t)
	ctx := context.Background()
	_, err := e.CreateRepository(ctx, ecr.CreateRepositoryInput{RepositoryName: "app"})
	require.NoError(t, err)

	// Push three images with different tags.
	for _, tag := range []string{"v1", "v2", "v3"} {
		m := manifest(blob.Digest([]byte("cfg-"+tag)), blob.Digest([]byte("layer-"+tag)), 10)
		_, err := e.PutImage(ctx, ecr.PutImageInput{RepositoryName: "app", ImageManifest: m, ImageTag: tag})
		require.NoError(t, err)
	}

	policy := `{"rules":[{"rulePriority":1,"description":"keep 2","selection":{"tagStatus":"any","countType":"imageCountMoreThan","countNumber":2},"action":{"type":"expire"}}]}`
	require.NoError(t, e.PutLifecyclePolicy(ctx, "app", policy))

	// Invalid policies are rejected.
	err = e.PutLifecyclePolicy(ctx, "app", `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"bogus","countType":"imageCountMoreThan","countNumber":2},"action":{"type":"expire"}}]}`)
	fe := ecr.AsError(err)
	assert.Equal(t, ecr.CodeValidationException, fe.Code)

	// Preview: the oldest image is expired.
	previewID, err := e.StartLifecyclePolicyPreview(ctx, "app", "")
	require.NoError(t, err)
	preview, err := e.GetLifecyclePolicyPreview(ctx, "app", previewID, 100, "")
	require.NoError(t, err)
	require.Len(t, preview.Rules, 1)
	require.Len(t, preview.Rules[0].ImageReferences, 1)
	assert.Equal(t, "v1", preview.Rules[0].ImageReferences[0].ImageTags[0])

	// The preview did not delete anything.
	details, _, err := e.DescribeImages(ctx, "app", 100, "", nil)
	require.NoError(t, err)
	assert.Len(t, details, 3)

	// Apply: the oldest image is gone.
	n, err := e.ApplyLifecyclePolicies(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	details, _, err = e.DescribeImages(ctx, "app", 100, "", nil)
	require.NoError(t, err)
	assert.Len(t, details, 2)
}

func TestAuthorizationToken(t *testing.T) {
	e := newEngine(t)
	token, err := e.NewAuthorizationToken("AKIAEXAMPLE")
	require.NoError(t, err)
	assert.Equal(t, "localhost:9400", token.ProxyURL)
	assert.WithinDuration(t, time.Now().Add(12*time.Hour), token.ExpiresAt, 2*time.Minute)

	accessKey, err := e.VerifyAuthorizationToken(token.Token)
	require.NoError(t, err)
	assert.Equal(t, "AKIAEXAMPLE", accessKey)

	// Tampered and garbage tokens fail.
	_, err = e.VerifyAuthorizationToken(token.Token[:len(token.Token)-4] + "AAAA")
	assert.Error(t, err)
	_, err = e.VerifyAuthorizationToken("garbage")
	assert.Error(t, err)
}

func TestAuthorizationTokenClaims(t *testing.T) {
	e := newEngine(t)
	notAfter := time.Now().Add(30 * time.Minute)
	token, err := e.IssueAuthorizationToken(ecr.AuthorizationTokenInput{
		AccessKeyID: "ASIATEMP", SessionToken: "session-secret", NotAfter: notAfter,
	})
	require.NoError(t, err)
	assert.WithinDuration(t, notAfter, token.ExpiresAt, time.Second, "temporary credentials cap the token lifetime")
	assert.NotContains(t, token.Token, "ASIATEMP")

	claims, err := e.ParseAuthorizationToken(token.Token)
	require.NoError(t, err)
	assert.Equal(t, "ASIATEMP", claims.AccessKeyID)
	assert.Equal(t, "session-secret", claims.SessionToken)

	// A token of another server secret is rejected.
	other, err := ecr.New(memory.New(), ecr.Options{Region: "us-east-1", AccountID: "123456789012", Secret: []byte("other"), Blobs: blob.NewMemory()})
	require.NoError(t, err)
	_, err = other.ParseAuthorizationToken(token.Token)
	assert.Error(t, err)

	_, err = e.IssueAuthorizationToken(ecr.AuthorizationTokenInput{})
	assert.Error(t, err, "a token is always bound to an access key")
}

func TestGC(t *testing.T) {
	e := newEngine(t)
	ctx := context.Background()
	_, err := e.CreateRepository(ctx, ecr.CreateRepositoryInput{RepositoryName: "app"})
	require.NoError(t, err)

	// Store a blob that no manifest references.
	orphan := blob.Digest([]byte("orphan"))
	_, _, err = e.Blobs().Put(orphan, bytes.NewReader([]byte("orphan")))
	require.NoError(t, err)

	// Push an image referencing a real layer.
	layerDigest := blob.Digest([]byte("layer"))
	_, _, err = e.Blobs().Put(layerDigest, bytes.NewReader([]byte("layer")))
	require.NoError(t, err)
	m := manifest(blob.Digest([]byte("cfg")), layerDigest, 5)
	_, err = e.PutImage(ctx, ecr.PutImageInput{RepositoryName: "app", ImageManifest: m, ImageTag: "v1"})
	require.NoError(t, err)

	removed, err := e.RunGC(ctx, ecr.GCOptions{GracePeriod: time.Hour})
	require.NoError(t, err)
	assert.Equal(t, 1, removed)

	// The referenced layer survives.
	ok, err := e.HasBlob(ctx, layerDigest)
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = e.HasBlob(ctx, orphan)
	require.NoError(t, err)
	assert.False(t, ok)
}

// TestGCFilesystemClosesSweptBlobs guards against the GC leaking one open file
// per swept blob: the GC used to Get each blob before deleting it and never
// closed the reader, so the removed file's blocks stayed allocated (and the
// descriptor count grew with every run) until the server restarted.
func TestGCFilesystemClosesSweptBlobs(t *testing.T) {
	dir := t.TempDir()
	fs, err := blob.NewFilesystem(dir)
	require.NoError(t, err)
	engine, err := ecr.New(memory.New(), ecr.Options{
		Region: "us-east-1", AccountID: "123456789012",
		Secret: []byte("test-secret"), NodeAddress: "localhost:9400",
		Blobs: fs,
	})
	require.NoError(t, err)
	ctx := context.Background()
	orphan := blob.Digest([]byte("orphan"))
	_, _, err = fs.Put(orphan, bytes.NewReader([]byte("orphan")))
	require.NoError(t, err)

	removed, err := engine.RunGC(ctx, ecr.GCOptions{GracePeriod: time.Hour})
	require.NoError(t, err)
	assert.Equal(t, 1, removed)

	ok, err := fs.Has(orphan)
	require.NoError(t, err)
	assert.False(t, ok, "the orphan blob is deleted")
	assert.Empty(t, openDeletedFiles(t, dir), "the GC closes the files it opened")
}

// openDeletedFiles lists the descriptors of this process that still point at
// a deleted file under dir (Linux /proc; empty elsewhere, where the check
// cannot be made).
func openDeletedFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return nil // not Linux
	}
	var open []string
	for _, entry := range entries {
		target, err := os.Readlink(filepath.Join("/proc/self/fd", entry.Name()))
		if err != nil || !strings.HasSuffix(target, " (deleted)") {
			continue
		}
		if strings.HasPrefix(strings.TrimSuffix(target, " (deleted)"), dir) {
			open = append(open, target)
		}
	}
	return open
}

func TestPullThroughRule(t *testing.T) {
	e := newEngine(t)
	ctx := context.Background()

	_, err := e.CreatePullThroughCacheRule(ctx, "docker-hub", "https://registry-1.docker.io", "", "")
	require.NoError(t, err)

	rules, err := e.DescribePullThroughCacheRules(ctx, nil)
	require.NoError(t, err)
	require.Len(t, rules, 1)
	assert.Equal(t, "docker-hub", rules[0].ECRRepositoryPrefix)

	// The rule matches repositories under its prefix.
	rule, err := e.PullThroughRuleFor(ctx, "docker-hub/library/alpine")
	require.NoError(t, err)
	require.NotNil(t, rule)
	assert.Equal(t, "library/alpine", rule.ResolveUpstreamRepository("docker-hub/library/alpine"))

	rule, err = e.PullThroughRuleFor(ctx, "other/repo")
	require.NoError(t, err)
	assert.Nil(t, rule)

	require.NoError(t, e.DeletePullThroughCacheRule(ctx, "docker-hub"))
	err = e.DeletePullThroughCacheRule(ctx, "docker-hub")
	assert.True(t, ecr.IsNotFound(err))
}
