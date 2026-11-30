package ecr

import "time"

// Repository is a Docker/OCI image repository.
type Repository struct {
	RepositoryName      string    `json:"repositoryName"`
	RepositoryArn       string    `json:"repositoryArn"`
	RegistryID          string    `json:"registryId"`
	RepositoryURI       string    `json:"repositoryUri"`
	CreatedAt           time.Time `json:"createdAt"`
	ImageTagMutability  string    `json:"imageTagMutability"`
	ScanOnPush          bool      `json:"scanOnPush"`
	EncryptionType      string    `json:"encryptionType"`
	EncryptionKMSKey    string    `json:"encryptionKmsKey,omitempty"`
	ImageCount          int       `json:"imageCount"`
}

// Image is one pushed image manifest (identified by digest, referenced by
// tags).
type Image struct {
	RepositoryName string    `json:"repositoryName"`
	RegistryID     string    `json:"registryId"`
	ImageDigest    string    `json:"imageDigest"`
	ImageTag       string    `json:"imageTag,omitempty"` // one of the tags (ListImages)
	ImageTags      []string  `json:"imageTags,omitempty"`
	ImageManifest  string    `json:"imageManifest"`
	MediaType      string    `json:"mediaType"`
	ImageSizeBytes int64     `json:"imageSizeBytes"`
	ImagePushedAt  time.Time `json:"imagePushedAt"`
	LastPulledAt   time.Time `json:"lastPulledAt,omitempty"`
	// PullThrough is set when the image was fetched by the pull-through cache.
	PullThrough string `json:"pullThrough,omitempty"`
}

// Upload is an in-progress blob upload session.
type Upload struct {
	ID         string    `json:"id"`
	Repository string    `json:"repository"`
	Parts      []Part    `json:"parts"`
	CreatedAt  time.Time `json:"createdAt"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

// Part is one chunk of a chunked upload.
type Part struct {
	RangeStart int64     `json:"rangeStart"`
	RangeEnd   int64     `json:"rangeEnd"`
	LastModified time.Time `json:"lastModified"`
}

// Scan is the stored state of an image scan (no real scanner: COMPLETE with
// empty findings).
type Scan struct {
	RepositoryName string    `json:"repositoryName"`
	ImageDigest    string    `json:"imageDigest"`
	ImageTag       string    `json:"imageTag,omitempty"`
	Status         string    `json:"status"`
	StartedAt      time.Time `json:"startedAt"`
	CompletedAt    time.Time `json:"completedAt,omitempty"`
	Findings       []Finding `json:"findings"`
}

// Finding is one scan finding (always empty in this implementation).
type Finding struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Severity    string `json:"severity"`
}

// LifecyclePreview is the result of evaluating a lifecycle policy without
// applying it.
type LifecyclePreview struct {
	ID             string    `json:"id"`
	RepositoryName string    `json:"repositoryName"`
	Status         string    `json:"status"`
	Rules          []PreviewRule `json:"rules"`
	NextToken      string    `json:"nextToken,omitempty"`
	CreatedAt      time.Time `json:"createdAt"`
}

// PreviewRule is the evaluation of one lifecycle rule in a preview.
type PreviewRule struct {
	RuleID          string         `json:"ruleId"`
	Action          PreviewAction   `json:"action"`
	ImageReferences []ImageRef     `json:"imageReferences"`
	Applied         bool           `json:"applied"`
}

// PreviewAction is the action a preview rule would take.
type PreviewAction struct {
	Type string `json:"type"`
}

// ImageRef identifies an image a preview rule would expire.
type ImageRef struct {
	ImageDigest string `json:"imageDigest"`
	ImageTags   []string `json:"imageTags"`
	ImagePushedAt time.Time `json:"imagePushedAt"`
}

// PullThroughRule is one pull-through cache rule.
type PullThroughRule struct {
	ECRRepositoryPrefix string    `json:"ecrRepositoryPrefix"`
	UpstreamRegistryURL string   `json:"upstreamRegistryUrl"`
	CredentialARN       string    `json:"credentialArn,omitempty"`
	CreatedAt           time.Time `json:"createdAt"`
	UpdatedAt           time.Time `json:"updatedAt"`
	UpstreamRepository   string  `json:"upstreamRepository,omitempty"` // upstream repo alias (ecr-public)
}

// RegistrySettings are the registry-level settings.
type RegistrySettings struct {
	RegistryID            string `json:"registryId"`
	RegistryArn           string `json:"registryArn"`
	ScanType              string `json:"scanType"`
	ScanRules             []ScanRule `json:"scanRules"`
	ReplicationConfig     string `json:"replicationConfig,omitempty"` // JSON document, stored only
	Policy                string `json:"policy,omitempty"`            // registry policy JSON
	EncryptionType        string `json:"encryptionType"`
	EncryptionKMSKey      string `json:"encryptionKmsKey,omitempty"`
}

// ScanRule is one registry scan-on-push rule.
type ScanRule struct {
	ScanFrequency string `json:"scanFrequency"`
	RepositoryFilters []Filter `json:"repositoryFilters"`
}

// Filter is a repository filter of a scan rule.
type Filter struct {
	Filter string `json:"filter"`
	FilterType string `json:"filterType"`
}

// Tag mutability values.
const (
	TagMutable   = "MUTABLE"
	TagImmutable = "IMMUTABLE"
)

// Scan status values.
const (
	ScanInProgress = "IN_PROGRESS"
	ScanComplete    = "COMPLETE"
	ScanFailed      = "FAILED"
)

// Lifecycle preview status values.
const (
	PreviewComplete = "COMPLETE"
	PreviewExpired  = "EXPIRED"
	PreviewFailed   = "FAILED"
)

// Scan frequency values.
const (
	ScanFrequencyScanOnPush = "SCAN_ON_PUSH"
	ScanFrequencyContinuous = "CONTINUOUS"
)
