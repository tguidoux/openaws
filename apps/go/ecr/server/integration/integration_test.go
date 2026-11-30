package integration

import (
	"context"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsecr "github.com/aws/aws-sdk-go-v2/service/ecr"
	ecrtypes "github.com/aws/aws-sdk-go-v2/service/ecr/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var testManifest = `{"schemaVersion":2,"mediaType":"application/vnd.docker.distribution.manifest.v2+json","config":{"mediaType":"application/vnd.docker.container.image.v1+json","digest":"sha256:` +
	strings.Repeat("a", 64) + `","size":7},"layers":[{"mediaType":"application/vnd.docker.image.rootfs.diff.tar.gzip","digest":"sha256:` +
	strings.Repeat("b", 64) + `","size":100}]}`

func TestECRSDK_FullLifecycle(t *testing.T) {
	s := NewServer(t)
	ctx := context.Background()

	// CreateRepository.
	repo, err := s.ECR.CreateRepository(ctx, &awsecr.CreateRepositoryInput{
		RepositoryName:            aws.String("my-app"),
		ImageTagMutability:        ecrtypes.ImageTagMutabilityMutable,
		ImageScanningConfiguration: &ecrtypes.ImageScanningConfiguration{ScanOnPush: true},
		Tags: []ecrtypes.Tag{{Key: aws.String("team"), Value: aws.String("web")}},
	})
	require.NoError(t, err)
	assert.Equal(t, "my-app", aws.ToString(repo.Repository.RepositoryName))
	assert.Contains(t, aws.ToString(repo.Repository.RepositoryUri), "my-app")
	assert.True(t, repo.Repository.ImageScanningConfiguration.ScanOnPush)

	// PutImage.
	_, err = s.ECR.PutImage(ctx, &awsecr.PutImageInput{
		RepositoryName: aws.String("my-app"),
		ImageManifest:  aws.String(testManifest),
		ImageTag:       aws.String("v1"),
	})
	require.NoError(t, err)

	// DescribeImages.
	images, err := s.ECR.DescribeImages(ctx, &awsecr.DescribeImagesInput{
		RepositoryName: aws.String("my-app"),
	})
	require.NoError(t, err)
	require.Len(t, images.ImageDetails, 1)
	assert.Equal(t, []string{"v1"}, images.ImageDetails[0].ImageTags)
	assert.NotZero(t, aws.ToInt64(images.ImageDetails[0].ImageSizeInBytes))

	// BatchGetImage.
	got, err := s.ECR.BatchGetImage(ctx, &awsecr.BatchGetImageInput{
		RepositoryName: aws.String("my-app"),
		ImageIds:       []ecrtypes.ImageIdentifier{{ImageTag: aws.String("v1")}},
	})
	require.NoError(t, err)
	require.Len(t, got.Images, 1)
	assert.JSONEq(t, testManifest, aws.ToString(got.Images[0].ImageManifest))

	// ListImages.
	ids, err := s.ECR.ListImages(ctx, &awsecr.ListImagesInput{RepositoryName: aws.String("my-app")})
	require.NoError(t, err)
	assert.NotEmpty(t, ids.ImageIds)

	// Tags.
	arn := s.Engine.RepositoryArn("my-app")
	tags, err := s.ECR.ListTagsForResource(ctx, &awsecr.ListTagsForResourceInput{ResourceArn: aws.String(arn)})
	require.NoError(t, err)
	assert.Len(t, tags.Tags, 1)
	assert.Equal(t, "web", aws.ToString(tags.Tags[0].Value))

	// GetAuthorizationToken.
	token, err := s.ECR.GetAuthorizationToken(ctx, &awsecr.GetAuthorizationTokenInput{})
	require.NoError(t, err)
	require.Len(t, token.AuthorizationData, 1)
	assert.NotEmpty(t, aws.ToString(token.AuthorizationData[0].AuthorizationToken))
	assert.NotZero(t, token.AuthorizationData[0].ExpiresAt)

	// BatchDeleteImage.
	deleted, err := s.ECR.BatchDeleteImage(ctx, &awsecr.BatchDeleteImageInput{
		RepositoryName: aws.String("my-app"),
		ImageIds:       []ecrtypes.ImageIdentifier{{ImageTag: aws.String("v1")}},
	})
	require.NoError(t, err)
	require.Len(t, deleted.ImageIds, 1)

	// DeleteRepository with force.
	_, err = s.ECR.DeleteRepository(ctx, &awsecr.DeleteRepositoryInput{
		RepositoryName: aws.String("my-app"), Force: true,
	})
	require.NoError(t, err)
}

func TestECRSDK_ErrorsAreTyped(t *testing.T) {
	s := NewServer(t)
	ctx := context.Background()

	_, err := s.ECR.DescribeImages(ctx, &awsecr.DescribeImagesInput{RepositoryName: aws.String("missing")})
	var notFound *ecrtypes.RepositoryNotFoundException
	require.ErrorAs(t, err, &notFound)

	_, err = s.ECR.CreateRepository(ctx, &awsecr.CreateRepositoryInput{RepositoryName: aws.String("Bad Name")})
	var invalid *ecrtypes.InvalidParameterException
	require.ErrorAs(t, err, &invalid)

	// Duplicate repository.
	_, err = s.ECR.CreateRepository(ctx, &awsecr.CreateRepositoryInput{RepositoryName: aws.String("dup")})
	require.NoError(t, err)
	_, err = s.ECR.CreateRepository(ctx, &awsecr.CreateRepositoryInput{RepositoryName: aws.String("dup")})
	var exists *ecrtypes.RepositoryAlreadyExistsException
	require.ErrorAs(t, err, &exists)
}

func TestECRSDK_LifecyclePolicy(t *testing.T) {
	s := NewServer(t)
	ctx := context.Background()
	_, err := s.ECR.CreateRepository(ctx, &awsecr.CreateRepositoryInput{RepositoryName: aws.String("app")})
	require.NoError(t, err)

	policy := `{"rules":[{"rulePriority":1,"description":"keep 5","selection":{"tagStatus":"any","countType":"imageCountMoreThan","countNumber":5},"action":{"type":"expire"}}]}`
	_, err = s.ECR.PutLifecyclePolicy(ctx, &awsecr.PutLifecyclePolicyInput{
		RepositoryName: aws.String("app"), LifecyclePolicyText: aws.String(policy),
	})
	require.NoError(t, err)

	got, err := s.ECR.GetLifecyclePolicy(ctx, &awsecr.GetLifecyclePolicyInput{RepositoryName: aws.String("app")})
	require.NoError(t, err)
	assert.JSONEq(t, policy, aws.ToString(got.LifecyclePolicyText))

	preview, err := s.ECR.StartLifecyclePolicyPreview(ctx, &awsecr.StartLifecyclePolicyPreviewInput{
		RepositoryName: aws.String("app"),
	})
	require.NoError(t, err)
	assert.Equal(t, ecrtypes.LifecyclePolicyPreviewStatusComplete, preview.Status)

	_, err = s.ECR.DeleteLifecyclePolicy(ctx, &awsecr.DeleteLifecyclePolicyInput{RepositoryName: aws.String("app")})
	require.NoError(t, err)

	_, err = s.ECR.GetLifecyclePolicy(ctx, &awsecr.GetLifecyclePolicyInput{RepositoryName: aws.String("app")})
	var missing *ecrtypes.LifecyclePolicyNotFoundException
	require.ErrorAs(t, err, &missing)
}
