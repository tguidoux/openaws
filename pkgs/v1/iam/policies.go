package iam

import (
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// ManagedPolicy is a customer managed policy (or a built-in AWS managed
// policy, which lives in code and cannot be changed).
type ManagedPolicy struct {
	PolicyName       string          `json:"PolicyName"`
	PolicyID         string          `json:"PolicyId"`
	Arn              string          `json:"Arn"`
	Path             string          `json:"Path"`
	Description      string          `json:"Description,omitempty"`
	DefaultVersionID string          `json:"DefaultVersionId"`
	CreateDate       time.Time       `json:"CreateDate"`
	UpdateDate       time.Time       `json:"UpdateDate"`
	Versions         []PolicyVersion `json:"Versions"`
	Tags             []Tag           `json:"Tags,omitempty"`
	// AWSManaged marks built-in policies (arn:aws:iam::aws:policy/...).
	AWSManaged bool `json:"-"`
	// AttachmentCount and PermissionsBoundaryUsageCount are computed.
	AttachmentCount               int `json:"-"`
	PermissionsBoundaryUsageCount int `json:"-"`
}

// PolicyVersion is one version of a managed policy.
type PolicyVersion struct {
	VersionID        string    `json:"VersionId"`
	Document         string    `json:"Document"`
	IsDefaultVersion bool      `json:"IsDefaultVersion"`
	CreateDate       time.Time `json:"CreateDate"`
}

// DefaultDocument returns the document of the default version.
func (p *ManagedPolicy) DefaultDocument() string {
	for _, v := range p.Versions {
		if v.VersionID == p.DefaultVersionID {
			return v.Document
		}
	}
	return ""
}

// IsAttachable reports whether the policy can be attached (always true for
// customer managed and AWS managed policies).
func (p *ManagedPolicy) IsAttachable() bool { return true }

// awsManagedARN returns the ARN of an AWS managed policy.
func (e *Engine) awsManagedARN(path, name string) string {
	return fmt.Sprintf("arn:%s:iam::aws:policy%s%s", e.opts.Partition, path, name)
}

// awsManagedPolicies are the built-in AWS managed policies OpenIAM ships:
// the job-function policies plus full/read-only access to every openaws
// service.
var awsManagedPolicies = []struct {
	name, path, description string
	document                string
}{
	{"AdministratorAccess", "/", "Provides full access to AWS services and resources.", allowDoc([]string{"*"})},
	{"PowerUserAccess", "/", "Provides full access to AWS services and resources, but does not allow management of Users and groups.",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","NotAction":["iam:*","organizations:*","account:*"],"Resource":"*"},{"Effect":"Allow","Action":["iam:CreateServiceLinkedRole","iam:DeleteServiceLinkedRole","iam:ListRoles","organizations:DescribeOrganization","account:ListRegions","account:GetAccountInformation"],"Resource":"*"}]}`},
	{"ReadOnlyAccess", "/", "Provides read-only access to AWS services and resources.",
		allowDoc([]string{"*:Get*", "*:List*", "*:Describe*", "appconfig:GetConfiguration", "cloudwatch:GetMetric*", "sts:GetCallerIdentity"})},
	{"IAMFullAccess", "/", "Provides full access to IAM via the AWS Management Console.", allowDoc([]string{"iam:*", "organizations:DescribeAccount", "organizations:DescribeOrganization"})},
	{"IAMReadOnlyAccess", "/", "Provides read only access to IAM via the AWS Management Console.", allowDoc([]string{"iam:GenerateCredentialReport", "iam:GenerateServiceLastAccessedDetails", "iam:Get*", "iam:List*", "iam:SimulateCustomPolicy", "iam:SimulatePrincipalPolicy"})},
	{"IAMUserChangePassword", "/", "Provides the ability for an IAM user to change their own password.",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["iam:ChangePassword"],"Resource":["arn:aws:iam::*:user/${aws:username}"]},{"Effect":"Allow","Action":["iam:GetAccountPasswordPolicy"],"Resource":"*"}]}`},
	{"AmazonSQSFullAccess", "/", "Provides full access to Amazon SQS.", allowDoc([]string{"sqs:*"})},
	{"AmazonSQSReadOnlyAccess", "/", "Provides read only access to Amazon SQS.", allowDoc([]string{"sqs:GetQueueAttributes", "sqs:GetQueueUrl", "sqs:ListDeadLetterSourceQueues", "sqs:ListQueues", "sqs:ListMessageMoveTasks", "sqs:ListQueueTags"})},
	{"AmazonSSMFullAccess", "/", "Provides full access to Amazon SSM.", allowDoc([]string{"ssm:*", "ssmmessages:*", "kms:*"})},
	{"AmazonSSMReadOnlyAccess", "/", "Provides read only access to Amazon SSM.", allowDoc([]string{"ssm:Describe*", "ssm:Get*", "ssm:List*"})},
	{"CloudWatchFullAccess", "/", "Provides full access to CloudWatch.", allowDoc([]string{"cloudwatch:*"})},
	{"CloudWatchReadOnlyAccess", "/", "Provides read only access to CloudWatch.", allowDoc([]string{"cloudwatch:Describe*", "cloudwatch:Get*", "cloudwatch:List*"})},
	{"AWSAppConfigFullAccess", "/", "Provides full access to AWS AppConfig.", allowDoc([]string{"appconfig:*"})},
	{"AWSAppConfigReadOnlyAccess", "/", "Provides read only access to AWS AppConfig.", allowDoc([]string{"appconfig:Get*", "appconfig:List*", "appconfig:StartConfigurationSession"})},
	{"OpenTicketsFullAccess", "/", "Provides full access to OpenTickets.", allowDoc([]string{"tickets:*"})},
	{"OpenTicketsReadOnlyAccess", "/", "Provides read only access to OpenTickets.", allowDoc([]string{"tickets:Get*", "tickets:List*"})},
	{"AmazonEC2ContainerRegistryFullAccess", "/", "Provides full access to Amazon ECR.", allowDoc([]string{"ecr:*"})},
	{"AmazonEC2ContainerRegistryReadOnly", "/", "Provides read-only access to Amazon ECR.", allowDoc([]string{
		"ecr:BatchCheckLayerAvailability", "ecr:BatchGet*", "ecr:Describe*", "ecr:Get*",
		"ecr:List*", "ecr:StartImageScan", "ecr:DescribeImageScanFindings"})},
	{"AmazonEC2ContainerRegistryPowerUser", "/", "Provides full access to Amazon ECR except repository deletion and policy control.", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["ecr:GetAuthorizationToken","ecr:BatchCheckLayerAvailability","ecr:BatchGet*","ecr:CompleteLayerUpload","ecr:Describe*","ecr:Get*","ecr:InitiateLayerUpload","ecr:List*","ecr:PutImage","ecr:UploadLayerPart","ecr:StartImageScan","ecr:DescribeImageScanFindings"],"Resource":"*"}]}`},
	{"AmazonS3FullAccess", "/", "Provides full access to all buckets.", allowDoc([]string{"s3:*"})},
	{"AmazonS3ReadOnlyAccess", "/", "Provides read only access to all buckets.", allowDoc([]string{"s3:Get*", "s3:List*"})},
}

