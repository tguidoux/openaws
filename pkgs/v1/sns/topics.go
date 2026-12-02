package sns

import (
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

var topicNameRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)

// settableTopicAttributes are the attributes CreateTopic/SetTopicAttributes accept.
var settableTopicAttributes = map[string]bool{
	"DeliveryPolicy": true, "DisplayName": true, "Policy": true, "KmsMasterKeyId": true,
	"SignatureVersion": true, "TracingConfig": true, "FifoTopic": true, "ContentBasedDeduplication": true,
	"ArchivePolicy": true, "FifoThroughputScope": true, "DataProtectionPolicy": true,
	"HTTPSuccessFeedbackRoleArn": true, "HTTPFailureFeedbackRoleArn": true, "HTTPSuccessFeedbackSampleRate": true,
	"ApplicationSuccessFeedbackRoleArn": true, "ApplicationFailureFeedbackRoleArn": true, "ApplicationSuccessFeedbackSampleRate": true,
	"SQSSuccessFeedbackRoleArn": true, "SQSFailureFeedbackRoleArn": true, "SQSSuccessFeedbackSampleRate": true,
}

const maxTags = 50

// defaultEffectiveDeliveryPolicy is the AWS default HTTP/S delivery policy.
const defaultEffectiveDeliveryPolicy = `{"http":{"defaultHealthyRetryPolicy":{"minDelayTarget":20,"maxDelayTarget":20,"numRetries":3,"numMaxDelayRetries":0,"numNoDelayRetries":0,"numMinDelayRetries":0,"backoffFunction":"linear"},"disableSubscriptionOverrides":false,"defaultRequestPolicy":{"headerContentType":"text/plain; charset=UTF-8"}}}`

// DefaultTopicPolicy returns the policy AWS attaches to new topics: every
// principal of the owning account may use the topic.
func (e *Engine) DefaultTopicPolicy(arn string) string {
	doc := map[string]any{
		"Version": "2008-10-17",
		"Id":      "__default_policy_ID",
		"Statement": []any{map[string]any{
			"Sid":       "__default_statement_ID",
			"Effect":    "Allow",
			"Principal": map[string]any{"AWS": "*"},
			"Action": []string{
				"SNS:GetTopicAttributes", "SNS:SetTopicAttributes", "SNS:AddPermission", "SNS:RemovePermission",
				"SNS:DeleteTopic", "SNS:Subscribe", "SNS:ListSubscriptionsByTopic", "SNS:Publish",
			},
			"Resource":  arn,
			"Condition": map[string]any{"StringEquals": map[string]any{"AWS:SourceOwner": e.opts.AccountID}},
		}},
	}
	data, _ := json.Marshal(doc)
	return string(data)
}

// CreateTopic creates a topic, or returns the existing one when the name and
// attributes match (CreateTopic is idempotent in AWS).
func (e *Engine) CreateTopic(name string, attrs, tags map[string]string) (*Topic, error) {
	if !topicNameRe.MatchString(strings.TrimSuffix(name, ".fifo")) {
		return nil, errInvalidParameter("Topic Name")
	}
	fifo := attrs["FifoTopic"] == "true"
	if strings.HasSuffix(name, ".fifo") != fifo {
		if fifo {
			return nil, errInvalidParameter("Topic Name: FIFO topic names must end with .fifo")
		}
		return nil, errInvalidParameter("Topic Name: only FIFO topic names end with .fifo (set FifoTopic=true)")
	}
	if err := e.validateTopicAttributes(attrs, true); err != nil {
		return nil, err
	}
	if len(tags) > maxTags {
		return nil, errTagLimit()
	}

	var out *Topic
	err := e.store.Update(func(tx kv.Tx) error {
		var existing Topic
		err := kv.GetJSON(tx, bucketTopics, name, &existing)
		if err == nil {
			for k, v := range attrs {
				if existing.Attributes[k] != v {
					return errInvalidParameter("Attributes Reason: Topic already exists with different attributes")
				}
			}
			for k, v := range tags {
				if t, ok := existing.Tags[k]; ok && t != v {
					return errInvalidParameter("Tags Reason: Topic already exists with different tags")
				}
			}
			out = &existing
			return nil
		}
		if !isNotFound(err) {
			return err
		}
		t := &Topic{Name: name, ARN: e.TopicARN(name), Attributes: map[string]string{}, Tags: copyMap(tags), CreatedAt: e.now()}
		for k, v := range attrs {
			t.Attributes[k] = v
		}
		if t.Attributes["Policy"] == "" {
			t.Attributes["Policy"] = e.DefaultTopicPolicy(t.ARN)
		}
		if t.Attributes["DisplayName"] == "" {
			t.Attributes["DisplayName"] = ""
		}
		out = t
		return kv.PutJSON(tx, bucketTopics, name, t)
	})
	return out, err
}

