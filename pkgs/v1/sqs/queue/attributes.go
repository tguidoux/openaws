package queue

import (
	"encoding/json"
	"fmt"
	"strconv"
	"sync"

	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue/dlq"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue/types"
)

// QueueAttributes holds all SQS queue attributes with defaults and validation.
// All field access should go through GetAttribute/SetAttribute which are
// protected by a mutex for concurrent safety.
type QueueAttributes struct {
	mu                            sync.RWMutex
	VisibilityTimeout             int    `yaml:"visibilityTimeout"`
	DelaySeconds                  int    `yaml:"delaySeconds"`
	MaximumMessageSize            int    `yaml:"maximumMessageSize"`
	MessageRetentionPeriod        int    `yaml:"messageRetentionPeriod"`
	ReceiveMessageWaitTimeSeconds int    `yaml:"receiveMessageWaitTimeSeconds"`
	QueueArn                      string `yaml:"queueArn"`
	Policy                        string `yaml:"policy"`
	RedrivePolicy                 string `yaml:"redrivePolicy"`
	RedriveAllowPolicy            string `yaml:"redriveAllowPolicy"`
	FifoQueue                     bool   `yaml:"fifoQueue"`
	ContentBasedDeduplication     bool   `yaml:"contentBasedDeduplication"`
	KmsMasterKeyId                string `yaml:"kmsMasterKeyId"`
	KmsDataKeyReusePeriodSeconds  int    `yaml:"kmsDataKeyReusePeriodSeconds"`
	DeduplicationScope            string `yaml:"deduplicationScope"`
	FifoThroughputLimit           string `yaml:"fifoThroughputLimit"`
	SqsManagedSseEnabled          bool   `yaml:"sqsManagedSseEnabled"`
}

// NewDefaultQueueAttributes returns attributes initialized with SQS defaults.
func NewDefaultQueueAttributes() *QueueAttributes {
	return &QueueAttributes{
		VisibilityTimeout:             types.DefaultVisibilityTimeout,
		DelaySeconds:                  types.DefaultDelaySeconds,
		MaximumMessageSize:            types.DefaultMaximumMessageSize,
		MessageRetentionPeriod:        types.DefaultMessageRetentionPeriod,
		ReceiveMessageWaitTimeSeconds: types.DefaultReceiveMessageWaitTime,
		SqsManagedSseEnabled:          true,
	}
}

// GetAttribute returns the value of a named attribute as a string.
func (a *QueueAttributes) GetAttribute(name string) (string, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	switch name {
	case types.AttributeVisibilityTimeout:
		return strconv.Itoa(a.VisibilityTimeout), true
	case types.AttributeDelaySeconds:
		return strconv.Itoa(a.DelaySeconds), true
	case types.AttributeMaximumMessageSize:
		return strconv.Itoa(a.MaximumMessageSize), true
	case types.AttributeMessageRetentionPeriod:
		return strconv.Itoa(a.MessageRetentionPeriod), true
	case types.AttributeReceiveMessageWaitTimeSeconds:
		return strconv.Itoa(a.ReceiveMessageWaitTimeSeconds), true
	case types.AttributeQueueArn:
		return a.QueueArn, true
	case types.AttributePolicy:
		return a.Policy, true
	case types.AttributeRedrivePolicy:
		return a.RedrivePolicy, true
	case types.AttributeRedriveAllowPolicy:
		return a.RedriveAllowPolicy, true
	case types.AttributeFifoQueue:
		return strconv.FormatBool(a.FifoQueue), true
	case types.AttributeContentBasedDeduplication:
		return strconv.FormatBool(a.ContentBasedDeduplication), true
	case types.AttributeKmsMasterKeyId:
		return a.KmsMasterKeyId, true
	case types.AttributeKmsDataKeyReusePeriodSeconds:
		return strconv.Itoa(a.KmsDataKeyReusePeriodSeconds), true
	case types.AttributeDeduplicationScope:
		return a.DeduplicationScope, true
	case types.AttributeFifoThroughputLimit:
		return a.FifoThroughputLimit, true
	case types.AttributeSqsManagedSseEnabled:
		return strconv.FormatBool(a.SqsManagedSseEnabled), true
	default:
		return "", false
	}
}