func allowDoc(actions []string) string {
	quoted := make([]string, len(actions))
	for i, a := range actions {
		quoted[i] = strconv.Quote(a)
	}
	return `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":[` + strings.Join(quoted, ",") + `],"Resource":"*"}]}`
}

// awsManaged returns the built-in AWS managed policies.
func (e *Engine) awsManaged() []*ManagedPolicy {
	created := time.Date(2015, 2, 6, 18, 39, 46, 0, time.UTC)
	out := make([]*ManagedPolicy, 0, len(awsManagedPolicies))
	for _, p := range awsManagedPolicies {
		out = append(out, &ManagedPolicy{
			PolicyName: p.name, PolicyID: "ANPA" + strings.ToUpper(fmt.Sprintf("%017x", hashString(p.name)))[:17],
			Arn: e.awsManagedARN(p.path, p.name), Path: p.path, Description: p.description, DefaultVersionID: "v1",
			CreateDate: created, UpdateDate: created, AWSManaged: true,
			Versions: []PolicyVersion{{VersionID: "v1", Document: p.document, IsDefaultVersion: true, CreateDate: created}},
		})
	}
	return out
}

func hashString(s string) uint64 {
	var h uint64 = 1469598103934665603
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	return h
}

func (e *Engine) isAWSManagedARN(arn string) bool {
	return strings.HasPrefix(arn, fmt.Sprintf("arn:%s:iam::aws:policy/", e.opts.Partition))
}

