package blob

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// S3Config configures the S3 blob backend (any S3-compatible endpoint).
type S3Config struct {
	// Endpoint is the S3 endpoint (empty for AWS S3).
	Endpoint string `yaml:"endpoint"`
	// Bucket stores the blobs.
	Bucket string `yaml:"bucket"`
	// Region of the bucket.
	Region string `yaml:"region"`
	// Prefix is the key prefix inside the bucket (default "ecr/").
	Prefix string `yaml:"prefix"`
	// AccessKeyID and SecretAccessKey authenticate against the endpoint.
	// Empty uses the default AWS credential chain.
	AccessKeyID     string `yaml:"accessKeyId"`
	SecretAccessKey string `yaml:"secretAccessKey"`
	// UsePathStyle addresses the bucket as <endpoint>/<bucket> instead of
	// <bucket>.<endpoint> (required by MinIO and most self-hosted stores).
	UsePathStyle bool `yaml:"usePathStyle"`
}

// S3 is a Store backed by an S3-compatible bucket.
type S3 struct {
	client *s3.Client
	bucket string
	prefix string
}

// NewS3 creates an S3 blob store.
func NewS3(ctx context.Context, cfg S3Config) (*S3, error) {
	if cfg.Bucket == "" {
		return nil, fmt.Errorf("blob: s3 bucket is required")
	}
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	prefix := cfg.Prefix
	if prefix == "" {
		prefix = "ecr/"
	}
	client := s3.New(s3.Options{
		Region: cfg.Region,
		BaseEndpoint: func() *string {
			if cfg.Endpoint == "" {
				return nil
			}
			return aws.String(cfg.Endpoint)
		}(),
		Credentials: func() aws.CredentialsProvider {
			if cfg.AccessKeyID == "" {
				return nil
			}
			return aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
				return aws.Credentials{
					AccessKeyID: cfg.AccessKeyID, SecretAccessKey: cfg.SecretAccessKey,
				}, nil
			})
		}(),
		UsePathStyle: cfg.UsePathStyle,
	})
	if _, err := client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(cfg.Bucket)}); err != nil {
		return nil, fmt.Errorf("blob: reaching s3 bucket %s: %w", cfg.Bucket, err)
	}
	return &S3{client: client, bucket: cfg.Bucket, prefix: prefix}, nil
}

// key returns the object key of a digest. It fails closed on anything but a
// well-formed digest so a caller-supplied digest can never address another key.
func (s *S3) key(digest string) (string, error) {
	if !ValidDigest(digest) {
		return "", ErrInvalidDigest
	}
	algo, hex := SplitDigest(digest)
	return path.Join(s.prefix, algo, hex[:2], hex[2:]), nil
}

// Put implements Store.
func (s *S3) Put(expected string, r io.Reader) (string, int64, error) {
	// The S3 upload API needs the content length or multipart handling; the
	// registry streams uploads to disk first (the server passes a file).
	data, err := io.ReadAll(r)
	if err != nil {
		return "", 0, err
	}
	digest := Digest(data)
	if err := checkExpected(expected, digest); err != nil {
		return "", 0, err
	}
	key, err := s.key(digest)
	if err != nil {
		return "", 0, err
	}
	_, err = s.client.PutObject(context.Background(), &s3.PutObjectInput{
		Bucket:        aws.String(s.bucket),
		Key:           aws.String(key),
		Body:          bytes.NewReader(data),
		ContentLength: aws.Int64(int64(len(data))),
	})
	return digest, int64(len(data)), err
}

// Get implements Store.
func (s *S3) Get(digest string) (io.ReadCloser, error) {
	key, err := s.key(digest)
	if err != nil {
		return nil, err
	}
	out, err := s.client.GetObject(context.Background(), &s3.GetObjectInput{
		Bucket: aws.String(s.bucket), Key: aws.String(key),
	})
	var nf *types.NoSuchKey
	if errors.As(err, &nf) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

// Has implements Store.
func (s *S3) Has(digest string) (bool, error) {
	key, err := s.key(digest)
	if err != nil {
		return false, err
	}
	_, err = s.client.HeadObject(context.Background(), &s3.HeadObjectInput{
		Bucket: aws.String(s.bucket), Key: aws.String(key),
	})
	var nf *types.NotFound
	if errors.As(err, &nf) {
		return false, nil
	}
	return err == nil, err
}

// Size implements Store.
func (s *S3) Size(digest string) (int64, error) {
	key, err := s.key(digest)
	if err != nil {
		return 0, err
	}
	out, err := s.client.HeadObject(context.Background(), &s3.HeadObjectInput{
		Bucket: aws.String(s.bucket), Key: aws.String(key),
	})
	var nf *types.NotFound
	if errors.As(err, &nf) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	return aws.ToInt64(out.ContentLength), nil
}

// Delete implements Store.
func (s *S3) Delete(digest string) error {
	key, err := s.key(digest)
	if err != nil {
		return err
	}
	_, err = s.client.DeleteObject(context.Background(), &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket), Key: aws.String(key),
	})
	var nf *types.NoSuchKey
	if errors.As(err, &nf) {
		return nil
	}
	return err
}

// List implements Store.
func (s *S3) List() ([]string, error) {
	var out []string
	prefix := strings.TrimSuffix(s.prefix, "/") + "/sha256/"
	var token *string
	for {
		res, err := s.client.ListObjectsV2(context.Background(), &s3.ListObjectsV2Input{
			Bucket: aws.String(s.bucket), Prefix: aws.String(prefix), ContinuationToken: token,
		})
		if err != nil {
			return nil, err
		}
		for _, obj := range res.Contents {
			key := aws.ToString(obj.Key)
			// <prefix>/sha256/<2>/<62>
			parts := strings.Split(strings.TrimPrefix(key, prefix), "/")
			if len(parts) == 2 && len(parts[0]) == 2 && len(parts[1]) == 62 {
				out = append(out, "sha256:"+parts[0]+parts[1])
			}
		}
		if !aws.ToBool(res.IsTruncated) {
			return out, nil
		}
		token = res.ContinuationToken
	}
}

// Close implements Store.
func (s *S3) Close() error { return nil }
