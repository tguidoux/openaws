package ecr

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/id"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// LifecyclePolicy is the parsed lifecycle policy document.
type LifecyclePolicy struct {
	Rules []LifecycleRule `json:"rules"`
}

// LifecycleRule is one rule of a lifecycle policy.
type LifecycleRule struct {
	RulePriority  int             `json:"rulePriority"`
	Description    string          `json:"description"`
	Selection      LifecycleSelection `json:"selection"`
	Action         LifecycleAction `json:"action"`
}

// LifecycleSelection selects the images a rule applies to.
type LifecycleSelection struct {
	TagStatus      string   `json:"tagStatus"`
	TagPrefixList  []string `json:"tagPrefixList,omitempty"`
	TagPatternList []string `json:"tagPatternList,omitempty"`
	CountType      string   `json:"countType"`
	CountUnit     string   `json:"countUnit,omitempty"`
	CountNumber    int      `json:"countNumber"`
}

// LifecycleAction is the action of a rule (expire).
type LifecycleAction struct {
	Type string `json:"type"`
}

// PutLifecyclePolicy stores the lifecycle policy of a repository.
func (e *Engine) PutLifecyclePolicy(ctx context.Context, repo, policy string) error {
	if policy == "" {
		return badRequest("The lifecycle policy document is required")
	}
	var doc LifecyclePolicy
	if err := json.Unmarshal([]byte(policy), &doc); err != nil {
		return badRequest("The lifecycle policy text is not a valid JSON: %v", err)
	}
	if err := validateLifecyclePolicy(&doc); err != nil {
		return err
	}
	return e.store.Update(func(tx kv.Tx) error {
		if _, err := getRepositoryTx(tx, repo, e.opts.AccountID); err != nil {
			return err
		}
		return tx.Put(bucketLifecycle, repoKey(repo), []byte(policy))
	})
}

// validateLifecyclePolicy checks the ECR lifecycle policy rules.
func validateLifecyclePolicy(doc *LifecyclePolicy) error {
	if len(doc.Rules) == 0 {
		return validation("The lifecycle policy must contain at least one rule")
	}
	priorities := map[int]bool{}
	for i, rule := range doc.Rules {
		if rule.RulePriority <= 0 {
			return validation("Rule %d: rulePriority must be a positive integer", i+1)
		}
		if priorities[rule.RulePriority] {
			return validation("Rule %d: rulePriority %d is used more than once", i+1, rule.RulePriority)
		}
		priorities[rule.RulePriority] = true
		switch rule.Selection.TagStatus {
		case "tagged":
			if len(rule.Selection.TagPrefixList) == 0 && len(rule.Selection.TagPatternList) == 0 {
				return validation("Rule %d: tagPrefixList or tagPatternList is required when tagStatus is tagged", i+1)
			}
		case "untagged", "any":
			if len(rule.Selection.TagPrefixList) > 0 || len(rule.Selection.TagPatternList) > 0 {
				return validation("Rule %d: tagPrefixList and tagPatternList must be empty when tagStatus is %s", i+1, rule.Selection.TagStatus)
			}
		default:
			return validation("Rule %d: tagStatus must be tagged, untagged or any", i+1)
		}
		switch rule.Selection.CountType {
		case "imageCountMoreThan":
			if rule.Selection.CountNumber < 1 {
				return validation("Rule %d: countNumber must be greater than 0 when countType is imageCountMoreThan", i+1)
			}
		case "sinceImagePushed":
			if rule.Selection.CountNumber < 1 {
				return validation("Rule %d: countNumber must be greater than 0 when countType is sinceImagePushed", i+1)
			}
			if rule.Selection.CountUnit != "days" && rule.Selection.CountUnit != "hours" {
				return validation("Rule %d: countUnit must be days or hours when countType is sinceImagePushed", i+1)
			}
		default:
			return validation("Rule %d: countType must be imageCountMoreThan or sinceImagePushed", i+1)
		}
		if rule.Action.Type != "expire" {
			return validation("Rule %d: action type must be expire", i+1)
		}
	}
	return nil
}

// GetLifecyclePolicy returns the lifecycle policy of a repository.
func (e *Engine) GetLifecyclePolicy(ctx context.Context, repo string) (string, error) {
	var policy string
	err := e.store.View(func(r kv.Reader) error {
		if _, err := getRepository(r, repo); err != nil {
			return err
		}
		data, err := r.Get(bucketLifecycle, repoKey(repo))
		if err == kv.ErrNotFound {
			return notFound(CodeLifecycleNotFound, "The lifecycle policy does not exist for the repository with name %q in the registry with id %s", repo, e.opts.AccountID)
		}
		if err != nil {
			return err
		}
		policy = string(data)
		return nil
	})
	return policy, err
}