func (e *Engine) validateTopicAttributes(attrs map[string]string, create bool) error {
	for k, v := range attrs {
		if !settableTopicAttributes[k] {
			return errInvalidParameter("Attributes Reason: Unknown attribute %s", k)
		}
		switch k {
		case "FifoTopic":
			if !create {
				return errInvalidParameter("Attributes Reason: FifoTopic cannot be changed")
			}
			if v != "true" && v != "false" {
				return errInvalidParameter("Attributes Reason: FifoTopic must be true or false")
			}
		case "ContentBasedDeduplication":
			if v != "true" && v != "false" {
				return errInvalidParameter("Attributes Reason: ContentBasedDeduplication must be true or false")
			}
		case "Policy", "DeliveryPolicy", "DataProtectionPolicy", "ArchivePolicy":
			if v != "" && !json.Valid([]byte(v)) {
				return errInvalidParameter("Attributes Reason: %s must be valid JSON", k)
			}
		case "SignatureVersion":
			if v != "1" && v != "2" {
				return errInvalidParameter("Attributes Reason: SignatureVersion must be 1 or 2")
			}
		case "DisplayName":
			if len(v) > 100 {
				return errInvalidParameter("Attributes Reason: DisplayName must be at most 100 characters")
			}
		}
	}
	return nil
}

// GetTopic returns a topic by ARN.
func (e *Engine) GetTopic(arn string) (*Topic, error) {
	p := e.ParseARN(arn)
	if p.Kind != ARNTopic {
		return nil, errInvalidParameter("TopicArn")
	}
	var t Topic
	err := e.store.View(func(r kv.Reader) error { return kv.GetJSON(r, bucketTopics, p.Topic, &t) })
	if isNotFound(err) {
		return nil, errNotFound("Topic does not exist")
	}
	return &t, err
}

// DeleteTopic deletes a topic and its subscriptions. Deleting a missing topic
// succeeds, like AWS.
func (e *Engine) DeleteTopic(arn string) error {
	p := e.ParseARN(arn)
	if p.Kind != ARNTopic {
		return errInvalidParameter("TopicArn")
	}
	return e.store.Update(func(tx kv.Tx) error {
		subs, err := tx.List(bucketSubscriptions, p.Topic+"/")
		if err != nil {
			return err
		}
		for _, s := range subs {
			if err := tx.Delete(bucketSubscriptions, s.Key); err != nil {
				return err
			}
		}
		dedup, err := tx.List(bucketDedup, p.Topic+"/")
		if err != nil {
			return err
		}
		for _, d := range dedup {
			if err := tx.Delete(bucketDedup, d.Key); err != nil {
				return err
			}
		}
		return tx.Delete(bucketTopics, p.Topic)
	})
}

// ListTopics lists topics sorted by ARN.
func (e *Engine) ListTopics(page Page) ([]*Topic, string, error) {
	var topics []*Topic
	err := e.store.View(func(r kv.Reader) error {
		var err error
		topics, err = kv.ListJSON[*Topic](r, bucketTopics, "")
		return err
	})
	if err != nil {
		return nil, "", err
	}
	sort.Slice(topics, func(i, j int) bool { return topics[i].ARN < topics[j].ARN })
	out, next := paginate(topics, func(t *Topic) string { return t.ARN }, page)
	return out, next, nil
}

// TopicAttributes returns the full attribute set of GetTopicAttributes.
func (e *Engine) TopicAttributes(arn string) (map[string]string, error) {
	t, err := e.GetTopic(arn)
	if err != nil {
		return nil, err
	}
	subs, err := e.topicSubscriptions(t.Name)
	if err != nil {
		return nil, err
	}
	confirmed, pending := 0, 0
	for _, s := range subs {
		if s.Pending {
			pending++
		} else {
			confirmed++
		}
	}
	out := copyMap(t.Attributes)
	out["TopicArn"] = t.ARN
	out["Owner"] = e.opts.AccountID
	out["SubscriptionsConfirmed"] = strconv.Itoa(confirmed)
	out["SubscriptionsPending"] = strconv.Itoa(pending)
	out["SubscriptionsDeleted"] = "0"
	if out["DeliveryPolicy"] != "" {
		out["EffectiveDeliveryPolicy"] = out["DeliveryPolicy"]
	} else {
		out["EffectiveDeliveryPolicy"] = defaultEffectiveDeliveryPolicy
	}
	if t.FIFO() && out["ContentBasedDeduplication"] == "" {
		out["ContentBasedDeduplication"] = "false"
	}
	return out, nil
}

