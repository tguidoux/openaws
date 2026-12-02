package sns

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/id"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// maxMessageBytes is the SNS message size limit (256 KiB).
const maxMessageBytes = 256 * 1024

// dedupWindow is the FIFO deduplication interval.
const dedupWindow = 5 * time.Minute

var batchIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)

func newUUID() string { return id.NewUUID() }

// Publish sends a message to a topic, an endpoint, a phone number or (OpenSNS
// extension) every device of a user. Deliveries are queued and retried in
// the background; the call returns once they are durably stored.
func (e *Engine) Publish(in *PublishInput) (*PublishOutput, error) {
	if err := e.validatePublish(in); err != nil {
		return nil, err
	}
	var out *PublishOutput
	err := e.store.Update(func(tx kv.Tx) error {
		var err error
		out, err = e.publishTx(tx, in)
		return err
	})
	if err != nil {
		return nil, err
	}
	if out.Deliveries > 0 {
		e.signal()
	}
	return out, nil
}

// PublishBatch publishes up to 10 messages to one topic.
func (e *Engine) PublishBatch(topicARN string, entries []BatchEntry) (*BatchResult, error) {
	if len(entries) == 0 {
		return nil, errEmptyBatch
	}
	if len(entries) > 10 {
		return nil, errTooManyEntries
	}
	seen := map[string]bool{}
	total := 0
	for _, en := range entries {
		if !batchIDRe.MatchString(en.ID) {
			return nil, errInvalidBatchEntryID
		}
		if seen[en.ID] {
			return nil, errBatchEntryIdsNotDist
		}
		seen[en.ID] = true
		total += len(en.Message)
	}
	if total > maxMessageBytes {
		return nil, &Error{Code: "BatchRequestTooLong", Message: "The length of all the messages put together is more than the limit.", Status: 400}
	}
	if _, err := e.GetTopic(topicARN); err != nil {
		return nil, err
	}
	res := &BatchResult{}
	signal := false
	for _, en := range entries {
		in := en.PublishInput
		in.TopicARN = topicARN
		out, err := e.Publish(&in)
		if err != nil {
			ae := AsError(err)
			res.Failed = append(res.Failed, BatchFailure{ID: en.ID, Code: ae.Code, Message: ae.Message, SenderFault: ae.Status < 500})
			continue
		}
		signal = signal || out.Deliveries > 0
		res.Successful = append(res.Successful, BatchSuccess{ID: en.ID, MessageID: out.MessageID, SequenceNumber: out.SequenceNumber})
	}
	if signal {
		e.signal()
	}
	return res, nil
}

func (e *Engine) validatePublish(in *PublishInput) error {
	targets := 0
	for _, t := range []string{in.TopicARN, in.TargetARN, in.PhoneNumber, in.TargetUserID} {
		if t != "" {
			targets++
		}
	}
	if targets == 0 {
		return errInvalidParameter("TopicArn or TargetArn Reason: no value for required parameter")
	}
	if targets > 1 {
		return errInvalidParameter("TopicArn Reason: Only one of TopicArn, TargetArn, PhoneNumber or TargetUserId can be set")
	}
	if in.Message == "" {
		return errInvalidParameter("Message")
	}
	if len(in.Message) > maxMessageBytes {
		return errInvalidParameter("Message too long")
	}
	if len(in.Subject) > 100 || strings.ContainsAny(in.Subject, "\r\n") {
		return errInvalidParameter("Subject")
	}
	if len(in.Attributes) > 10 {
		return errInvalidParameter("MessageAttributes Reason: at most 10 message attributes are allowed")
	}
	for name, a := range in.Attributes {
		if name == "" || len(name) > 256 {
			return errInvalidParameterValue("The message attribute name %q is invalid.", name)
		}
		switch {
		case strings.HasPrefix(a.DataType, "String.Array"):
			var arr []any
			if err := json.Unmarshal([]byte(a.StringValue), &arr); err != nil {
				return errInvalidParameterValue("The message attribute '%s' has an invalid message attribute value.", name)
			}
		case strings.HasPrefix(a.DataType, "Number"):
			if _, err := strconv.ParseFloat(a.StringValue, 64); err != nil {
				return errInvalidParameterValue("The message attribute '%s' with type 'Number' must be a valid number.", name)
			}
		case strings.HasPrefix(a.DataType, "String"):
			if a.StringValue == "" {
				return errInvalidParameterValue("The message attribute '%s' must contain non-empty message attribute value.", name)
			}
		case strings.HasPrefix(a.DataType, "Binary"):
			if len(a.BinaryValue) == 0 {
				return errInvalidParameterValue("The message attribute '%s' must contain non-empty message attribute value.", name)
			}
		default:
			return errInvalidParameterValue("The message attribute '%s' has an invalid message attribute type, the set of supported type prefixes is Binary, Number, and String.", name)
		}
	}
	if in.MessageStructure != "" {
		if in.MessageStructure != "json" {
			return errInvalidParameter("MessageStructure")
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(in.Message), &m); err != nil {
			return errInvalidParameter("Message Structure - JSON message body failed to parse")
		}
		if _, ok := m["default"].(string); !ok {
			return errInvalidParameter("Message Structure - No default entry in JSON message body")
		}
		for k, v := range m {
			if _, ok := v.(string); !ok {
				return errInvalidParameter("Message Structure - the value of %q must be a string", k)
			}
		}
	}
	return nil
}