// DeleteLifecyclePolicy removes the lifecycle policy of a repository.
func (e *Engine) DeleteLifecyclePolicy(ctx context.Context, repo string) error {
	return e.store.Update(func(tx kv.Tx) error {
		if _, err := getRepositoryTx(tx, repo, e.opts.AccountID); err != nil {
			return err
		}
		if _, err := tx.Get(bucketLifecycle, repoKey(repo)); err == kv.ErrNotFound {
			return notFound(CodeLifecycleNotFound, "The lifecycle policy does not exist for the repository with name %q in the registry with id %s", repo, e.opts.AccountID)
		}
		return tx.Delete(bucketLifecycle, repoKey(repo))
	})
}

// StartLifecyclePolicyPreview evaluates the lifecycle policy against the
// repository images and stores the result.
func (e *Engine) StartLifecyclePolicyPreview(ctx context.Context, repo, policy string) (string, error) {
	if policy == "" {
		// Use the stored policy when the request does not carry one.
		var err error
		policy, err = e.GetLifecyclePolicy(ctx, repo)
		if err != nil {
			return "", err
		}
	}
	var doc LifecyclePolicy
	if err := json.Unmarshal([]byte(policy), &doc); err != nil {
		return "", badRequest("The lifecycle policy text is not a valid JSON: %v", err)
	}
	if err := validateLifecyclePolicy(&doc); err != nil {
		return "", err
	}
	// Evaluate.
	rules, err := e.evaluateLifecycle(ctx, repo, &doc, false)
	if err != nil {
		return "", err
	}
	previewID := id.NewHexID()
	preview := &LifecyclePreview{
		ID: previewID, RepositoryName: repo, Status: PreviewComplete,
		Rules: rules, CreatedAt: e.now(),
	}
	err = e.store.Update(func(tx kv.Tx) error {
		if _, err := getRepositoryTx(tx, repo, e.opts.AccountID); err != nil {
			return err
		}
		return kv.PutJSON(tx, bucketPreviews, repo+"/"+previewID, preview)
	})
	if err != nil {
		return "", err
	}
	return previewID, nil
}