// SetTopicAttribute sets one topic attribute.
func (e *Engine) SetTopicAttribute(arn, name, value string) error {
	if err := e.validateTopicAttributes(map[string]string{name: value}, false); err != nil {
		return err
	}
	return e.updateTopic(arn, func(t *Topic) error {
		if name == "ContentBasedDeduplication" && !t.FIFO() {
			return errInvalidParameter("Attributes Reason: ContentBasedDeduplication is only valid for FIFO topics")
		}
		if name == "Policy" && value == "" {
			value = e.DefaultTopicPolicy(t.ARN)
		}
		t.Attributes[name] = value
		return nil
	})
}

func (e *Engine) updateTopic(arn string, fn func(t *Topic) error) error {
	p := e.ParseARN(arn)
	if p.Kind != ARNTopic {
		return errInvalidParameter("TopicArn")
	}
	return e.store.Update(func(tx kv.Tx) error {
		var t Topic
		if err := kv.GetJSON(tx, bucketTopics, p.Topic, &t); err != nil {
			if isNotFound(err) {
				return errNotFound("Topic does not exist")
			}
			return err
		}
		if err := fn(&t); err != nil {
			return err
		}
		return kv.PutJSON(tx, bucketTopics, p.Topic, &t)
	})
}

// AddPermission adds a statement to the topic policy.
func (e *Engine) AddPermission(arn, label string, accounts, actions []string) error {
	if label == "" || len(accounts) == 0 || len(actions) == 0 {
		return errInvalidParameter("Label, AWSAccountId and ActionName are required")
	}
	return e.updateTopic(arn, func(t *Topic) error {
		doc, err := parsePolicy(t.Attributes["Policy"])
		if err != nil {
			return err
		}
		for _, s := range doc.statements() {
			if m, ok := s.(map[string]any); ok && m["Sid"] == label {
				return errInvalidParameter("Statement already exists")
			}
		}
		principals := make([]string, len(accounts))
		for i, a := range accounts {
			principals[i] = "arn:aws:iam::" + a + ":root"
		}
		acts := make([]string, len(actions))
		for i, a := range actions {
			acts[i] = "SNS:" + strings.TrimPrefix(strings.TrimPrefix(a, "SNS:"), "sns:")
		}
		doc["Statement"] = append(doc.statements(), map[string]any{
			"Sid": label, "Effect": "Allow", "Principal": map[string]any{"AWS": principals},
			"Action": acts, "Resource": t.ARN,
		})
		data, _ := json.Marshal(doc)
		t.Attributes["Policy"] = string(data)
		return nil
	})
}

// RemovePermission removes a statement from the topic policy.
func (e *Engine) RemovePermission(arn, label string) error {
	return e.updateTopic(arn, func(t *Topic) error {
		doc, err := parsePolicy(t.Attributes["Policy"])
		if err != nil {
			return err
		}
		var kept []any
		found := false
		for _, s := range doc.statements() {
			if m, ok := s.(map[string]any); ok && m["Sid"] == label {
				found = true
				continue
			}
			kept = append(kept, s)
		}
		if !found {
			return errInvalidParameter("Statement %s does not exist", label)
		}
		doc["Statement"] = kept
		data, _ := json.Marshal(doc)
		t.Attributes["Policy"] = string(data)
		return nil
	})
}

type policyDoc map[string]any

func (d policyDoc) statements() []any {
	switch s := d["Statement"].(type) {
	case []any:
		return s
	case map[string]any:
		return []any{s}
	}
	return nil
}

func parsePolicy(s string) (policyDoc, error) {
	if s == "" {
		return policyDoc{"Version": "2008-10-17", "Statement": []any{}}, nil
	}
	var doc policyDoc
	if err := json.Unmarshal([]byte(s), &doc); err != nil {
		return nil, errInvalidParameter("Policy is not valid JSON")
	}
	return doc, nil
}

// Tag-related operations apply to topics (the only taggable SNS resource).

// TagResource adds or replaces tags of a topic.
func (e *Engine) TagResource(arn string, tags map[string]string) error {
	return e.updateTopic(arn, func(t *Topic) error {
		if t.Tags == nil {
			t.Tags = map[string]string{}
		}
		for k, v := range tags {
			t.Tags[k] = v
		}
		if len(t.Tags) > maxTags {
			return errTagLimit()
		}
		return nil
	})
}

// UntagResource removes tags of a topic.
func (e *Engine) UntagResource(arn string, keys []string) error {
	return e.updateTopic(arn, func(t *Topic) error {
		for _, k := range keys {
			delete(t.Tags, k)
		}
		return nil
	})
}

// ListTags returns the tags of a topic.
func (e *Engine) ListTags(arn string) (map[string]string, error) {
	p := e.ParseARN(arn)
	if p.Kind != ARNTopic {
		return nil, errResourceNotFound("Resource does not exist")
	}
	t, err := e.GetTopic(arn)
	if err != nil {
		return nil, errResourceNotFound("Resource does not exist")
	}
	return copyMap(t.Tags), nil
}