// SetAttribute sets the value of a named attribute from a string.
// Validates numeric ranges per SQS limits.
func (a *QueueAttributes) SetAttribute(name, value string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	switch name {
	case types.AttributeVisibilityTimeout:
		v, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("invalid VisibilityTimeout: %s", value)
		}
		if v < types.MinVisibilityTimeout || v > types.MaxVisibilityTimeout {
			return fmt.Errorf("VisibilityTimeout must be between %d and %d", types.MinVisibilityTimeout, types.MaxVisibilityTimeout)
		}
		a.VisibilityTimeout = v
	case types.AttributeDelaySeconds:
		v, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("invalid DelaySeconds: %s", value)
		}
		if v < types.MinDelaySeconds || v > types.MaxDelaySeconds {
			return fmt.Errorf("DelaySeconds must be between %d and %d", types.MinDelaySeconds, types.MaxDelaySeconds)
		}
		a.DelaySeconds = v
	case types.AttributeMaximumMessageSize:
		v, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("invalid MaximumMessageSize: %s", value)
		}
		if v < types.MinMaximumMessageSize || v > types.MaxMaximumMessageSize {
			return fmt.Errorf("MaximumMessageSize must be between %d and %d", types.MinMaximumMessageSize, types.MaxMaximumMessageSize)
		}
		a.MaximumMessageSize = v
	case types.AttributeMessageRetentionPeriod:
		v, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("invalid MessageRetentionPeriod: %s", value)
		}
		if v < types.MinMessageRetentionPeriod || v > types.MaxMessageRetentionPeriod {
			return fmt.Errorf("MessageRetentionPeriod must be between %d and %d", types.MinMessageRetentionPeriod, types.MaxMessageRetentionPeriod)
		}
		a.MessageRetentionPeriod = v
	case types.AttributeReceiveMessageWaitTimeSeconds:
		v, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("invalid ReceiveMessageWaitTimeSeconds: %s", value)
		}
		if v < types.MinReceiveMessageWaitTime || v > types.MaxReceiveMessageWaitTime {
			return fmt.Errorf("ReceiveMessageWaitTimeSeconds must be between %d and %d", types.MinReceiveMessageWaitTime, types.MaxReceiveMessageWaitTime)
		}
		a.ReceiveMessageWaitTimeSeconds = v
	case types.AttributeQueueArn:
		a.QueueArn = value
	case types.AttributePolicy:
		a.Policy = value
	case types.AttributeRedrivePolicy:
		// Like AWS, an empty RedrivePolicy removes the dead-letter queue.
		if value == "" {
			a.RedrivePolicy = ""
			return nil
		}
		// Validate that the RedrivePolicy is valid JSON with required fields
		rp, err := dlq.ParseRedrivePolicy(value)
		if err != nil {
			return fmt.Errorf("invalid RedrivePolicy: %w", err)
		}
		if rp.DeadLetterTargetArn == "" {
			return fmt.Errorf("invalid RedrivePolicy: deadLetterTargetArn is required")
		}
		if rp.MaxReceiveCount < 1 || rp.MaxReceiveCount > 1000 {
			return fmt.Errorf("invalid RedrivePolicy: maxReceiveCount must be between 1 and 1000")
		}
		a.RedrivePolicy = value
	case types.AttributeRedriveAllowPolicy:
		if err := validateRedriveAllowPolicy(value); err != nil {
			return err
		}
		a.RedriveAllowPolicy = value
	case types.AttributeFifoQueue:
		v, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("invalid FifoQueue: %s", value)
		}
		a.FifoQueue = v
	case types.AttributeContentBasedDeduplication:
		v, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("invalid ContentBasedDeduplication: %s", value)
		}
		a.ContentBasedDeduplication = v
	case types.AttributeKmsMasterKeyId:
		a.KmsMasterKeyId = value
	case types.AttributeKmsDataKeyReusePeriodSeconds:
		v, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("invalid KmsDataKeyReusePeriodSeconds: %s", value)
		}
		if v < types.MinKmsDataKeyReusePeriodSeconds || v > types.MaxKmsDataKeyReusePeriodSeconds {
			return fmt.Errorf("KmsDataKeyReusePeriodSeconds must be between %d and %d", types.MinKmsDataKeyReusePeriodSeconds, types.MaxKmsDataKeyReusePeriodSeconds)
		}
		a.KmsDataKeyReusePeriodSeconds = v
	case types.AttributeDeduplicationScope:
		a.DeduplicationScope = value
	case types.AttributeFifoThroughputLimit:
		a.FifoThroughputLimit = value
	case types.AttributeSqsManagedSseEnabled:
		v, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("invalid SqsManagedSseEnabled: %s", value)
		}
		a.SqsManagedSseEnabled = v
	default:
		return fmt.Errorf("unknown attribute: %s", name)
	}
	return nil
}