// GetLifecyclePolicyPreview returns a stored preview.
func (e *Engine) GetLifecyclePolicyPreview(ctx context.Context, repo, previewID string, maxResults int, nextToken string) (*LifecyclePreview, error) {
	var preview *LifecyclePreview
	err := e.store.View(func(r kv.Reader) error {
		var p LifecyclePreview
		if err := kv.GetJSON(r, bucketPreviews, repo+"/"+previewID, &p); err != nil {
			if err == kv.ErrNotFound {
				return notFound(CodeLifecyclePreviewNotFound, "The lifecycle policy preview with id %s does not exist for the repository with name %q", previewID, repo)
			}
			return err
		}
		preview = &p
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Paginate the image references of every rule.
	total := 0
	for _, rule := range preview.Rules {
		total += len(rule.ImageReferences)
	}
	page, err := paginate(total, maxResults, nextToken)
	if err != nil {
		return nil, err
	}
	refs := make([]ImageRef, 0, page.end-page.start)
	for _, rule := range preview.Rules {
		refs = append(refs, rule.ImageReferences...)
	}
	refs = refs[page.start:page.end]
	// Rewrite the preview with the paginated references.
	out := *preview
	out.Rules = []PreviewRule{{RuleID: "All", Action: PreviewAction{Type: "expire"}, ImageReferences: refs, Applied: true}}
	out.NextToken = page.nextToken
	return &out, nil
}

// evaluateLifecycle evaluates the rules of a policy against the images of
// a repository. With apply=true the selected images are deleted.
func (e *Engine) evaluateLifecycle(ctx context.Context, repo string, doc *LifecyclePolicy, apply bool) ([]PreviewRule, error) {
	var images []Image
	err := e.store.View(func(r kv.Reader) error {
		var err error
		images, err = kv.ListJSON[Image](r, bucketImages, repo+"/")
		return err
	})
	if err != nil {
		return nil, err
	}
	// Tags per digest.
	tags := map[string][]string{}
	err = e.store.View(func(r kv.Reader) error {
		entries, err := r.List(bucketTags, repo+"/")
		if err != nil {
			return err
		}
		for _, entry := range entries {
			digest := string(entry.Value)
			_, tag, _ := strings.Cut(entry.Key, "/")
			tags[digest] = append(tags[digest], tag)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for i := range images {
		images[i].ImageTags = tags[images[i].ImageDigest]
	}
	sort.Slice(images, func(i, j int) bool { return images[i].ImagePushedAt.After(images[j].ImagePushedAt) })

	// Rules are evaluated in priority order; an image matched by a rule is
	// not considered by the following rules.
	matched := map[string]bool{}
	rules := make([]PreviewRule, 0, len(doc.Rules))
	sorted := make([]LifecycleRule, len(doc.Rules))
	copy(sorted, doc.Rules)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].RulePriority < sorted[j].RulePriority })
	for _, rule := range sorted {
		var refs []ImageRef
		var count int
		for _, img := range images {
			if matched[img.ImageDigest] {
				continue
			}
			if !ruleSelects(rule.Selection, img, tags[img.ImageDigest]) {
				continue
			}
			count++
			if count > rule.Selection.CountNumber {
				refs = append(refs, ImageRef{ImageDigest: img.ImageDigest, ImageTags: img.ImageTags, ImagePushedAt: img.ImagePushedAt})
				matched[img.ImageDigest] = true
			}
		}
		rules = append(rules, PreviewRule{
			RuleID: strconv.Itoa(rule.RulePriority), Action: PreviewAction{Type: rule.Action.Type},
			ImageReferences: refs, Applied: apply,
		})
	}
	if apply {
		for digest := range matched {
			_, _, err := e.BatchDeleteImage(ctx, repo, []ImageIdentifier{{ImageDigest: digest}})
			if err != nil {
				return nil, err
			}
		}
	}
	return rules, nil
}

// ruleSelects reports whether the selection of a rule matches an image.
func ruleSelects(sel LifecycleSelection, img Image, tags []string) bool {
	switch sel.TagStatus {
	case "tagged":
		if len(tags) == 0 {
			return false
		}
		if len(sel.TagPrefixList) > 0 {
			found := false
			for _, prefix := range sel.TagPrefixList {
				for _, tag := range tags {
					if strings.HasPrefix(tag, prefix) {
						found = true
					}
				}
			}
			if !found {
				return false
			}
		}
		if len(sel.TagPatternList) > 0 {
			found := false
			for _, pattern := range sel.TagPatternList {
				for _, tag := range tags {
					if matchPattern(pattern, tag) {
						found = true
					}
				}
			}
			if !found {
				return false
			}
		}
	case "untagged":
		if len(tags) > 0 {
			return false
		}
	case "any":
	}
	switch sel.CountType {
	case "imageCountMoreThan":
		// Handled by the caller (counting).
		return true
	case "sinceImagePushed":
		var age time.Duration
		switch sel.CountUnit {
		case "hours":
			age = time.Duration(sel.CountNumber) * time.Hour
		default:
			age = time.Duration(sel.CountNumber) * 24 * time.Hour
		}
		return time.Since(img.ImagePushedAt) > age
	}
	return false
}

// matchPattern matches a tag against a glob pattern (* and ?).
func matchPattern(pattern, tag string) bool {
	if pattern == tag || pattern == "*" {
		return true
	}
	if !strings.ContainsAny(pattern, "*?") {
		return false
	}
	// Simple recursive matcher.
	return globMatch(pattern, tag)
}

func globMatch(pattern, s string) bool {
	if pattern == "" {
		return s == ""
	}
	switch pattern[0] {
	case '*':
		for i := 0; i <= len(s); i++ {
			if globMatch(pattern[1:], s[i:]) {
				return true
			}
		}
		return false
	case '?':
		return len(s) > 0 && globMatch(pattern[1:], s[1:])
	default:
		return len(s) > 0 && pattern[0] == s[0] && globMatch(pattern[1:], s[1:])
	}
}

// ApplyLifecyclePolicies evaluates and applies the lifecycle policy of
// every repository (the background evaluator).
func (e *Engine) ApplyLifecyclePolicies(ctx context.Context) (int, error) {
	var repos []Repository
	err := e.store.View(func(r kv.Reader) error {
		var err error
		repos, err = kv.ListJSON[Repository](r, bucketRepositories, "")
		return err
	})
	if err != nil {
		return 0, err
	}
	applied := 0
	for _, repo := range repos {
		var policy string
		_ = e.store.View(func(r kv.Reader) error {
			data, err := r.Get(bucketLifecycle, repoKey(repo.RepositoryName))
			if err == nil {
				policy = string(data)
			}
			return nil
		})
		if policy == "" {
			continue
		}
		var doc LifecyclePolicy
		if err := json.Unmarshal([]byte(policy), &doc); err != nil {
			continue
		}
		if _, err := e.evaluateLifecycle(ctx, repo.RepositoryName, &doc, true); err != nil {
			continue
		}
		applied++
	}
	return applied, nil
}