// loadManagedPolicy returns a customer managed or AWS managed policy by ARN.
func (e *Engine) loadManagedPolicy(r kv.Reader, arn string) (*ManagedPolicy, error) {
	if e.isAWSManagedARN(arn) {
		for _, p := range e.awsManaged() {
			if p.Arn == arn {
				return p, nil
			}
		}
		return nil, errNoSuchEntity("Policy %s does not exist or is not attachable.", arn)
	}
	p, err := getJSON[ManagedPolicy](r, bucketPolicies, arn)
	if isNotFound(err) {
		return nil, errNoSuchEntity("Policy %s does not exist or is not attachable.", arn)
	}
	return p, err
}

// CreatePolicyInput is the input of CreatePolicy.
type CreatePolicyInput struct {
	PolicyName     string
	Path           string
	PolicyDocument string
	Description    string
	Tags           []Tag
}

// CreatePolicy creates a customer managed policy.
func (e *Engine) CreatePolicy(in CreatePolicyInput) (*ManagedPolicy, error) {
	if err := validateName("policyName", in.PolicyName, 128); err != nil {
		return nil, err
	}
	path, err := normalizePath(in.Path)
	if err != nil {
		return nil, err
	}
	if err := validatePolicy(in.PolicyDocument, iampolicy.IdentityPolicy); err != nil {
		return nil, err
	}
	tags, err := mergeTags(nil, in.Tags)
	if err != nil {
		return nil, err
	}
	now := e.now()
	p := &ManagedPolicy{
		PolicyName: in.PolicyName, PolicyID: newUniqueID("ANPA", 17), Arn: e.PolicyARN(path, in.PolicyName),
		Path: path, Description: in.Description, DefaultVersionID: "v1", CreateDate: now, UpdateDate: now, Tags: tags,
		Versions: []PolicyVersion{{VersionID: "v1", Document: in.PolicyDocument, IsDefaultVersion: true, CreateDate: now}},
	}
	return p, e.store.Update(func(tx kv.Tx) error {
		existing, err := kv.ListJSON[*ManagedPolicy](tx, bucketPolicies, "")
		if err != nil {
			return err
		}
		for _, x := range existing {
			if strings.EqualFold(x.PolicyName, in.PolicyName) {
				return errAlreadyExists("A policy called %s already exists. Duplicate names are not allowed.", in.PolicyName)
			}
		}
		return kv.PutJSON(tx, bucketPolicies, p.Arn, p)
	})
}

// GetPolicy returns a managed policy with its usage counts.
func (e *Engine) GetPolicy(arn string) (*ManagedPolicy, error) {
	var p *ManagedPolicy
	err := e.store.View(func(r kv.Reader) error {
		var err error
		if p, err = e.loadManagedPolicy(r, arn); err != nil {
			return err
		}
		return e.countUsage(r, []*ManagedPolicy{p})
	})
	return p, err
}

func (e *Engine) countUsage(r kv.Reader, policies []*ManagedPolicy) error {
	// Counts come from the policy usage index; when it has no entry for a
	// policy the entities are scanned once and the index is rebuilt, so
	// data written before the index existed is still counted right.
	missing := false
	for _, p := range policies {
		var use policyUse
		err := kv.GetJSON(r, bucketPolicyUse, p.Arn, &use)
		if errors.Is(err, kv.ErrNotFound) {
			missing = true
			continue
		}
		if err != nil {
			return err
		}
		p.AttachmentCount = use.Attached
		p.PermissionsBoundaryUsageCount = use.Boundaries
	}
	if !missing {
		return nil
	}
	attached, boundaries, err := e.scanPolicyUse(r)
	if err != nil {
		return err
	}
	for _, p := range policies {
		p.AttachmentCount = attached[p.Arn]
		p.PermissionsBoundaryUsageCount = boundaries[p.Arn]
	}
	return nil
}

