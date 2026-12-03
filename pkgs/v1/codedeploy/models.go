package codedeploy

import (
	"encoding/json"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/fxamacker/cbor/v2"
)

// Time is a timestamp encoded as an epoch-seconds float, the CodeDeploy wire
// format (timestampFormat: unixTimestamp).
type Time struct{ time.Time }

// NewTime wraps t, truncated to milliseconds.
func NewTime(t time.Time) *Time { return &Time{t.UTC().Truncate(time.Millisecond)} }

// MarshalJSON implements json.Marshaler.
func (t Time) MarshalJSON() ([]byte, error) {
	return json.Marshal(float64(t.UnixMilli()) / 1000)
}

// MarshalCBOR writes a tag 1 epoch time (double seconds), as Smithy RPCv2
// CBOR requires.
func (t Time) MarshalCBOR() ([]byte, error) {
	return cbor.Marshal(cbor.Tag{Number: 1, Content: float64(t.UnixMilli()) / 1000})
}

// UnmarshalJSON implements json.Unmarshaler. It also accepts ISO 8601 strings.
func (t *Time) UnmarshalJSON(data []byte) error {
	var f float64
	if err := json.Unmarshal(data, &f); err == nil {
		sec, frac := math.Modf(f)
		t.Time = time.Unix(int64(sec), int64(math.Round(frac*1000))*int64(time.Millisecond)).UTC()
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	parsed, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return err
	}
	t.Time = parsed.UTC()
	return nil
}

// Tags is a tag set. It decodes the AWS list of {Key, Value} (or a JSON
// object, for older OpenCodeDeploy clients); List encodes the AWS list.
type Tags map[string]string

// tag is one AWS tag.
type tag struct {
	Key   string `json:"Key"`
	Value string `json:"Value"`
}

// UnmarshalJSON implements json.Unmarshaler.
func (t *Tags) UnmarshalJSON(data []byte) error {
	var list []tag
	if err := json.Unmarshal(data, &list); err == nil {
		out := make(Tags, len(list))
		for _, kv := range list {
			out[kv.Key] = kv.Value
		}
		*t = out
		return nil
	}
	var m map[string]string
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	*t = m
	return nil
}

// List returns the tags as the sorted AWS {Key, Value} list.
func (t Tags) List() []map[string]string {
	keys := make([]string, 0, len(t))
	for k := range t {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]map[string]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, map[string]string{"Key": k, "Value": t[k]})
	}
	return out
}

// Application states.
const (
	AppReady   = "Ready"
	AppCreated = "Created"
)

// Application is a CodeDeploy application: a name that groups deployment
// groups and deployment configurations.
type Application struct {
	ApplicationId   string            `json:"applicationId"`
	ApplicationName string            `json:"applicationName"`
	Description     string            `json:"description,omitempty"`
	CreatedAt       *Time             `json:"createdAt"`
	LinkedToGitHub  bool              `json:"linkedToGitHub"`
	GitHubAccount   string            `json:"gitHubAccount,omitempty"`
	Tags            map[string]string `json:"tags,omitempty"`
}

// DeploymentGroup is a deployment target of an application: a group of
// instances (identified by tags or EC2 Auto Scaling groups) plus the
// deployment configuration and alarm behavior.
type DeploymentGroup struct {
	ApplicationName      string              `json:"applicationName"`
	DeploymentGroupId    string              `json:"deploymentGroupId"`
	DeploymentGroupName  string              `json:"deploymentGroupName"`
	DeploymentConfigName string              `json:"deploymentConfigName"`
	ServiceRoleArn       string              `json:"serviceRoleArn,omitempty"`
	Description          string              `json:"description,omitempty"`
	EC2TagFilters        []EC2TagFilter      `json:"ec2TagFilters,omitempty"`
	OnPremisesTags       []TagFilter         `json:"onPremisesInstanceTagFilters,omitempty"`
	AutoScalingGroups    []AutoScalingGroup  `json:"autoScalingGroups,omitempty"`
	AlarmConfiguration   *AlarmConfiguration `json:"alarmConfiguration,omitempty"`
	TriggerConfiguration *TriggerConfig      `json:"triggerConfiguration,omitempty"`
	// AutoRollbackConfiguration is the default rollback behavior of the
	// group's deployments (a deployment can override it).
	AutoRollbackConfiguration *AutoRollbackConfiguration `json:"autoRollbackConfiguration,omitempty"`
	// BlueGreenDeploymentConfiguration carries the deploymentReadyOption that
	// OpenCodeDeploy also honors for in-place deployments as an approval gate.
	BlueGreenDeploymentConfiguration *BlueGreenDeploymentConfiguration `json:"blueGreenDeploymentConfiguration,omitempty"`
	// OutdatedInstancesStrategy is UPDATE (the AWS default) or IGNORE; groups
	// stored before it existed read as UPDATE.
	OutdatedInstancesStrategy string `json:"outdatedInstancesStrategy"`
	TerminationHookEnabled    bool   `json:"terminationHookEnabled"`
}