// structuredMessage returns the message for a protocol or platform key.
func structuredMessage(in *PublishInput, key string) string {
	if in.MessageStructure != "json" {
		return in.Message
	}
	var m map[string]string
	_ = json.Unmarshal([]byte(in.Message), &m)
	if v, ok := m[key]; ok {
		return v
	}
	return m["default"]
}

func (e *Engine) publishTx(tx kv.Tx, in *PublishInput) (*PublishOutput, error) {
	out := &PublishOutput{MessageID: newUUID()}
	switch {
	case in.TopicARN != "":
		return e.publishTopicTx(tx, in, out)
	case in.PhoneNumber != "":
		if !phoneRe.MatchString(in.PhoneNumber) {
			return nil, errInvalidParameter("PhoneNumber Reason: must be in E.164 format")
		}
		if _, err := tx.Get(bucketOptOut, in.PhoneNumber); err == nil {
			return nil, errOptedOut(in.PhoneNumber)
		}
		t := e.newTask(in, out.MessageID, ProtocolSMS, in.PhoneNumber)
		t.Body = structuredMessage(in, ProtocolSMS)
		t.SMSType = smsType(in)
		out.Deliveries = 1
		return out, e.enqueueTx(tx, t)
	case in.TargetUserID != "":
		eps, err := e.userEndpointsTx(tx, in.TargetUserID)
		if err != nil {
			return nil, err
		}
		for _, ep := range eps {
			if !ep.Enabled {
				continue
			}
			t, err := e.endpointTask(tx, in, out.MessageID, ep)
			if err != nil {
				continue
			}
			t.UserID = in.TargetUserID
			if err := e.enqueueTx(tx, t); err != nil {
				return nil, err
			}
			out.Deliveries++
		}
		return out, nil
	}
	p := e.ParseARN(in.TargetARN)
	switch p.Kind {
	case ARNEndpoint:
	case ARNUser:
		in2 := *in
		in2.TargetARN, in2.TargetUserID = "", p.User
		return e.publishTx(tx, &in2)
	case ARNTopic:
		in2 := *in
		in2.TargetARN, in2.TopicARN = "", in.TargetARN
		return e.publishTopicTx(tx, &in2, out)
	default:
		return nil, errInvalidParameter("TargetArn Reason: not a valid endpoint ARN")
	}
	var ep Endpoint
	if err := kv.GetJSON(tx, bucketEndpoints, endpointKey(p.Platform, p.App, p.Endpoint), &ep); err != nil {
		if isNotFound(err) {
			return nil, errNotFound("Endpoint does not exist")
		}
		return nil, err
	}
	if !ep.Enabled {
		return nil, errEndpointDisabled(ep.ARN)
	}
	t, err := e.endpointTask(tx, in, out.MessageID, &ep)
	if err != nil {
		return nil, err
	}
	out.Deliveries = 1
	return out, e.enqueueTx(tx, t)
}

func smsType(in *PublishInput) string {
	if a, ok := in.Attributes["AWS.SNS.SMS.SMSType"]; ok {
		return a.StringValue
	}
	return ""
}