// scanPolicyUse computes the usage of every policy from the entities.
func (e *Engine) scanPolicyUse(r kv.Reader) (attached, boundaries map[string]int, err error) {
	attached, boundaries = map[string]int{}, map[string]int{}
	err = e.forEachHolder(r, func(kind, name, boundary string, h *PolicyHolder) {
		for _, a := range h.AttachedPolicies {
			attached[a]++
		}
		if boundary != "" {
			boundaries[boundary]++
		}
	})
	return attached, boundaries, err
}

// forEachHolder calls fn for every user, group and role.
func (e *Engine) forEachHolder(r kv.Reader, fn func(kind, name, boundary string, h *PolicyHolder)) error {
	users, err := kv.ListJSON[*User](r, bucketUsers, "")
	if err != nil {
		return err
	}
	for _, u := range users {
		fn(KindUser, u.UserName, u.PermissionsBoundary, &u.PolicyHolder)
	}
	groups, err := kv.ListJSON[*Group](r, bucketGroups, "")
	if err != nil {
		return err
	}
	for _, g := range groups {
		fn(KindGroup, g.GroupName, "", &g.PolicyHolder)
	}
	roles, err := kv.ListJSON[*Role](r, bucketRoles, "")
	if err != nil {
		return err
	}
	for _, role := range roles {
		fn(KindRole, role.RoleName, role.PermissionsBoundary, &role.PolicyHolder)
	}
	return nil
}

// ListPoliciesInput filters ListPolicies.
type ListPoliciesInput struct {
	// Scope is All (default), AWS or Local.
	Scope        string
	OnlyAttached bool
	PathPrefix   string
	Page         Page
}

// ListPolicies lists managed policies.
func (e *Engine) ListPolicies(in ListPoliciesInput) ([]*ManagedPolicy, string, error) {
	var out []*ManagedPolicy
	if err := e.store.View(func(r kv.Reader) error {
		if in.Scope == "" || in.Scope == "All" || in.Scope == "AWS" {
			out = append(out, e.awsManaged()...)
		}
		if in.Scope == "" || in.Scope == "All" || in.Scope == "Local" {
			local, err := kv.ListJSON[*ManagedPolicy](r, bucketPolicies, "")
			if err != nil {
				return err
			}
			out = append(out, local...)
		}
		return e.countUsage(r, out)
	}); err != nil {
		return nil, "", err
	}
	if in.OnlyAttached {
		filtered := []*ManagedPolicy{}
		for _, p := range out {
			if p.AttachmentCount > 0 {
				filtered = append(filtered, p)
			}
		}
		out = filtered
	}
	out = filterPath(out, in.PathPrefix, func(p *ManagedPolicy) string { return p.Path })
	return paginate(out, in.Page)
}

// DeletePolicy deletes a customer managed policy that is not attached.
func (e *Engine) DeletePolicy(arn string) error {
	if e.isAWSManagedARN(arn) {
		return errInvalidInput("AWS managed policies cannot be deleted.")
	}
	return e.store.Update(func(tx kv.Tx) error {
		p, err := e.loadManagedPolicy(tx, arn)
		if err != nil {
			return err
		}
		if err := e.countUsage(tx, []*ManagedPolicy{p}); err != nil {
			return err
		}
		if p.AttachmentCount > 0 {
			return errDeleteConflict("Cannot delete a policy attached to entities.")
		}
		if p.PermissionsBoundaryUsageCount > 0 {
			return errDeleteConflict("Cannot delete a policy used as a permissions boundary.")
		}
		return tx.Delete(bucketPolicies, arn)
	})
}