// Outdated instances strategies (DeploymentGroup.OutdatedInstancesStrategy).
const (
	OutdatedInstancesUpdate = "UPDATE"
	OutdatedInstancesIgnore = "IGNORE"
)

// BlueGreenDeploymentConfiguration is the blue/green settings of a deployment
// group. OpenCodeDeploy only uses DeploymentReadyOption.
type BlueGreenDeploymentConfiguration struct {
	DeploymentReadyOption *DeploymentReadyOption `json:"deploymentReadyOption,omitempty"`
}

// Deployment ready actions (DeploymentReadyOption.ActionOnTimeout).
const (
	ReadyActionContinue = "CONTINUE_DEPLOYMENT"
	ReadyActionStop     = "STOP_DEPLOYMENT"
)

// DeploymentReadyOption controls the wait before a deployment starts. With
// ActionOnTimeout STOP_DEPLOYMENT, deployments stay Ready until
// ContinueDeployment is called, and are stopped after WaitTimeInMinutes.
type DeploymentReadyOption struct {
	ActionOnTimeout   string `json:"actionOnTimeout,omitempty"`
	WaitTimeInMinutes int    `json:"waitTimeInMinutes,omitempty"`
}

// gated reports whether deployments must wait for ContinueDeployment.
func (o *DeploymentReadyOption) gated() bool {
	return o != nil && o.ActionOnTimeout == ReadyActionStop
}

// EC2TagFilter selects instances by EC2 tag, key only or all instances.
type EC2TagFilter struct {
	Key   string `json:"Key,omitempty"`
	Value string `json:"Value,omitempty"`
	Type  string `json:"Type,omitempty"` // KEY_AND_VALUE | KEY_ONLY | ""
}

// TagFilter selects on-premises instances by tag.
type TagFilter struct {
	Key   string `json:"Key,omitempty"`
	Value string `json:"Value,omitempty"`
	Type  string `json:"Type,omitempty"`
}

// AutoScalingGroup is an EC2 Auto Scaling group name and its hook status.
type AutoScalingGroup struct {
	Name string `json:"name"`
	Hook string `json:"hook,omitempty"`
}

// AlarmConfiguration controls CloudWatch alarm monitoring of deployments.
type AlarmConfiguration struct {
	Enabled                    bool     `json:"enabled"`
	IgnoredPublishAlarms       []string `json:"ignoredPublishAlarms,omitempty"`
	Alarms                     []Alarm  `json:"alarms"`
	EnablePolling              bool     `json:"enablePolling,omitempty"`
	AlarmPollingIntervalSecond int      `json:"alarmPollingIntervalSecond,omitempty"`
}

// Alarm is one CloudWatch alarm name.
type Alarm struct {
	Name string `json:"name"`
}

// TriggerConfig is a lifecycle-event notification configuration.
type TriggerConfig struct {
	TriggerName    string   `json:"triggerName"`
	TriggerEvents  []string `json:"triggerEvents"`
	TargetArn      string   `json:"targetArn"`
	TriggerType    string   `json:"triggerType"` // Sns / CloudWatch / CloudWatchLog
	TriggerContent string   `json:"triggerContent,omitempty"`
}

// DeploymentConfig is a deployment configuration: the rules (minimum healthy
// hosts) and traffic-routing shape of a deployment.
type DeploymentConfig struct {
	DeploymentConfigId   string                `json:"deploymentConfigId"`
	DeploymentConfigName string                `json:"deploymentConfigName"`
	Description          string                `json:"description,omitempty"`
	CreateTime           *Time                 `json:"createTime,omitempty"`
	IsDefault            bool                  `json:"isDefault,omitempty"`
	ComputePlatform      string                `json:"computePlatform,omitempty"`
	MinimumHealthyHosts  *MinimumHealthyHosts  `json:"minimumHealthyHosts,omitempty"`
	TrafficRoutingConfig *TrafficRoutingConfig `json:"trafficRoutingConfig,omitempty"`
}

// MinimumHealthyHosts is the Type/Value pair of a deployment configuration.
type MinimumHealthyHosts struct {
	Type  string `json:"type"` // HOST_COUNT | FLEET_PERCENT
	Value int    `json:"value"`
}

