package tickets

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

// MaxTagsPerResource is the AWS limit on tags per resource.
const MaxTagsPerResource = 50

// TagResourceInput is the input of TagResource.
type TagResourceInput struct {
	ResourceArn string      `json:"ResourceArn"`
	Tags        []types.Tag `json:"Tags"`
}

// UntagResourceInput is the input of UntagResource.
type UntagResourceInput struct {
	ResourceArn string   `json:"ResourceArn"`
	TagKeys     []string `json:"TagKeys"`
}

// ListTagsForResourceInput is the input of ListTagsForResource.
type ListTagsForResourceInput struct {
	ResourceArn string `json:"ResourceArn"`
}

// ListTagsForResourceOutput is the output of ListTagsForResource.
type ListTagsForResourceOutput struct {
	Tags []types.Tag `json:"Tags"`
}

// taggable maps ARN resource types to their bucket.
var taggable = map[string]string{
	types.ResourceWorkspace: bWorkspaces,
	types.ResourceTeam:      bTeams,
	types.ResourceIssue:     bIssues,
	types.ResourceProject:   bProjects,
	types.ResourceCycle:     bCycles,
	types.ResourceWebhook:   bWebhooks,
}

// ValidateTags checks AWS tag key/value constraints.
func ValidateTags(tags []types.Tag) error {
	if len(tags) > MaxTagsPerResource {
		return types.NewValidationError("A resource can have at most %d tags", MaxTagsPerResource)
	}
	for _, t := range tags {
		if t.Key == "" || len(t.Key) > 128 {
			return types.NewValidationError("1 validation error detected: Value '%s' at 'tags.key' failed to satisfy constraint: Member must have length between 1 and 128", t.Key)
		}
		if len(t.Value) > 256 {
			return types.NewValidationError("1 validation error detected: Value at 'tags.value' failed to satisfy constraint: Member must have length less than or equal to 256")
		}
		if strings.HasPrefix(strings.ToLower(t.Key), "aws:") {
			return types.NewValidationError("Tag keys beginning with 'aws:' are reserved")
		}
	}
	return nil
}

func (e *Engine) checkTaggable(r kv.Reader, arn string) error {
	resourceType, id, err := e.account.ParseARN(arn)
	if err != nil {
		return err
	}
	bucket, ok := taggable[resourceType]
	if !ok {
		return types.NewValidationError("Resource type %q does not support tags", resourceType)
	}
	if _, err := r.Get(bucket, id); err != nil {
		if errors.Is(err, kv.ErrNotFound) {
			return types.NewNotFound("Resource", arn)
		}
		return err
	}
	return nil
}

// TagResource adds or overwrites tags on a resource.
func (e *Engine) TagResource(ctx context.Context, in *TagResourceInput) error {
	if len(in.Tags) == 0 {
		return types.NewValidationError("1 validation error detected: Value null at 'tags' failed to satisfy constraint: Member must not be null")
	}
	if err := ValidateTags(in.Tags); err != nil {
		return err
	}
	return e.update(func(w *txn) error {
		if err := e.checkTaggable(w, in.ResourceArn); err != nil {
			return err
		}
		m, err := getTagMap(w, in.ResourceArn)
		if err != nil {
			return err
		}
		for _, t := range in.Tags {
			m[t.Key] = t.Value
		}
		if len(m) > MaxTagsPerResource {
			return types.NewQuotaExceeded("A resource can have at most %d tags", MaxTagsPerResource)
		}
		return kv.PutJSON(w, bTags, in.ResourceArn, m)
	})
}

// UntagResource removes tags from a resource.
func (e *Engine) UntagResource(ctx context.Context, in *UntagResourceInput) error {
	return e.update(func(w *txn) error {
		if err := e.checkTaggable(w, in.ResourceArn); err != nil {
			return err
		}
		m, err := getTagMap(w, in.ResourceArn)
		if err != nil {
			return err
		}
		for _, k := range in.TagKeys {
			delete(m, k)
		}
		if len(m) == 0 {
			return w.Delete(bTags, in.ResourceArn)
		}
		return kv.PutJSON(w, bTags, in.ResourceArn, m)
	})
}

// ListTagsForResource returns a resource's tags sorted by key.
func (e *Engine) ListTagsForResource(ctx context.Context, in *ListTagsForResourceInput) (*ListTagsForResourceOutput, error) {
	var out []types.Tag
	err := e.view(func(r kv.Reader) error {
		if err := e.checkTaggable(r, in.ResourceArn); err != nil {
			return err
		}
		m, err := getTagMap(r, in.ResourceArn)
		if err != nil {
			return err
		}
		out = make([]types.Tag, 0, len(m))
		for k, v := range m {
			out = append(out, types.Tag{Key: k, Value: v})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &ListTagsForResourceOutput{Tags: out}, nil
}

func getTagMap(r kv.Reader, arn string) (map[string]string, error) {
	m := map[string]string{}
	err := kv.GetJSON(r, bTags, arn, &m)
	if errors.Is(err, kv.ErrNotFound) {
		return map[string]string{}, nil
	}
	return m, err
}

func setTagsTx(tx kv.Tx, arn string, tags []types.Tag) error {
	if len(tags) == 0 {
		return nil
	}
	m := make(map[string]string, len(tags))
	for _, t := range tags {
		m[t.Key] = t.Value
	}
	return kv.PutJSON(tx, bTags, arn, m)
}

func deleteTagsTx(tx kv.Tx, arn string) error {
	return tx.Delete(bTags, arn)
}