// CreatePolicyVersion adds a version (at most 5) and optionally makes it the
// default.
func (e *Engine) CreatePolicyVersion(arn, doc string, setAsDefault bool) (*PolicyVersion, error) {
	if e.isAWSManagedARN(arn) {
		return nil, errInvalidInput("AWS managed policies cannot be modified.")
	}
	if err := validatePolicy(doc, iampolicy.IdentityPolicy); err != nil {
		return nil, err
	}
	var v PolicyVersion
	return &v, e.store.Update(func(tx kv.Tx) error {
		p, err := e.loadManagedPolicy(tx, arn)
		if err != nil {
			return err
		}
		if len(p.Versions) >= MaxPolicyVersions {
			return errLimitExceeded("A managed policy can have up to %d versions. Before you create a new version, you must delete an existing version.", MaxPolicyVersions)
		}
		next := 0
		for _, x := range p.Versions {
			if n, err := strconv.Atoi(strings.TrimPrefix(x.VersionID, "v")); err == nil && n > next {
				next = n
			}
		}
		v = PolicyVersion{VersionID: fmt.Sprintf("v%d", next+1), Document: doc, CreateDate: e.now()}
		p.Versions = append(p.Versions, v)
		if setAsDefault {
			setDefaultVersion(p, v.VersionID)
			v.IsDefaultVersion = true
		}
		p.UpdateDate = e.now()
		return kv.PutJSON(tx, bucketPolicies, arn, p)
	})
}

func setDefaultVersion(p *ManagedPolicy, id string) bool {
	found := false
	for i := range p.Versions {
		p.Versions[i].IsDefaultVersion = p.Versions[i].VersionID == id
		found = found || p.Versions[i].IsDefaultVersion
	}
	if found {
		p.DefaultVersionID = id
	}
	return found
}

// GetPolicyVersion returns one version of a managed policy.
func (e *Engine) GetPolicyVersion(arn, versionID string) (*PolicyVersion, error) {
	p, err := e.GetPolicy(arn)
	if err != nil {
		return nil, err
	}
	for _, v := range p.Versions {
		if v.VersionID == versionID {
			return &v, nil
		}
	}
	return nil, errNoSuchEntity("Policy %s version %s does not exist or is not attachable.", arn, versionID)
}

// ListPolicyVersions lists the versions of a managed policy.
func (e *Engine) ListPolicyVersions(arn string) ([]PolicyVersion, error) {
	p, err := e.GetPolicy(arn)
	if err != nil {
		return nil, err
	}
	versions := append([]PolicyVersion{}, p.Versions...)
	sort.Slice(versions, func(i, j int) bool { return versions[i].CreateDate.After(versions[j].CreateDate) })
	return versions, nil
}

// SetDefaultPolicyVersion makes versionID the default version.
func (e *Engine) SetDefaultPolicyVersion(arn, versionID string) error {
	if e.isAWSManagedARN(arn) {
		return errInvalidInput("AWS managed policies cannot be modified.")
	}
	return e.store.Update(func(tx kv.Tx) error {
		p, err := e.loadManagedPolicy(tx, arn)
		if err != nil {
			return err
		}
		if !setDefaultVersion(p, versionID) {
			return errNoSuchEntity("Policy %s version %s does not exist or is not attachable.", arn, versionID)
		}
		p.UpdateDate = e.now()
		return kv.PutJSON(tx, bucketPolicies, arn, p)
	})
}

// DeletePolicyVersion deletes a non-default version.
func (e *Engine) DeletePolicyVersion(arn, versionID string) error {
	if e.isAWSManagedARN(arn) {
		return errInvalidInput("AWS managed policies cannot be modified.")
	}
	return e.store.Update(func(tx kv.Tx) error {
		p, err := e.loadManagedPolicy(tx, arn)
		if err != nil {
			return err
		}
		if p.DefaultVersionID == versionID {
			return errDeleteConflict("Cannot delete the default version of a policy.")
		}
		out := p.Versions[:0]
		found := false
		for _, v := range p.Versions {
			if v.VersionID == versionID {
				found = true
				continue
			}
			out = append(out, v)
		}
		if !found {
			return errNoSuchEntity("Policy %s version %s does not exist or is not attachable.", arn, versionID)
		}
		p.Versions = out
		return kv.PutJSON(tx, bucketPolicies, arn, p)
	})
}