// TrafficRoutingConfig is the traffic shifting shape of a deployment
// configuration (CodeDeployDefault.ECSCanary10Percent5Minutes, ...).
type TrafficRoutingConfig struct {
	Type            string `json:"type"` // TimeBasedCanary | TimeBasedLinear | AllAtOnce
	TimeBasedCanary struct {
		CanaryInterval int            `json:"canaryInterval,omitempty"`
		CanarySize     *TrafficWeight `json:"canarySize,omitempty"`
	} `json:"timeBasedCanary,omitempty"`
	TimeBasedLinear struct {
		LinearInterval int            `json:"linearInterval,omitempty"`
		LinearSize     *TrafficWeight `json:"linearSize,omitempty"`
	} `json:"timeBasedLinear,omitempty"`
}

// TrafficWeight is a percentage of traffic.
type TrafficWeight struct {
	Type  string `json:"type"` // FLEET_PERCENT
	Value int    `json:"value"`
}

// Deployment states.
const (
	DeploymentCreated    = "Created"
	DeploymentQueued     = "Queued"
	DeploymentInProgress = "InProgress"
	DeploymentSucceeded  = "Succeeded"
	DeploymentFailed     = "Failed"
	DeploymentStopped    = "Stopped"
	DeploymentReady      = "Ready"
)

// Revision is an application revision: a bundle description (in OpenCodeDeploy
// a plain JSON document) plus its location.
type Revision struct {
	RevisionType   string          `json:"revisionType"` // S3 | GitHub | String | AppSpecContent
	S3Location     *S3Location     `json:"s3Location,omitempty"`
	GitHubLocation *GitHubLocation `json:"gitHubLocation,omitempty"`
	String         *StringLocation `json:"string,omitempty"`
	AppSpecContent *AppSpecContent `json:"appSpecContent,omitempty"`
}

// S3Location is an S3 revision location.
type S3Location struct {
	Bucket     string `json:"bucket,omitempty"`
	Key        string `json:"key,omitempty"`
	BundleType string `json:"bundleType,omitempty"`
	Version    string `json:"version,omitempty"`
	ETag       string `json:"eTag,omitempty"`
}

// GitHubLocation is a GitHub revision location.
type GitHubLocation struct {
	Repository string `json:"repository,omitempty"`
	CommitId   string `json:"commitId,omitempty"`
	Account    string `json:"account,omitempty"`
}

// StringLocation is a string revision location.
type StringLocation struct {
	Content string `json:"content,omitempty"`
	Sha256  string `json:"sha256,omitempty"`
}

// AppSpecContent is an inline application specification.
type AppSpecContent struct {
	Content string `json:"content,omitempty"`
	Sha256  string `json:"sha256,omitempty"`
}

// RevisionLocation is the wire shape of a revision (RevisionInfo.Location).
type RevisionLocation struct {
	RevisionType   string          `json:"revisionType,omitempty"`
	S3Location     *S3Location     `json:"s3Location,omitempty"`
	GitHubLocation *GitHubLocation `json:"gitHubLocation,omitempty"`
	String         *StringLocation `json:"string,omitempty"`
	AppSpecContent *AppSpecContent `json:"appSpecContent,omitempty"`
}

// RevisionInfo is a registered revision with its metadata.
type RevisionInfo struct {
	RevisionLocation RevisionLocation `json:"revisionLocation"`
	Description      string           `json:"description,omitempty"`
	RegisterTime     *Time            `json:"registerTime,omitempty"`
	FirstSeenTime    *Time            `json:"firstSeenTime,omitempty"`
	DeploymentIds    []string         `json:"deploymentIds,omitempty"`
	IgnoredAccounts  []string         `json:"ignoredAccounts,omitempty"`
	Origin           string           `json:"origin,omitempty"`
}

