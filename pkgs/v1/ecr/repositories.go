package ecr

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/id"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// CreateRepositoryInput is the CreateRepository request.
type CreateRepositoryInput struct {
	RepositoryName      string
	ImageTagMutability  string
	ScanOnPush          bool
	EncryptionType      string
	EncryptionKMSKey    string
	Tags                map[string]string
}

// CreateRepository creates a repository.
func (e *Engine) CreateRepository(ctx context.Context, in CreateRepositoryInput) (*Repository, error) {
	if err := validateRepositoryName(in.RepositoryName); err != nil {
		return nil, err
	}
	if in.ImageTagMutability == "" {
		in.ImageTagMutability = TagMutable
	}
	if in.ImageTagMutability != TagMutable && in.ImageTagMutability != TagImmutable {
		return nil, badRequest("Invalid image tag mutability %q: must be MUTABLE or IMMUTABLE", in.ImageTagMutability)
	}
	if in.EncryptionType == "" {
		in.EncryptionType = "AES256"
	}
	if in.EncryptionType != "AES256" && in.EncryptionType != "KMS" {
		return nil, badRequest("Invalid encryption type %q: must be AES256 or KMS", in.EncryptionType)
	}
	if in.EncryptionType == "KMS" && in.EncryptionKMSKey == "" {
		return nil, badRequest("encryptionConfiguration.kmsKey is required when encryptionType is KMS")
	}
	now := e.now()
	repo := &Repository{
		RepositoryName:     in.RepositoryName,
		RepositoryArn:      e.RepositoryArn(in.RepositoryName),
		RegistryID:         e.opts.AccountID,
		RepositoryURI:      e.RepositoryURI(in.RepositoryName),
		CreatedAt:          now,
		ImageTagMutability: in.ImageTagMutability,
		ScanOnPush:         in.ScanOnPush,
		EncryptionType:     in.EncryptionType,
		EncryptionKMSKey:   in.EncryptionKMSKey,
	}
	err := e.store.Update(func(tx kv.Tx) error {
		if _, err := tx.Get(bucketRepositories, repoKey(in.RepositoryName)); err == nil {
			return conflict(CodeRepositoryNameExists, "The repository with name %q already exists in the registry with id %s. Cannot create another repository with the same name", in.RepositoryName, e.opts.AccountID)
		}
		if err := kv.PutJSON(tx, bucketRepositories, repoKey(in.RepositoryName), repo); err != nil {
			return err
		}
		if len(in.Tags) > 0 {
			return putResourceTags(tx, repo.RepositoryArn, in.Tags)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return repo, nil
}

// GetRepository returns a repository by name.
func (e *Engine) GetRepository(ctx context.Context, name string) (*Repository, error) {
	var repo *Repository
	err := e.store.View(func(r kv.Reader) error {
		var err error
		repo, err = getRepository(r, name)
		return err
	})
	return repo, err
}

func getRepository(r kv.Reader, name string) (*Repository, error) {
	var repo Repository
	if err := kv.GetJSON(r, bucketRepositories, repoKey(name), &repo); err != nil {
		if err == kv.ErrNotFound {
			return nil, notFound(CodeRepositoryNotFound, "The repository with name %q does not exist in the registry", name)
		}
		return nil, err
	}
	return &repo, nil
}

// DeleteRepository deletes a repository. With force it also deletes its
// images; without force a non-empty repository is rejected.
func (e *Engine) DeleteRepository(ctx context.Context, name string, force bool) error {
	return e.store.Update(func(tx kv.Tx) error {
		var repo Repository
		if err := kv.GetJSON(tx, bucketRepositories, repoKey(name), &repo); err != nil {
			if err == kv.ErrNotFound {
				return notFound(CodeRepositoryNotFound, "The repository with name %q does not exist in the registry with id %s", name, e.opts.AccountID)
			}
			return err
		}
		images, err := kv.ListJSON[Image](tx, bucketImages, name+"/")
		if err != nil {
			return err
		}
		if len(images) > 0 && !force {
			return conflict(CodeRepositoryNameExists, "The repository with name %q contains images. Use the force flag to delete them", name)
		}
		for _, b := range []string{bucketImages, bucketTags, bucketPolicies, bucketLifecycle, bucketPreviews, bucketScans} {
			entries, err := tx.List(b, name+"/")
			if err != nil {
				return err
			}
			for _, entry := range entries {
				if err := tx.Delete(b, entry.Key); err != nil {
					return err
				}
			}
		}
		if err := tx.Delete(bucketRepositories, repoKey(name)); err != nil {
			return err
		}
		return deleteResourceTags(tx, repo.RepositoryArn)
	})
}

// ListRepositories lists repositories, paginated.
func (e *Engine) ListRepositories(ctx context.Context, maxResults int, nextToken string, names []string, prefix string) ([]Repository, string, error) {
	var repos []Repository
	err := e.store.View(func(r kv.Reader) error {
		var err error
		repos, err = kv.ListJSON[Repository](r, bucketRepositories, "")
		return err
	})
	if err != nil {
		return nil, "", err
	}
	sort.Slice(repos, func(i, j int) bool { return repos[i].RepositoryName < repos[j].RepositoryName })
	if prefix != "" {
		filtered := repos[:0]
		for _, repo := range repos {
			if strings.HasPrefix(repo.RepositoryName, prefix) {
				filtered = append(filtered, repo)
			}
		}
		repos = filtered
	}
	if len(names) > 0 {
		want := map[string]bool{}
		for _, n := range names {
			want[n] = true
		}
		filtered := repos[:0]
		for _, repo := range repos {
			if want[repo.RepositoryName] {
				filtered = append(filtered, repo)
			}
		}
		repos = filtered
	}
	// Image counts.
	counts := map[string]int{}
	err = e.store.View(func(r kv.Reader) error {
		entries, err := r.List(bucketImages, "")
		if err != nil {
			return err
		}
		for _, entry := range entries {
			repo, _, _ := strings.Cut(entry.Key, "/")
			counts[repo]++
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	for i := range repos {
		repos[i].ImageCount = counts[repos[i].RepositoryName]
	}
	page, err := paginate(len(repos), maxResults, nextToken)
	if err != nil {
		return nil, "", err
	}
	return repos[page.start:page.end], page.nextToken, nil
}

// PutImageTagMutability changes the tag mutability of a repository.
func (e *Engine) PutImageTagMutability(ctx context.Context, name, mutability string) (*Repository, error) {
	if mutability != TagMutable && mutability != TagImmutable {
		return nil, badRequest("Invalid image tag mutability %q: must be MUTABLE or IMMUTABLE", mutability)
	}
	var repo *Repository
	err := e.store.Update(func(tx kv.Tx) error {
		var err error
		repo, err = getRepositoryTx(tx, name, e.opts.AccountID)
		if err != nil {
			return err
		}
		repo.ImageTagMutability = mutability
		return kv.PutJSON(tx, bucketRepositories, repoKey(name), repo)
	})
	return repo, err
}

// PutImageScanningConfiguration changes the scan-on-push setting.
func (e *Engine) PutImageScanningConfiguration(ctx context.Context, name string, scanOnPush bool) (*Repository, error) {
	var repo *Repository
	err := e.store.Update(func(tx kv.Tx) error {
		var err error
		repo, err = getRepositoryTx(tx, name, e.opts.AccountID)
		if err != nil {
			return err
		}
		repo.ScanOnPush = scanOnPush
		return kv.PutJSON(tx, bucketRepositories, repoKey(name), repo)
	})
	return repo, err
}

func getRepositoryTx(tx kv.Tx, name, accountID string) (*Repository, error) {
	var repo Repository
	if err := kv.GetJSON(tx, bucketRepositories, repoKey(name), &repo); err != nil {
		if err == kv.ErrNotFound {
			return nil, notFound(CodeRepositoryNotFound, "The repository with name %q does not exist in the registry with id %s", name, accountID)
		}
		return nil, err
	}
	return &repo, nil
}

// paginate is the shared pagination helper (opaque base64 offset tokens).
type page struct {
	start, end int
	nextToken  string
}

func paginate(total, maxResults int, nextToken string) (page, error) {
	if maxResults <= 0 || maxResults > 1000 {
		maxResults = 100
	}
	start := 0
	if nextToken != "" {
		raw, err := base64.RawURLEncoding.DecodeString(nextToken)
		if err != nil {
			return page{}, badRequest("Invalid NextToken")
		}
		start, err = strconv.Atoi(string(raw))
		if err != nil || start < 0 || start > total {
			return page{}, badRequest("Invalid NextToken")
		}
	}
	end := min(start+maxResults, total)
	p := page{start: start, end: end}
	if end < total {
		p.nextToken = base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(end)))
	}
	return p, nil
}

// ---------------------------------------------------------------------------
// Resource tags
// ---------------------------------------------------------------------------

func putResourceTags(tx kv.Tx, arn string, tags map[string]string) error {
	if len(tags) == 0 {
		return nil
	}
	return kv.PutJSON(tx, bucketResTags, arn, tags)
}

func deleteResourceTags(tx kv.Tx, arn string) error {
	return tx.Delete(bucketResTags, arn)
}

// TagResource adds tags to a resource (repository ARN).
func (e *Engine) TagResource(ctx context.Context, arn string, tags map[string]string) error {
	return e.store.Update(func(tx kv.Tx) error {
		existing, err := getResourceTagsTx(tx, arn)
		if err != nil {
			return err
		}
		for k, v := range tags {
			existing[k] = v
		}
		return kv.PutJSON(tx, bucketResTags, arn, existing)
	})
}

// UntagResource removes tags from a resource.
func (e *Engine) UntagResource(ctx context.Context, arn string, keys []string) error {
	return e.store.Update(func(tx kv.Tx) error {
		existing, err := getResourceTagsTx(tx, arn)
		if err != nil {
			return err
		}
		for _, k := range keys {
			delete(existing, k)
		}
		return kv.PutJSON(tx, bucketResTags, arn, existing)
	})
}

// ListTagsForResource returns the tags of a resource.
func (e *Engine) ListTagsForResource(ctx context.Context, arn string) (map[string]string, error) {
	var tags map[string]string
	err := e.store.View(func(r kv.Reader) error {
		var err error
		tags, err = getResourceTagsTx(r, arn)
		return err
	})
	return tags, err
}

func getResourceTagsTx(r kv.Reader, arn string) (map[string]string, error) {
	tags := map[string]string{}
	data, err := r.Get(bucketResTags, arn)
	if err == kv.ErrNotFound {
		return tags, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &tags); err != nil {
		return nil, fmt.Errorf("decoding tags of %s: %w", arn, err)
	}
	return tags, nil
}

// newUUID wraps the shared ID generator.
func newUUID() string { return id.NewUUID() }