func (e *Engine) userEndpointsTx(tx kv.Tx, userID string) ([]*Endpoint, error) {
	entries, err := tx.List(bucketUserEndpoints, userID+"\x00")
	if err != nil {
		return nil, err
	}
	var out []*Endpoint
	for _, en := range entries {
		p := e.ParseARN(string(en.Value))
		var ep Endpoint
		if err := kv.GetJSON(tx, bucketEndpoints, endpointKey(p.Platform, p.App, p.Endpoint), &ep); err == nil {
			out = append(out, &ep)
		}
	}
	return out, nil
}

// endpointTask builds the delivery of a message to a device.
func (e *Engine) endpointTask(tx kv.Tx, in *PublishInput, messageID string, ep *Endpoint) (*task, error) {
	p := e.ParseARN(ep.ARN)
	var app PlatformApplication
	if err := kv.GetJSON(tx, bucketApps, appKey(p.Platform, p.App), &app); err != nil {
		if isNotFound(err) {
			return nil, errNotFound("PlatformApplication does not exist")
		}
		return nil, err
	}
	if !app.Enabled() {
		return nil, errPlatformApplicationDisabled(app.ARN)
	}
	t := e.newTask(in, messageID, ProtocolApplication, ep.Token)
	t.Platform = app.Platform
	t.EndpointARN = ep.ARN
	t.ApplicationARN = app.ARN
	t.UserID = ep.UserID
	t.Body = platformPayload(in, app.Platform)
	return t, nil
}

// platformPayload returns the push payload of a platform. A
// platform-specific entry of a MessageStructure=json message is passed as
// is; otherwise the default message becomes a displayable notification
// (title = Subject).
func platformPayload(in *PublishInput, platform string) string {
	if in.MessageStructure == "json" {
		var m map[string]string
		_ = json.Unmarshal([]byte(in.Message), &m)
		if v, ok := m[platform]; ok {
			return v
		}
		if platform == PlatformAPNSSandbox {
			if v, ok := m[PlatformAPNS]; ok {
				return v
			}
		}
	}
	msg := structuredMessage(in, "default")
	switch platform {
	case PlatformAPNS, PlatformAPNSSandbox:
		var alert any = msg
		if in.Subject != "" {
			alert = map[string]string{"title": in.Subject, "body": msg}
		}
		data, _ := json.Marshal(map[string]any{"aps": map[string]any{"alert": alert, "sound": "default"}})
		return string(data)
	case PlatformGCM:
		notification := map[string]string{"body": msg}
		if in.Subject != "" {
			notification["title"] = in.Subject
		}
		data, _ := json.Marshal(map[string]any{"notification": notification, "data": map[string]string{"default": msg}})
		return string(data)
	default:
		data, _ := json.Marshal(map[string]string{"title": in.Subject, "body": msg})
		return string(data)
	}
}

func (e *Engine) publishTopicTx(tx kv.Tx, in *PublishInput, out *PublishOutput) (*PublishOutput, error) {
	p := e.ParseARN(in.TopicARN)
	if p.Kind != ARNTopic {
		return nil, errInvalidParameter("TopicArn")
	}
	var topic Topic
	if err := kv.GetJSON(tx, bucketTopics, p.Topic, &topic); err != nil {
		if isNotFound(err) {
			return nil, errNotFound("Topic does not exist")
		}
		return nil, err
	}
	if topic.FIFO() {
		if in.GroupID == "" {
			return nil, errInvalidParameter("The MessageGroupId parameter is required for FIFO topics")
		}
		if in.DeduplicationID == "" {
			if topic.Attributes["ContentBasedDeduplication"] != "true" {
				return nil, errInvalidParameter("The topic should either have ContentBasedDeduplication enabled or MessageDeduplicationId provided explicitly")
			}
			in.DeduplicationID = sha256Hex(in.Message)
		}
		dedupKey := topic.Name + "/" + in.DeduplicationID
		var prev dedupEntry
		if err := kv.GetJSON(tx, bucketDedup, dedupKey, &prev); err == nil && e.now().Before(prev.Expires) {
			out.MessageID, out.SequenceNumber = prev.MessageID, prev.SequenceNumber
			return out, nil
		}
		topic.Sequence++
		out.SequenceNumber = fmt.Sprintf("%020d", topic.Sequence)
		if err := kv.PutJSON(tx, bucketTopics, topic.Name, &topic); err != nil {
			return nil, err
		}
		if err := kv.PutJSON(tx, bucketDedup, dedupKey, dedupEntry{MessageID: out.MessageID, SequenceNumber: out.SequenceNumber, Expires: e.now().Add(dedupWindow)}); err != nil {
			return nil, err
		}
	} else if in.GroupID != "" || in.DeduplicationID != "" {
		return nil, errInvalidParameter("MessageGroupId and MessageDeduplicationId are only valid for FIFO topics")
	}

	subs, err := kv.ListJSON[*Subscription](tx, bucketSubscriptions, topic.Name+"/")
	if err != nil {
		return nil, err
	}
	now := e.now()
	for _, s := range subs {
		if s.Pending || !subscriptionMatches(s, in) {
			continue
		}
		t, err := e.subscriptionTask(tx, &topic, s, in, out, now)
		if err != nil || t == nil {
			continue
		}
		if err := e.enqueueTx(tx, t); err != nil {
			return nil, err
		}
		out.Deliveries++
	}
	return out, nil
}