// Deployment is one deployment of a revision to a deployment group.
type Deployment struct {
	DeploymentId                  string                     `json:"deploymentId"`
	ApplicationName               string                     `json:"applicationName"`
	DeploymentGroupName           string                     `json:"deploymentGroupName"`
	DeploymentConfigName          string                     `json:"deploymentConfigName"`
	Creator                       string                     `json:"creator,omitempty"`
	DeploymentType                string                     `json:"deploymentType,omitempty"`
	Revision                      *Revision                  `json:"revision,omitempty"`
	Status                        string                     `json:"status"`
	StatusReason                  string                     `json:"statusReason,omitempty"`
	CreateTime                    *Time                      `json:"createTime"`
	StartTime                     *Time                      `json:"startTime,omitempty"`
	CompleteTime                  *Time                      `json:"completeTime,omitempty"`
	InstanceTerminationWait       bool                       `json:"instanceTerminationWait,omitempty"`
	ErrorInformation              *ErrorInformation          `json:"errorInformation,omitempty"`
	DeploymentStyle               *DeploymentStyle           `json:"deploymentStyle,omitempty"`
	Description                   string                     `json:"description,omitempty"`
	IgnoreApplicationStopFailures bool                       `json:"ignoreApplicationStopFailures,omitempty"`
	FileExistsBehavior            string                     `json:"fileExistsBehavior,omitempty"`
	TargetInstances               *TargetInstances           `json:"targetInstances,omitempty"`
	RollbackInfo                  *RollbackInfo              `json:"rollbackInfo,omitempty"`
	AutoRollbackConfiguration     *AutoRollbackConfiguration `json:"autoRollbackConfiguration,omitempty"`
	UpdateOutdatedInstancesOnly   bool                       `json:"updateOutdatedInstancesOnly,omitempty"`
	DeploymentStatusMessages      []string                   `json:"deploymentStatusMessages,omitempty"`

	// openaws extensions (ignored by AWS SDKs).

	// CreatedBy is the principal that created the deployment (IAM ARN, or
	// access key of the local credential store); empty when unknown.
	CreatedBy string `json:"createdBy,omitempty"`
	// ReadyUntil is when a Ready deployment not approved by then stops (nil:
	// no limit, or not waiting for approval).
	ReadyUntil *Time `json:"readyUntil,omitempty"`
	// ApprovalMode records how the deployment was approved: ApprovalManual,
	// ApprovalAutoDeployment or ApprovalAutoGroup (empty: the group has no
	// approval setting, a rollback, or still waiting).
	ApprovalMode string `json:"approvalMode,omitempty"`
	// ApprovedBy is the principal that approved the deployment (manual
	// approval or auto-approve on CreateDeployment).
	ApprovedBy string `json:"approvedBy,omitempty"`
}

// Approval modes (Deployment.ApprovalMode).
const (
	// ApprovalManual: approved with ContinueDeployment (or the console).
	ApprovalManual = "manual"
	// ApprovalAutoDeployment: CreateDeployment asked for autoApprove and the
	// caller was allowed codedeploy:ContinueDeployment.
	ApprovalAutoDeployment = "auto-deployment"
	// ApprovalAutoGroup: the group's deploymentReadyOption is
	// CONTINUE_DEPLOYMENT (auto-approve).
	ApprovalAutoGroup = "auto-group"
)

// ErrorInformation is the error of a failed deployment.
type ErrorInformation struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// DeploymentStyle is the deployment style (blue/green vs in-place).
type DeploymentStyle struct {
	DeploymentType   string `json:"deploymentType,omitempty"`   // IN_PLACE | BLUE_GREEN
	DeploymentOption string `json:"deploymentOption,omitempty"` // WITH_TRAFFIC_CONTROL | WITHOUT_TRAFFIC_CONTROL | DISALLOW_FAILURE
}

// TargetInstances filters the instances of a deployment.
type TargetInstances struct {
	TagFilters        []EC2TagFilter `json:"tagFilters,omitempty"`
	AutoScalingGroups []string       `json:"autoScalingGroups,omitempty"`
	EC2TagSet         *EC2TagSet     `json:"ec2TagSet,omitempty"`
}

// EC2TagSet is a set of tag filter groups (OR of ANDs).
type EC2TagSet struct {
	EC2TagSetList [][]EC2TagFilter `json:"ec2TagSetList,omitempty"`
}

// RollbackInfo links a deployment and its automatic rollback deployment.
type RollbackInfo struct {
	RollbackDeploymentId           string `json:"rollbackDeploymentId,omitempty"`
	RollbackMessage                string `json:"rollbackMessage,omitempty"`
	RollbackTriggeringDeploymentId string `json:"rollbackTriggeringDeploymentId,omitempty"`
}

// Deployment creators.
const (
	CreatorUser     = "user"
	CreatorRollback = "codeDeployRollback"
)

// Auto rollback events.
const (
	RollbackOnFailure       = "DEPLOYMENT_FAILURE"
	RollbackOnStopOnRequest = "DEPLOYMENT_STOP_ON_REQUEST"
)

// AutoRollbackConfiguration enables automatic rollback on deployment failure
// or on a stopped deployment.
type AutoRollbackConfiguration struct {
	Enabled bool     `json:"enabled"`
	Events  []string `json:"events,omitempty"`
}

