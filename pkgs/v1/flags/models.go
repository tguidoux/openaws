package flags

import (
	"encoding/json"
	"math"
	"time"
)

// Time is a timestamp encoded as an ISO 8601 string with milliseconds, the
// AppConfig wire format (timestampFormat: iso8601).
type Time struct{ time.Time }

// NewTime wraps t, truncated to milliseconds.
func NewTime(t time.Time) *Time { return &Time{t.UTC().Truncate(time.Millisecond)} }

const isoMillis = "2006-01-02T15:04:05.000Z07:00"

// MarshalJSON implements json.Marshaler.
func (t Time) MarshalJSON() ([]byte, error) {
	return json.Marshal(t.UTC().Format(isoMillis))
}

// UnmarshalJSON implements json.Unmarshaler. It also accepts epoch seconds.
func (t *Time) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		parsed, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return err
		}
		t.Time = parsed.UTC()
		return nil
	}
	var f float64
	if err := json.Unmarshal(data, &f); err != nil {
		return err
	}
	sec, frac := math.Modf(f)
	t.Time = time.Unix(int64(sec), int64(math.Round(frac*1000))*int64(time.Millisecond)).UTC()
	return nil
}

// Application is an AppConfig application: a namespace for environments
// and configuration profiles.
type Application struct {
	Id          string `json:"Id"`
	Name        string `json:"Name"`
	Description string `json:"Description,omitempty"`
}

// Monitor is a CloudWatch alarm watched during deployments. OpenFlags stores
// monitors for compatibility but never triggers rollbacks from them.
type Monitor struct {
	AlarmArn     string `json:"AlarmArn"`
	AlarmRoleArn string `json:"AlarmRoleArn,omitempty"`
}

// Environment states.
const (
	EnvReadyForDeployment = "READY_FOR_DEPLOYMENT"
	EnvDeploying          = "DEPLOYING"
	EnvRollingBack        = "ROLLING_BACK"
	EnvRolledBack         = "ROLLED_BACK"
	EnvReverted           = "REVERTED"
)

// Environment is a deployment target of an application (dev, staging, prod).
type Environment struct {
	ApplicationId string    `json:"ApplicationId"`
	Id            string    `json:"Id"`
	Name          string    `json:"Name"`
	Description   string    `json:"Description,omitempty"`
	State         string    `json:"State"`
	Monitors      []Monitor `json:"Monitors,omitempty"`
}

// Validator validates configuration content before it is stored or deployed.
type Validator struct {
	// Type is JSON_SCHEMA (LAMBDA is not supported by OpenFlags).
	Type    string `json:"Type"`
	Content string `json:"Content"`
}

// LocationHosted is the LocationUri of profiles stored in OpenFlags.
const LocationHosted = "hosted"

// ConfigurationProfile describes a configuration (feature flags or freeform).
type ConfigurationProfile struct {
	ApplicationId    string      `json:"ApplicationId"`
	Id               string      `json:"Id"`
	Name             string      `json:"Name"`
	Description      string      `json:"Description,omitempty"`
	LocationUri      string      `json:"LocationUri"`
	RetrievalRoleArn string      `json:"RetrievalRoleArn,omitempty"`
	Validators       []Validator `json:"Validators,omitempty"`
	Type             string      `json:"Type"`
	KmsKeyIdentifier string      `json:"KmsKeyIdentifier,omitempty"`
}

// HostedConfigurationVersion is an immutable version of a profile's content.
type HostedConfigurationVersion struct {
	ApplicationId          string `json:"ApplicationId"`
	ConfigurationProfileId string `json:"ConfigurationProfileId"`
	VersionNumber          int    `json:"VersionNumber"`
	Description            string `json:"Description,omitempty"`
	Content                []byte `json:"Content"`
	ContentType            string `json:"ContentType"`
	VersionLabel           string `json:"VersionLabel,omitempty"`
	CreatedAt              *Time  `json:"CreatedAt,omitempty"`
	CreatedBy              string `json:"CreatedBy,omitempty"`
}

// Growth types of deployment strategies.
const (
	GrowthLinear      = "LINEAR"
	GrowthExponential = "EXPONENTIAL"
)

// DeploymentStrategy controls how fast a deployment reaches 100% of clients.
type DeploymentStrategy struct {
	Id                          string  `json:"Id"`
	Name                        string  `json:"Name"`
	Description                 string  `json:"Description,omitempty"`
	DeploymentDurationInMinutes int     `json:"DeploymentDurationInMinutes"`
	GrowthType                  string  `json:"GrowthType"`
	GrowthFactor                float64 `json:"GrowthFactor"`
	FinalBakeTimeInMinutes      int     `json:"FinalBakeTimeInMinutes"`
	ReplicateTo                 string  `json:"ReplicateTo"`
}