type dedupEntry struct {
	MessageID      string    `json:"messageId"`
	SequenceNumber string    `json:"sequenceNumber"`
	Expires        time.Time `json:"expires"`
}

func (e *Engine) subscriptionTask(tx kv.Tx, topic *Topic, s *Subscription, in *PublishInput, out *PublishOutput, now time.Time) (*task, error) {
	raw := s.Attributes["RawMessageDelivery"] == "true"
	msg := structuredMessage(in, s.Protocol)
	if s.Protocol == ProtocolApplication {
		p := e.ParseARN(s.Endpoint)
		var ep Endpoint
		if err := kv.GetJSON(tx, bucketEndpoints, endpointKey(p.Platform, p.App, p.Endpoint), &ep); err != nil || !ep.Enabled {
			return nil, err
		}
		t, err := e.endpointTask(tx, in, out.MessageID, &ep)
		if err != nil {
			return nil, err
		}
		t.TopicARN, t.SubscriptionARN = topic.ARN, s.ARN
		return t, nil
	}
	if s.Protocol == ProtocolSMS {
		if _, err := tx.Get(bucketOptOut, s.Endpoint); err == nil {
			return nil, nil
		}
	}
	t := e.newTask(in, out.MessageID, s.Protocol, s.Endpoint)
	t.TopicARN, t.SubscriptionARN = topic.ARN, s.ARN
	t.Raw = raw
	t.SequenceNumber = out.SequenceNumber
	t.RedrivePolicy = s.Attributes["RedrivePolicy"]
	t.MaxAttempts = deliveryPolicyAttempts(s, topic)
	if topic.FIFO() {
		t.GroupID, t.DeduplicationID = in.GroupID, in.DeduplicationID
	}
	switch s.Protocol {
	case ProtocolEmail, ProtocolSMS:
		t.Body = msg
		t.SMSType = smsType(in)
		if s.Protocol == ProtocolEmail {
			t.Body = msg + e.emailFooter(s)
			t.Subject = emailSubject(in, topic)
		}
	default:
		if raw {
			t.Body = msg
		} else {
			env := e.notificationEnvelope(topic, s, in, out, msg, now)
			data, _ := json.Marshal(env)
			t.Body = string(data)
		}
		if s.Protocol == ProtocolEmailJSON {
			t.Subject = emailSubject(in, topic)
		}
		if s.Protocol == ProtocolHTTP || s.Protocol == ProtocolHTTPS {
			t.Headers = map[string]string{
				"x-amz-sns-message-type":     "Notification",
				"x-amz-sns-message-id":       out.MessageID,
				"x-amz-sns-topic-arn":        topic.ARN,
				"x-amz-sns-subscription-arn": s.ARN,
			}
			if raw {
				t.Headers["x-amz-sns-rawdelivery"] = "true"
			}
		}
	}
	return t, nil
}

func emailSubject(in *PublishInput, topic *Topic) string {
	if in.Subject != "" {
		return in.Subject
	}
	if dn := topic.Attributes["DisplayName"]; dn != "" {
		return dn + " Notification"
	}
	return "AWS Notification Message"
}

func (e *Engine) unsubscribeURL(subARN string) string {
	return e.opts.PublicURL + "/?Action=Unsubscribe&SubscriptionArn=" + url.QueryEscape(subARN) + "&Signature=" + e.UnsubscribeSignature(subARN)
}