// AllAttributes returns all attributes as a map of name to string value.
// Acquires the read lock once for efficiency.
func (a *QueueAttributes) AllAttributes() map[string]string {
	a.mu.RLock()
	defer a.mu.RUnlock()

	result := make(map[string]string)
	result[types.AttributeVisibilityTimeout] = strconv.Itoa(a.VisibilityTimeout)
	result[types.AttributeDelaySeconds] = strconv.Itoa(a.DelaySeconds)
	result[types.AttributeMaximumMessageSize] = strconv.Itoa(a.MaximumMessageSize)
	result[types.AttributeMessageRetentionPeriod] = strconv.Itoa(a.MessageRetentionPeriod)
	result[types.AttributeReceiveMessageWaitTimeSeconds] = strconv.Itoa(a.ReceiveMessageWaitTimeSeconds)
	result[types.AttributeQueueArn] = a.QueueArn
	result[types.AttributePolicy] = a.Policy
	result[types.AttributeRedrivePolicy] = a.RedrivePolicy
	result[types.AttributeRedriveAllowPolicy] = a.RedriveAllowPolicy
	result[types.AttributeFifoQueue] = strconv.FormatBool(a.FifoQueue)
	result[types.AttributeContentBasedDeduplication] = strconv.FormatBool(a.ContentBasedDeduplication)
	result[types.AttributeKmsMasterKeyId] = a.KmsMasterKeyId
	result[types.AttributeKmsDataKeyReusePeriodSeconds] = strconv.Itoa(a.KmsDataKeyReusePeriodSeconds)
	result[types.AttributeDeduplicationScope] = a.DeduplicationScope
	result[types.AttributeFifoThroughputLimit] = a.FifoThroughputLimit
	result[types.AttributeSqsManagedSseEnabled] = strconv.FormatBool(a.SqsManagedSseEnabled)
	return result
}

// validAttributes is the canonical list of all settable SQS queue attribute names.
// AllAttributeNames, GetAttribute, SetAttribute, and AllAttributes reference
// this list to ensure consistency and avoid duplication.
var validAttributes = []string{
	types.AttributeVisibilityTimeout,
	types.AttributeDelaySeconds,
	types.AttributeMaximumMessageSize,
	types.AttributeMessageRetentionPeriod,
	types.AttributeReceiveMessageWaitTimeSeconds,
	types.AttributeQueueArn,
	types.AttributePolicy,
	types.AttributeRedrivePolicy,
	types.AttributeRedriveAllowPolicy,
	types.AttributeFifoQueue,
	types.AttributeContentBasedDeduplication,
	types.AttributeKmsMasterKeyId,
	types.AttributeKmsDataKeyReusePeriodSeconds,
	types.AttributeDeduplicationScope,
	types.AttributeFifoThroughputLimit,
	types.AttributeSqsManagedSseEnabled,
}

// AllAttributeNames returns the list of all settable attribute names.
func AllAttributeNames() []string {
	return validAttributes
}

// GetQueueArn returns the queue ARN.
func (a *QueueAttributes) GetQueueArn() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.QueueArn
}

// GetRedrivePolicy returns the redrive policy JSON string.
func (a *QueueAttributes) GetRedrivePolicy() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.RedrivePolicy
}