// TagPolicy adds tags to a customer managed policy.
func (e *Engine) TagPolicy(arn string, tags []Tag) error {
	return e.updatePolicy(arn, func(p *ManagedPolicy) (err error) {
		p.Tags, err = mergeTags(p.Tags, tags)
		return err
	})
}

// UntagPolicy removes tags from a customer managed policy.
func (e *Engine) UntagPolicy(arn string, keys []string) error {
	return e.updatePolicy(arn, func(p *ManagedPolicy) error {
		p.Tags = removeTags(p.Tags, keys)
		return nil
	})
}

func (e *Engine) updatePolicy(arn string, fn func(*ManagedPolicy) error) error {
	if e.isAWSManagedARN(arn) {
		return errInvalidInput("AWS managed policies cannot be modified.")
	}
	return e.store.Update(func(tx kv.Tx) error {
		p, err := e.loadManagedPolicy(tx, arn)
		if err != nil {
			return err
		}
		if err := fn(p); err != nil {
			return err
		}
		return kv.PutJSON(tx, bucketPolicies, arn, p)
	})
}

// ---------------------------------------------------------------------------
// Attaching managed policies
// ---------------------------------------------------------------------------

// AttachPolicy attaches a managed policy to a user, group or role.
func (e *Engine) AttachPolicy(kind, name, arn string) error {
	return e.store.Update(func(tx kv.Tx) error {
		if _, err := e.loadManagedPolicy(tx, arn); err != nil {
			return err
		}
		return e.mutateHolder(tx, kind, name, func(h *PolicyHolder) error {
			if containsFold(h.AttachedPolicies, arn) {
				return nil
			}
			if len(h.AttachedPolicies) >= MaxAttachedPolicies {
				return errLimitExceeded("Cannot exceed quota for PoliciesPerEntity: %d", MaxAttachedPolicies)
			}
			h.AttachedPolicies = append(h.AttachedPolicies, arn)
			return nil
		})
	})
}

// DetachPolicy detaches a managed policy.
func (e *Engine) DetachPolicy(kind, name, arn string) error {
	return e.store.Update(func(tx kv.Tx) error {
		return e.mutateHolder(tx, kind, name, func(h *PolicyHolder) error {
			var found bool
			if h.AttachedPolicies, found = removeFold(h.AttachedPolicies, arn); !found {
				return errNoSuchEntity("Policy %s was not found.", arn)
			}
			return nil
		})
	})
}

// AttachedPolicy is an entry of ListAttached*Policies.
type AttachedPolicy struct {
	PolicyName string
	PolicyArn  string
}

// ListAttachedPolicies lists the managed policies attached to an entity.
func (e *Engine) ListAttachedPolicies(kind, name, pathPrefix string, p Page) ([]AttachedPolicy, string, error) {
	var out []AttachedPolicy
	if err := e.store.View(func(r kv.Reader) error {
		h, err := loadHolder(r, kind, name)
		if err != nil {
			return err
		}
		for _, arn := range h.AttachedPolicies {
			mp, err := e.loadManagedPolicy(r, arn)
			if err != nil {
				continue
			}
			if pathPrefix != "" && !strings.HasPrefix(mp.Path, pathPrefix) {
				continue
			}
			out = append(out, AttachedPolicy{PolicyName: mp.PolicyName, PolicyArn: mp.Arn})
		}
		return nil
	}); err != nil {
		return nil, "", err
	}
	return paginate(out, p)
}

// PolicyEntities are the entities a managed policy is attached to.
type PolicyEntities struct {
	Users  []*User
	Groups []*Group
	Roles  []*Role
}