// Deployment states.
const (
	DeploymentBaking     = "BAKING"
	DeploymentValidating = "VALIDATING"
	DeploymentDeploying  = "DEPLOYING"
	DeploymentComplete   = "COMPLETE"
	DeploymentRollingBk  = "ROLLING_BACK"
	DeploymentRolledBack = "ROLLED_BACK"
	DeploymentReverted   = "REVERTED"
)

// Deployment event types.
const (
	EventDeploymentStarted   = "DEPLOYMENT_STARTED"
	EventPercentageUpdated   = "PERCENTAGE_UPDATED"
	EventBakeTimeStarted     = "BAKE_TIME_STARTED"
	EventDeploymentCompleted = "DEPLOYMENT_COMPLETED"
	EventRollbackStarted     = "ROLLBACK_STARTED"
	EventRollbackCompleted   = "ROLLBACK_COMPLETED"
	EventRevertCompleted     = "REVERT_COMPLETED"
)

// DeploymentEvent is one entry of a deployment's event log.
type DeploymentEvent struct {
	EventType   string `json:"EventType"`
	TriggeredBy string `json:"TriggeredBy"`
	Description string `json:"Description"`
	OccurredAt  *Time  `json:"OccurredAt"`
}

// Deployment rolls a configuration version out to an environment.
type Deployment struct {
	ApplicationId               string            `json:"ApplicationId"`
	EnvironmentId               string            `json:"EnvironmentId"`
	DeploymentStrategyId        string            `json:"DeploymentStrategyId"`
	ConfigurationProfileId      string            `json:"ConfigurationProfileId"`
	DeploymentNumber            int               `json:"DeploymentNumber"`
	ConfigurationName           string            `json:"ConfigurationName"`
	ConfigurationLocationUri    string            `json:"ConfigurationLocationUri"`
	ConfigurationVersion        string            `json:"ConfigurationVersion"`
	Description                 string            `json:"Description,omitempty"`
	DeploymentDurationInMinutes int               `json:"DeploymentDurationInMinutes"`
	GrowthType                  string            `json:"GrowthType"`
	GrowthFactor                float64           `json:"GrowthFactor"`
	FinalBakeTimeInMinutes      int               `json:"FinalBakeTimeInMinutes"`
	State                       string            `json:"State"`
	EventLog                    []DeploymentEvent `json:"EventLog"`
	PercentageComplete          float64           `json:"PercentageComplete"`
	StartedAt                   *Time             `json:"StartedAt,omitempty"`
	CompletedAt                 *Time             `json:"CompletedAt,omitempty"`
	VersionLabel                string            `json:"VersionLabel,omitempty"`
}

// Active (deployed) configuration of a profile in an environment.
type activeConfig struct {
	// StableVersion is served to every client once a deployment completes
	// (0 = nothing deployed yet).
	StableVersion int `json:"stableVersion"`
	// TargetVersion is being rolled out by DeploymentNumber.
	TargetVersion    int `json:"targetVersion"`
	DeploymentNumber int `json:"deploymentNumber"`
}

// SDKKey grants unauthenticated read access to the evaluated-flag payload
// of one profile in one environment (for browsers and mobile apps). Only the
// SHA-256 hash of the key is stored.
type SDKKey struct {
	ID                     string `json:"id"`
	Hash                   string `json:"hash"`
	Prefix                 string `json:"prefix"`
	Description            string `json:"description,omitempty"`
	ApplicationId          string `json:"applicationId"`
	EnvironmentId          string `json:"environmentId"`
	ConfigurationProfileId string `json:"configurationProfileId"`
	CreatedAt              *Time  `json:"createdAt"`
	CreatedBy              string `json:"createdBy,omitempty"`
}

// AuditEvent records one change made through the API or the UI.
type AuditEvent struct {
	ID            string `json:"id"`
	Time          *Time  `json:"time"`
	Actor         string `json:"actor"`
	Action        string `json:"action"`
	ResourceType  string `json:"resourceType"`
	ResourceID    string `json:"resourceId"`
	ApplicationId string `json:"applicationId,omitempty"`
	Summary       string `json:"summary"`
	Details       string `json:"details,omitempty"`
}