// cloneUnlocked copies only attribute data fields.
// The caller must already hold the mutex if concurrent access is possible.
func (a *QueueAttributes) cloneUnlocked() QueueAttributes {
	return QueueAttributes{
		VisibilityTimeout:             a.VisibilityTimeout,
		DelaySeconds:                  a.DelaySeconds,
		MaximumMessageSize:            a.MaximumMessageSize,
		MessageRetentionPeriod:        a.MessageRetentionPeriod,
		ReceiveMessageWaitTimeSeconds: a.ReceiveMessageWaitTimeSeconds,
		QueueArn:                      a.QueueArn,
		Policy:                        a.Policy,
		RedrivePolicy:                 a.RedrivePolicy,
		RedriveAllowPolicy:            a.RedriveAllowPolicy,
		FifoQueue:                     a.FifoQueue,
		ContentBasedDeduplication:     a.ContentBasedDeduplication,
		KmsMasterKeyId:                a.KmsMasterKeyId,
		KmsDataKeyReusePeriodSeconds:  a.KmsDataKeyReusePeriodSeconds,
		DeduplicationScope:            a.DeduplicationScope,
		FifoThroughputLimit:           a.FifoThroughputLimit,
		SqsManagedSseEnabled:          a.SqsManagedSseEnabled,
	}
}

// SetAttributes sets multiple attributes atomically under a single lock.
// If any attribute fails validation, no attributes are changed.
func (a *QueueAttributes) SetAttributes(attrs map[string]string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	// Validate all attributes against a copy so updates remain atomic.
	// If any attribute is invalid, we leave the original object unchanged.
	clone := a.cloneUnlocked()
	for name, value := range attrs {
		if err := clone.validateAndSet(name, value); err != nil {
			return err
		}
	}

	a.VisibilityTimeout = clone.VisibilityTimeout
	a.DelaySeconds = clone.DelaySeconds
	a.MaximumMessageSize = clone.MaximumMessageSize
	a.MessageRetentionPeriod = clone.MessageRetentionPeriod
	a.ReceiveMessageWaitTimeSeconds = clone.ReceiveMessageWaitTimeSeconds
	a.QueueArn = clone.QueueArn
	a.Policy = clone.Policy
	a.RedrivePolicy = clone.RedrivePolicy
	a.RedriveAllowPolicy = clone.RedriveAllowPolicy
	a.FifoQueue = clone.FifoQueue
	a.ContentBasedDeduplication = clone.ContentBasedDeduplication
	a.KmsMasterKeyId = clone.KmsMasterKeyId
	a.KmsDataKeyReusePeriodSeconds = clone.KmsDataKeyReusePeriodSeconds
	a.DeduplicationScope = clone.DeduplicationScope
	a.FifoThroughputLimit = clone.FifoThroughputLimit
	a.SqsManagedSseEnabled = clone.SqsManagedSseEnabled
	return nil
}