func (e *Engine) emailFooter(s *Subscription) string {
	return "\n\n--\nIf you wish to stop receiving notifications from this topic, please click or visit the link below to unsubscribe:\n" +
		e.unsubscribeURL(s.ARN) + "\n"
}

func (e *Engine) notificationEnvelope(topic *Topic, s *Subscription, in *PublishInput, out *PublishOutput, msg string, now time.Time) *envelope {
	env := &envelope{
		Type: "Notification", MessageID: out.MessageID, TopicArn: topic.ARN, Subject: in.Subject, Message: msg,
		Timestamp: now.Format("2006-01-02T15:04:05.000Z"), SequenceNumber: out.SequenceNumber,
		UnsubscribeURL: e.unsubscribeURL(s.ARN),
	}
	if len(in.Attributes) > 0 {
		env.MessageAttributes = map[string]envelopeAttribute{}
		for k, a := range in.Attributes {
			v := a.StringValue
			if strings.HasPrefix(a.DataType, "Binary") {
				v = base64.StdEncoding.EncodeToString(a.BinaryValue)
			}
			env.MessageAttributes[k] = envelopeAttribute{Type: a.DataType, Value: v}
		}
	}
	e.sign(env, topic.Attributes["SignatureVersion"])
	return env
}

// enqueueConfirmation queues the SubscriptionConfirmation of a subscription.
func (e *Engine) enqueueConfirmation(tx kv.Tx, topic *Topic, s *Subscription, token string) error {
	confirmURL := e.opts.PublicURL + "/?Action=ConfirmSubscription&TopicArn=" + url.QueryEscape(topic.ARN) + "&Token=" + token
	messageID := newUUID()
	t := &task{
		ID: newUUID(), MessageID: messageID, Protocol: s.Protocol, Target: s.Endpoint,
		TopicARN: topic.ARN, SubscriptionARN: s.ARN, CreatedAt: e.now(), Confirmation: true, MaxAttempts: 3,
	}
	text := "You have chosen to subscribe to the topic " + topic.ARN + ".\nTo confirm the subscription, visit the SubscribeURL included in this message."
	switch s.Protocol {
	case ProtocolEmail:
		t.Subject = "AWS Notification - Subscription Confirmation"
		t.Body = "You have chosen to subscribe to the topic:\n" + topic.ARN +
			"\n\nTo confirm this subscription, click or visit the link below (If this was in error no action is necessary):\n" + confirmURL + "\n"
	default:
		env := &envelope{
			Type: "SubscriptionConfirmation", MessageID: messageID, Token: token, TopicArn: topic.ARN,
			Message: text, SubscribeURL: confirmURL, Timestamp: e.now().Format("2006-01-02T15:04:05.000Z"),
		}
		e.sign(env, topic.Attributes["SignatureVersion"])
		data, _ := json.Marshal(env)
		t.Body = string(data)
		if s.Protocol == ProtocolEmailJSON {
			t.Subject = "AWS Notification - Subscription Confirmation"
		} else {
			t.Headers = map[string]string{
				"x-amz-sns-message-type": "SubscriptionConfirmation",
				"x-amz-sns-message-id":   messageID,
				"x-amz-sns-topic-arn":    topic.ARN,
			}
		}
	}
	return e.enqueueTx(tx, t)
}

// deliveryPolicyAttempts reads numRetries from the subscription or topic
// HTTP delivery policy (0 = engine default).
func deliveryPolicyAttempts(s *Subscription, topic *Topic) int {
	if s.Protocol != ProtocolHTTP && s.Protocol != ProtocolHTTPS {
		return 0
	}
	for _, doc := range []string{s.Attributes["DeliveryPolicy"], topic.Attributes["DeliveryPolicy"]} {
		if doc == "" {
			continue
		}
		var p struct {
			HealthyRetryPolicy struct {
				NumRetries *int `json:"numRetries"`
			} `json:"healthyRetryPolicy"`
			HTTP struct {
				DefaultHealthyRetryPolicy struct {
					NumRetries *int `json:"numRetries"`
				} `json:"defaultHealthyRetryPolicy"`
			} `json:"http"`
		}
		if json.Unmarshal([]byte(doc), &p) != nil {
			continue
		}
		if n := p.HealthyRetryPolicy.NumRetries; n != nil {
			return *n + 1
		}
		if n := p.HTTP.DefaultHealthyRetryPolicy.NumRetries; n != nil {
			return *n + 1
		}
	}
	return 0
}