// ListEntitiesForPolicy lists the users, groups and roles a policy is attached to.
func (e *Engine) ListEntitiesForPolicy(arn string) (*PolicyEntities, error) {
	out := &PolicyEntities{}
	err := e.store.View(func(r kv.Reader) error {
		if _, err := e.loadManagedPolicy(r, arn); err != nil {
			return err
		}
		// Only the entities that attach the policy are decoded: the holders
		// are streamed and the ones without it are skipped without being
		// kept.
		if err := kv.ScanJSON[User](r, bucketUsers, "", func(_ string, u *User) error {
			if containsFold(u.AttachedPolicies, arn) {
				out.Users = append(out.Users, u)
			}
			return nil
		}); err != nil {
			return err
		}
		if err := kv.ScanJSON[Group](r, bucketGroups, "", func(_ string, g *Group) error {
			if containsFold(g.AttachedPolicies, arn) {
				out.Groups = append(out.Groups, g)
			}
			return nil
		}); err != nil {
			return err
		}
		return kv.ScanJSON[Role](r, bucketRoles, "", func(_ string, role *Role) error {
			if containsFold(role.AttachedPolicies, arn) {
				out.Roles = append(out.Roles, role)
			}
			return nil
		})
	})
	return out, err
}

// ---------------------------------------------------------------------------
// Inline policies
// ---------------------------------------------------------------------------

// PutInlinePolicy creates or replaces an inline policy.
func (e *Engine) PutInlinePolicy(kind, name, policyName, doc string) error {
	if err := validateName("policyName", policyName, 128); err != nil {
		return err
	}
	if err := validatePolicy(doc, iampolicy.IdentityPolicy); err != nil {
		return err
	}
	return e.store.Update(func(tx kv.Tx) error {
		return e.mutateHolder(tx, kind, name, func(h *PolicyHolder) error {
			if h.InlinePolicies == nil {
				h.InlinePolicies = map[string]string{}
			}
			for existing := range h.InlinePolicies {
				if strings.EqualFold(existing, policyName) {
					delete(h.InlinePolicies, existing)
				}
			}
			h.InlinePolicies[policyName] = doc
			return nil
		})
	})
}

// GetInlinePolicy returns an inline policy document.
func (e *Engine) GetInlinePolicy(kind, name, policyName string) (string, error) {
	var doc string
	err := e.store.View(func(r kv.Reader) error {
		h, err := loadHolder(r, kind, name)
		if err != nil {
			return err
		}
		for k, v := range h.InlinePolicies {
			if strings.EqualFold(k, policyName) {
				doc = v
				return nil
			}
		}
		return errNoSuchEntity("The %s policy with name %s cannot be found.", kind, policyName)
	})
	return doc, err
}

// DeleteInlinePolicy deletes an inline policy.
func (e *Engine) DeleteInlinePolicy(kind, name, policyName string) error {
	return e.store.Update(func(tx kv.Tx) error {
		return e.mutateHolder(tx, kind, name, func(h *PolicyHolder) error {
			for k := range h.InlinePolicies {
				if strings.EqualFold(k, policyName) {
					delete(h.InlinePolicies, k)
					return nil
				}
			}
			return errNoSuchEntity("The %s policy with name %s cannot be found.", kind, policyName)
		})
	})
}

// ListInlinePolicies lists the inline policy names of an entity.
func (e *Engine) ListInlinePolicies(kind, name string, p Page) ([]string, string, error) {
	var names []string
	if err := e.store.View(func(r kv.Reader) error {
		h, err := loadHolder(r, kind, name)
		if err != nil {
			return err
		}
		names = sortedKeys(h.InlinePolicies)
		return nil
	}); err != nil {
		return nil, "", err
	}
	return paginate(names, p)
}

// EncodeDocument URL-encodes a policy document, the way IAM returns
// documents in its Query API responses.
func EncodeDocument(doc string) string {
	return strings.ReplaceAll(url.QueryEscape(doc), "+", "%20")
}

func parseResourcePolicy(doc string) (*iampolicy.Document, error) {
	d, err := iampolicy.Parse(doc, iampolicy.ResourcePolicy)
	if err != nil {
		return nil, errMalformedPolicy(err.Error())
	}
	return d, nil
}