// triggers reports whether the configuration rolls back on event.
func (c *AutoRollbackConfiguration) triggers(event string) bool {
	return c != nil && c.Enabled && slices.Contains(c.Events, event)
}

// Instance states.
const (
	InstancePending    = "Pending"
	InstanceRegistered = "Registered"
	InstanceRunning    = "Running"
	InstanceSucceeded  = "Succeeded"
	InstanceFailed     = "Failed"
	InstanceUnknown    = "Unknown"
	InstanceReady      = "Ready"
)

// Instance is a managed instance (registered by an agent or simulated by the
// engine when a deployment group has no instances).
type Instance struct {
	InstanceId   string            `json:"instanceId"`
	InstanceName string            `json:"instanceName,omitempty"`
	RegisteredAt *Time             `json:"registeredAt,omitempty"`
	Tags         map[string]string `json:"tags,omitempty"`
}

// InstanceSummary is the per-instance view of a deployment.
type InstanceSummary struct {
	DeploymentId    string           `json:"deploymentId"`
	InstanceId      string           `json:"instanceId"`
	Status          string           `json:"status"`
	StatusReason    string           `json:"statusReason,omitempty"`
	LifecycleEvents []LifecycleEvent `json:"lifecycleEvents"`
	LastUpdatedAt   *Time            `json:"lastUpdatedAt,omitempty"`
	InstanceType    string           `json:"instanceType,omitempty"`
}

// Lifecycle event names, in execution order.
const (
	EventApplicationStop    = "ApplicationStop"
	EventDownloadBundle     = "DownloadBundle"
	EventBeforeInstall      = "BeforeInstall"
	EventInstall            = "Install"
	EventAfterInstall       = "AfterInstall"
	EventApplicationStart   = "ApplicationStart"
	EventValidateService    = "ValidateService"
	EventBeforeBlockTraffic = "BeforeBlockTraffic"
	EventBlockTraffic       = "BlockTraffic"
	EventAfterBlockTraffic  = "AfterBlockTraffic"
	EventBeforeAllowTraffic = "BeforeAllowTraffic"
	EventAllowTraffic       = "AllowTraffic"
	EventAfterAllowTraffic  = "AfterAllowTraffic"
)

// Lifecycle event statuses.
const (
	EventPending    = "Pending"
	EventSkipped    = "Skipped"
	EventInProgress = "InProgress"
	EventSucceeded  = "Succeeded"
	EventFailed     = "Failed"
	EventUnknown    = "Unknown"
)

// LifecycleEvent is one lifecycle event of an instance in a deployment.
type LifecycleEvent struct {
	LifecycleEventName string `json:"lifecycleEventName"`
	Status             string `json:"status"`
	StartTime          *Time  `json:"startTime,omitempty"`
	EndTime            *Time  `json:"endTime,omitempty"`
	StatusReason       string `json:"statusReason,omitempty"`
	Duration           int    `json:"duration,omitempty"` // milliseconds
}

// DeploymentTarget is the target of a deployment: an instance (in-place) or a
// Lambda target (blue/green).
type DeploymentTarget struct {
	InstanceTarget *InstanceTarget `json:"instanceTarget,omitempty"`
	LambdaTarget   *LambdaTarget   `json:"lambdaTarget,omitempty"`
}

// InstanceTarget is the instance view of a deployment target.
type InstanceTarget struct {
	DeploymentId    string           `json:"deploymentId"`
	TargetId        string           `json:"targetId"`
	TargetLabel     string           `json:"targetLabel,omitempty"`
	LifecycleEvents []LifecycleEvent `json:"lifecycleEvents,omitempty"`
	Status          string           `json:"status"`
	StatusReason    string           `json:"statusReason,omitempty"`
	LastUpdatedAt   *Time            `json:"lastUpdatedAt,omitempty"`
}

// LambdaTarget is the Lambda view of a deployment target.
type LambdaTarget struct {
	DeploymentId       string              `json:"deploymentId"`
	TargetId           string              `json:"targetId"`
	LambdaFunctionInfo *LambdaFunctionInfo `json:"lambdaFunctionInfo,omitempty"`
	Status             string              `json:"status"`
	StatusReason       string              `json:"statusReason,omitempty"`
	LastUpdatedAt      *Time               `json:"lastUpdatedAt,omitempty"`
}

// LambdaFunctionInfo describes the current and target Lambda functions of a
// blue/green deployment.
type LambdaFunctionInfo struct {
	CurrentVersion string `json:"currentVersion,omitempty"`
	TargetVersion  string `json:"targetVersion,omitempty"`
	FunctionName   string `json:"functionName,omitempty"`
	TargetAlias    string `json:"targetAlias,omitempty"`
}