// validateAndSet sets a single attribute. The caller must hold the mutex.
// This is the unlocked version of SetAttribute used by SetAttributes.
func (a *QueueAttributes) validateAndSet(name, value string) error {
	switch name {
	case types.AttributeVisibilityTimeout:
		v, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("invalid VisibilityTimeout: %s", value)
		}
		if v < types.MinVisibilityTimeout || v > types.MaxVisibilityTimeout {
			return fmt.Errorf("VisibilityTimeout must be between %d and %d", types.MinVisibilityTimeout, types.MaxVisibilityTimeout)
		}
		a.VisibilityTimeout = v
	case types.AttributeDelaySeconds:
		v, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("invalid DelaySeconds: %s", value)
		}
		if v < types.MinDelaySeconds || v > types.MaxDelaySeconds {
			return fmt.Errorf("DelaySeconds must be between %d and %d", types.MinDelaySeconds, types.MaxDelaySeconds)
		}
		a.DelaySeconds = v
	case types.AttributeMaximumMessageSize:
		v, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("invalid MaximumMessageSize: %s", value)
		}
		if v < types.MinMaximumMessageSize || v > types.MaxMaximumMessageSize {
			return fmt.Errorf("MaximumMessageSize must be between %d and %d", types.MinMaximumMessageSize, types.MaxMaximumMessageSize)
		}
		a.MaximumMessageSize = v
	case types.AttributeMessageRetentionPeriod:
		v, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("invalid MessageRetentionPeriod: %s", value)
		}
		if v < types.MinMessageRetentionPeriod || v > types.MaxMessageRetentionPeriod {
			return fmt.Errorf("MessageRetentionPeriod must be between %d and %d", types.MinMessageRetentionPeriod, types.MaxMessageRetentionPeriod)
		}
		a.MessageRetentionPeriod = v
	case types.AttributeReceiveMessageWaitTimeSeconds:
		v, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("invalid ReceiveMessageWaitTimeSeconds: %s", value)
		}
		if v < types.MinReceiveMessageWaitTime || v > types.MaxReceiveMessageWaitTime {
			return fmt.Errorf("ReceiveMessageWaitTimeSeconds must be between %d and %d", types.MinReceiveMessageWaitTime, types.MaxReceiveMessageWaitTime)
		}
		a.ReceiveMessageWaitTimeSeconds = v
	case types.AttributeQueueArn:
		a.QueueArn = value
	case types.AttributePolicy:
		a.Policy = value
	case types.AttributeRedrivePolicy:
		// Like AWS, an empty RedrivePolicy removes the dead-letter queue.
		if value == "" {
			a.RedrivePolicy = ""
			return nil
		}
		rp, err := dlq.ParseRedrivePolicy(value)
		if err != nil {
			return fmt.Errorf("invalid RedrivePolicy: %w", err)
		}
		if rp.DeadLetterTargetArn == "" {
			return fmt.Errorf("invalid RedrivePolicy: deadLetterTargetArn is required")
		}
		if rp.MaxReceiveCount < 1 || rp.MaxReceiveCount > 1000 {
			return fmt.Errorf("invalid RedrivePolicy: maxReceiveCount must be between 1 and 1000")
		}
		a.RedrivePolicy = value
	case types.AttributeRedriveAllowPolicy:
		if err := validateRedriveAllowPolicy(value); err != nil {
			return err
		}
		a.RedriveAllowPolicy = value
	case types.AttributeFifoQueue:
		v, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("invalid FifoQueue: %s", value)
		}
		a.FifoQueue = v
	case types.AttributeContentBasedDeduplication:
		v, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("invalid ContentBasedDeduplication: %s", value)
		}
		a.ContentBasedDeduplication = v
	case types.AttributeKmsMasterKeyId:
		a.KmsMasterKeyId = value
	case types.AttributeKmsDataKeyReusePeriodSeconds:
		v, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("invalid KmsDataKeyReusePeriodSeconds: %s", value)
		}
		if v < types.MinKmsDataKeyReusePeriodSeconds || v > types.MaxKmsDataKeyReusePeriodSeconds {
			return fmt.Errorf("KmsDataKeyReusePeriodSeconds must be between %d and %d", types.MinKmsDataKeyReusePeriodSeconds, types.MaxKmsDataKeyReusePeriodSeconds)
		}
		a.KmsDataKeyReusePeriodSeconds = v
	case types.AttributeDeduplicationScope:
		a.DeduplicationScope = value
	case types.AttributeFifoThroughputLimit:
		a.FifoThroughputLimit = value
	case types.AttributeSqsManagedSseEnabled:
		v, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("invalid SqsManagedSseEnabled: %s", value)
		}
		a.SqsManagedSseEnabled = v
	default:
		return fmt.Errorf("unknown attribute: %s", name)
	}
	return nil
}

// validateRedriveAllowPolicy checks a RedriveAllowPolicy ("" removes it):
// redrivePermission allowAll, denyAll or byQueue, with 1-10 sourceQueueArns
// for byQueue only.
func validateRedriveAllowPolicy(value string) error {
	if value == "" {
		return nil
	}
	var p struct {
		RedrivePermission string   `json:"redrivePermission"`
		SourceQueueArns   []string `json:"sourceQueueArns"`
	}
	if err := json.Unmarshal([]byte(value), &p); err != nil {
		return fmt.Errorf("invalid RedriveAllowPolicy: %w", err)
	}
	switch p.RedrivePermission {
	case "allowAll", "denyAll":
		if len(p.SourceQueueArns) > 0 {
			return fmt.Errorf("invalid RedriveAllowPolicy: sourceQueueArns is only allowed with redrivePermission byQueue")
		}
	case "byQueue":
		if len(p.SourceQueueArns) < 1 || len(p.SourceQueueArns) > 10 {
			return fmt.Errorf("invalid RedriveAllowPolicy: byQueue needs 1 to 10 sourceQueueArns")
		}
	default:
		return fmt.Errorf("invalid RedriveAllowPolicy: redrivePermission must be allowAll, denyAll or byQueue")
	}
	return nil
}
