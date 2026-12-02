package tests

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/sns"
	"github.com/tguidoux/openaws/pkgs/v1/sns/delivery"
)

func TestNewRequiresSecret(t *testing.T) {
	_, err := sns.New(memory.New(), sns.Options{Region: region, AccountID: account})
	assert.Error(t, err)
}

func TestTopicLifecycle(t *testing.T) {
	f := newFixture(t)
	topic := f.topic(t, "orders", map[string]string{"DisplayName": "Orders"})
	assert.Equal(t, "arn:aws:sns:us-east-1:123456789012:orders", topic.ARN)

	again, err := f.e.CreateTopic("orders", map[string]string{"DisplayName": "Orders"}, nil)
	require.NoError(t, err, "CreateTopic is idempotent")
	assert.Equal(t, topic.ARN, again.ARN)
	_, err = f.e.CreateTopic("orders", map[string]string{"DisplayName": "Other"}, nil)
	assert.Equal(t, "InvalidParameter", errCode(err))

	attrs, err := f.e.TopicAttributes(topic.ARN)
	require.NoError(t, err)
	assert.Equal(t, "Orders", attrs["DisplayName"])
	assert.Equal(t, account, attrs["Owner"])
	assert.Contains(t, attrs["Policy"], "__default_policy_ID")

	require.NoError(t, f.e.SetTopicAttribute(topic.ARN, "DisplayName", "New"))
	require.NoError(t, f.e.TagResource(topic.ARN, map[string]string{"env": "dev"}))
	tags, err := f.e.ListTags(topic.ARN)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"env": "dev"}, tags)

	topics, next, err := f.e.ListTopics(sns.Page{})
	require.NoError(t, err)
	assert.Len(t, topics, 1)
	assert.Empty(t, next)

	require.NoError(t, f.e.DeleteTopic(topic.ARN))
	_, err = f.e.GetTopic(topic.ARN)
	assert.Equal(t, "NotFound", errCode(err))
	require.NoError(t, f.e.DeleteTopic(topic.ARN), "deleting a missing topic succeeds")
}

func TestTopicValidation(t *testing.T) {
	f := newFixture(t)
	_, err := f.e.CreateTopic("bad name", nil, nil)
	assert.Equal(t, "InvalidParameter", errCode(err))
	_, err = f.e.CreateTopic("events", map[string]string{"FifoTopic": "true"}, nil)
	assert.Equal(t, "InvalidParameter", errCode(err), "FIFO names end with .fifo")
	_, err = f.e.CreateTopic("events.fifo", nil, nil)
	assert.Equal(t, "InvalidParameter", errCode(err))
	_, err = f.e.CreateTopic("events", map[string]string{"Nope": "x"}, nil)
	assert.Equal(t, "InvalidParameter", errCode(err))
}

func TestListTopicsPagination(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < 150; i++ {
		f.topic(t, "t"+strings.Repeat("a", i%5)+string(rune('a'+i%26))+string(rune('a'+i/26)), nil)
	}
	first, next, err := f.e.ListTopics(sns.Page{})
	require.NoError(t, err)
	assert.Len(t, first, 100)
	require.NotEmpty(t, next)
	second, next2, err := f.e.ListTopics(sns.Page{NextToken: next})
	require.NoError(t, err)
	assert.Len(t, second, 50)
	assert.Empty(t, next2)
	assert.Greater(t, second[0].ARN, first[99].ARN)
}

func TestPermissions(t *testing.T) {
	f := newFixture(t)
	topic := f.topic(t, "shared", nil)
	require.NoError(t, f.e.AddPermission(topic.ARN, "partner", []string{"111122223333"}, []string{"Publish"}))
	assert.Equal(t, "InvalidParameter", errCode(f.e.AddPermission(topic.ARN, "partner", []string{"1"}, []string{"Publish"})))
	attrs, _ := f.e.TopicAttributes(topic.ARN)
	assert.Contains(t, attrs["Policy"], "arn:aws:iam::111122223333:root")
	assert.Contains(t, attrs["Policy"], "SNS:Publish")
	require.NoError(t, f.e.RemovePermission(topic.ARN, "partner"))
	attrs, _ = f.e.TopicAttributes(topic.ARN)
	assert.NotContains(t, attrs["Policy"], "partner")
}

func TestSQSSubscriptionDelivery(t *testing.T) {
	f := newFixture(t)
	topic := f.topic(t, "orders", nil)
	queue := "arn:aws:sqs:us-east-1:123456789012:orders-q"
	res, err := f.e.Subscribe(topic.ARN, "sqs", queue, nil)
	require.NoError(t, err)
	assert.False(t, res.Subscription.Pending, "sqs subscriptions are confirmed immediately")

	out, err := f.e.Publish(&sns.PublishInput{TopicARN: topic.ARN, Message: "hello", Subject: "hi",
		Attributes: map[string]sns.MessageAttribute{"kind": {DataType: "String", StringValue: "created"}}})
	require.NoError(t, err)
	assert.Equal(t, 1, out.Deliveries)
	f.e.Flush()

	msgs := f.rec.all()
	require.Len(t, msgs, 1)
	assert.Equal(t, queue, msgs[0].Target)
	var env map[string]any
	require.NoError(t, json.Unmarshal([]byte(msgs[0].Body), &env))
	assert.Equal(t, "Notification", env["Type"])
	assert.Equal(t, "hello", env["Message"])
	assert.Equal(t, "hi", env["Subject"])
	assert.Equal(t, out.MessageID, env["MessageId"])
	assert.Equal(t, "http://sns.local/opensns/v1/signing-cert.pem", env["SigningCertURL"])
	assert.Contains(t, env["MessageAttributes"], "kind")
	require.NoError(t, f.e.VerifyEnvelope(msgs[0].Body), "notifications are signed")

	log, err := f.e.DeliveryLog(sns.LogFilter{MessageID: out.MessageID})
	require.NoError(t, err)
	require.Len(t, log, 1)
	assert.Equal(t, sns.StatusSuccess, log[0].Status)
}

func TestRawMessageDelivery(t *testing.T) {
	f := newFixture(t)
	topic := f.topic(t, "raw", nil)
	_, err := f.e.Subscribe(topic.ARN, "sqs", "arn:aws:sqs:us-east-1:123456789012:q", map[string]string{"RawMessageDelivery": "true"})
	require.NoError(t, err)
	_, err = f.e.Publish(&sns.PublishInput{TopicARN: topic.ARN, Message: `{"id":1}`})
	require.NoError(t, err)
	f.e.Flush()
	require.Len(t, f.rec.all(), 1)
	assert.Equal(t, `{"id":1}`, f.rec.all()[0].Body)
	assert.True(t, f.rec.all()[0].Raw)

	_, err = f.e.Subscribe(topic.ARN, "email", "a@example.com", map[string]string{"RawMessageDelivery": "true"})
	assert.Equal(t, "InvalidParameter", errCode(err))
}

func TestHTTPSubscriptionConfirmation(t *testing.T) {
	f := newFixture(t)
	topic := f.topic(t, "hooks", nil)
	res, err := f.e.Subscribe(topic.ARN, "https", "https://example.com/hook", nil)
	require.NoError(t, err)
	assert.True(t, res.Subscription.Pending)
	assert.Equal(t, sns.PendingARN, res.Subscription.PublicARN())

	f.e.Flush()
	msgs := f.rec.all()
	require.Len(t, msgs, 1)
	assert.Equal(t, "SubscriptionConfirmation", msgs[0].Headers["x-amz-sns-message-type"])
	var env map[string]string
	require.NoError(t, json.Unmarshal([]byte(msgs[0].Body), &env))
	require.NoError(t, f.e.VerifyEnvelope(msgs[0].Body))
	u, err := url.Parse(env["SubscribeURL"])
	require.NoError(t, err)
	assert.Equal(t, "ConfirmSubscription", u.Query().Get("Action"))
	assert.Equal(t, env["Token"], u.Query().Get("Token"))

	// Pending subscriptions receive nothing.
	_, err = f.e.Publish(&sns.PublishInput{TopicARN: topic.ARN, Message: "before"})
	require.NoError(t, err)
	f.e.Flush()
	assert.Len(t, f.rec.all(), 1)

	_, err = f.e.ConfirmSubscription(topic.ARN, "wrong", false)
	assert.Equal(t, "InvalidParameter", errCode(err))
	sub, err := f.e.ConfirmSubscription(topic.ARN, env["Token"], true)
	require.NoError(t, err)
	assert.False(t, sub.Pending)

	_, err = f.e.Publish(&sns.PublishInput{TopicARN: topic.ARN, Message: "after"})
	require.NoError(t, err)
	f.e.Flush()
	msgs = f.rec.all()
	require.Len(t, msgs, 2)
	assert.Equal(t, "Notification", msgs[1].Headers["x-amz-sns-message-type"])
	assert.Equal(t, sub.ARN, msgs[1].Headers["x-amz-sns-subscription-arn"])

	// Authenticated confirmations can't be removed through the public link.
	err = f.e.UnsubscribeWithSignature(sub.ARN, f.e.UnsubscribeSignature(sub.ARN))
	assert.Equal(t, "AuthorizationError", errCode(err))
}

func TestConfirmationTokenExpires(t *testing.T) {
	f := newFixture(t)
	topic := f.topic(t, "hooks", nil)
	res, err := f.e.Subscribe(topic.ARN, "http", "http://example.com/hook", nil)
	require.NoError(t, err)
	f.advance(73 * time.Hour)
	_, err = f.e.ConfirmSubscription(topic.ARN, res.Token, false)
	assert.Equal(t, "InvalidParameter", errCode(err))
}

func TestUnsubscribeWithSignature(t *testing.T) {
	f := newFixture(t)
	topic := f.topic(t, "t", nil)
	res, err := f.e.Subscribe(topic.ARN, "sqs", "arn:aws:sqs:us-east-1:123456789012:q", nil)
	require.NoError(t, err)
	arn := res.Subscription.ARN
	assert.Equal(t, "AuthorizationError", errCode(f.e.UnsubscribeWithSignature(arn, "bad")))
	require.NoError(t, f.e.UnsubscribeWithSignature(arn, f.e.UnsubscribeSignature(arn)))
	_, err = f.e.GetSubscription(arn)
	assert.Equal(t, "NotFound", errCode(err))
}

func TestFilterPolicyRouting(t *testing.T) {
	f := newFixture(t)
	topic := f.topic(t, "events", nil)
	_, err := f.e.Subscribe(topic.ARN, "sqs", "arn:aws:sqs:us-east-1:123456789012:big", map[string]string{
		"FilterPolicy": `{"amount":[{"numeric":[">=",100]}]}`,
	})
	require.NoError(t, err)
	_, err = f.e.Subscribe(topic.ARN, "sqs", "arn:aws:sqs:us-east-1:123456789012:eu", map[string]string{
		"FilterPolicy": `{"order":{"region":["eu-west-1"]}}`, "FilterPolicyScope": "MessageBody",
	})
	require.NoError(t, err)

	_, err = f.e.Publish(&sns.PublishInput{TopicARN: topic.ARN, Message: `{"order":{"region":"eu-west-1"}}`,
		Attributes: map[string]sns.MessageAttribute{"amount": {DataType: "Number", StringValue: "50"}}})
	require.NoError(t, err)
	_, err = f.e.Publish(&sns.PublishInput{TopicARN: topic.ARN, Message: `{"order":{"region":"us-east-1"}}`,
		Attributes: map[string]sns.MessageAttribute{"amount": {DataType: "Number", StringValue: "150"}}})
	require.NoError(t, err)
	f.e.Flush()

	targets := map[string]int{}
	for _, m := range f.rec.all() {
		targets[m.Target]++
	}
	assert.Equal(t, map[string]int{
		"arn:aws:sqs:us-east-1:123456789012:big": 1,
		"arn:aws:sqs:us-east-1:123456789012:eu":  1,
	}, targets)

	_, err = f.e.Subscribe(topic.ARN, "sqs", "arn:aws:sqs:us-east-1:123456789012:x", map[string]string{"FilterPolicy": `{"a":"b"}`})
	assert.Equal(t, "InvalidParameter", errCode(err))
}

func TestFIFOTopic(t *testing.T) {
	f := newFixture(t)
	topic := f.topic(t, "orders.fifo", map[string]string{"FifoTopic": "true", "ContentBasedDeduplication": "true"})
	_, err := f.e.Subscribe(topic.ARN, "https", "https://example.com", nil)
	assert.Equal(t, "InvalidParameter", errCode(err), "FIFO topics only deliver to SQS")
	_, err = f.e.Subscribe(topic.ARN, "sqs", "arn:aws:sqs:us-east-1:123456789012:q.fifo", nil)
	require.NoError(t, err)

	_, err = f.e.Publish(&sns.PublishInput{TopicARN: topic.ARN, Message: "m"})
	assert.Equal(t, "InvalidParameter", errCode(err), "MessageGroupId is required")

	first, err := f.e.Publish(&sns.PublishInput{TopicARN: topic.ARN, Message: "m", GroupID: "g"})
	require.NoError(t, err)
	assert.Equal(t, "00000000000000000001", first.SequenceNumber)
	dup, err := f.e.Publish(&sns.PublishInput{TopicARN: topic.ARN, Message: "m", GroupID: "g"})
	require.NoError(t, err)
	assert.Equal(t, first.MessageID, dup.MessageID, "content-based deduplication")
	assert.Zero(t, dup.Deliveries)

	f.advance(6 * time.Minute)
	later, err := f.e.Publish(&sns.PublishInput{TopicARN: topic.ARN, Message: "m", GroupID: "g"})
	require.NoError(t, err)
	assert.NotEqual(t, first.MessageID, later.MessageID)
	assert.Equal(t, "00000000000000000002", later.SequenceNumber)

	f.e.Flush()
	msgs := f.rec.all()
	require.Len(t, msgs, 2)
	assert.Equal(t, "g", msgs[0].GroupID)
	assert.NotEmpty(t, msgs[0].DeduplicationID)
}

func TestRetriesAndDeadLetter(t *testing.T) {
	f := newFixture(t)
	topic := f.topic(t, "flaky", nil)
	target := "arn:aws:sqs:us-east-1:123456789012:target"
	dlq := "arn:aws:sqs:us-east-1:123456789012:dlq"
	_, err := f.e.Subscribe(topic.ARN, "sqs", target, map[string]string{"RedrivePolicy": `{"deadLetterTargetArn":"` + dlq + `"}`})
	require.NoError(t, err)
	f.rec.fail = func(m *delivery.Message) error {
		if m.Target == target {
			return errors.New("temporarily down")
		}
		return nil
	}
	out, err := f.e.Publish(&sns.PublishInput{TopicARN: topic.ARN, Message: "m"})
	require.NoError(t, err)

	f.e.Flush()
	assert.Equal(t, 1, f.e.PendingDeliveries(), "failed delivery is rescheduled")
	log, _ := f.e.DeliveryLog(sns.LogFilter{MessageID: out.MessageID})
	assert.Equal(t, sns.StatusRetrying, log[0].Status)

	f.advance(time.Second)
	f.e.Flush()
	f.advance(2 * time.Second)
	f.e.Flush()
	assert.Zero(t, f.e.PendingDeliveries())

	log, _ = f.e.DeliveryLog(sns.LogFilter{MessageID: out.MessageID})
	assert.Equal(t, sns.StatusDLQ, log[0].Status)
	assert.Equal(t, 3, log[0].Attempts)
	msgs := f.rec.all()
	require.Len(t, msgs, 1)
	assert.Equal(t, dlq, msgs[0].Target)
}

func TestPermanentFailureNotRetried(t *testing.T) {
	f := newFixture(t)
	topic := f.topic(t, "t", nil)
	_, err := f.e.Subscribe(topic.ARN, "sqs", "arn:aws:sqs:us-east-1:123456789012:gone", nil)
	require.NoError(t, err)
	f.rec.fail = func(*delivery.Message) error { return delivery.Permanent(errors.New("queue does not exist")) }
	out, err := f.e.Publish(&sns.PublishInput{TopicARN: topic.ARN, Message: "m"})
	require.NoError(t, err)
	f.e.Flush()
	assert.Zero(t, f.e.PendingDeliveries())
	log, _ := f.e.DeliveryLog(sns.LogFilter{MessageID: out.MessageID})
	assert.Equal(t, sns.StatusFailed, log[0].Status)
	assert.Equal(t, 1, log[0].Attempts)
}

func TestPublishValidation(t *testing.T) {
	f := newFixture(t)
	topic := f.topic(t, "t", nil)
	cases := map[string]*sns.PublishInput{
		"no target":       {Message: "m"},
		"two targets":     {TopicARN: topic.ARN, PhoneNumber: "+15555550100", Message: "m"},
		"empty message":   {TopicARN: topic.ARN},
		"no default":      {TopicARN: topic.ARN, Message: `{"sqs":"x"}`, MessageStructure: "json"},
		"bad json":        {TopicARN: topic.ARN, Message: `nope`, MessageStructure: "json"},
		"bad number attr": {TopicARN: topic.ARN, Message: "m", Attributes: map[string]sns.MessageAttribute{"n": {DataType: "Number", StringValue: "x"}}},
		"bad attr type":   {TopicARN: topic.ARN, Message: "m", Attributes: map[string]sns.MessageAttribute{"n": {DataType: "Blob", StringValue: "x"}}},
		"group on std":    {TopicARN: topic.ARN, Message: "m", GroupID: "g"},
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := f.e.Publish(in)
			assert.Error(t, err)
		})
	}
	_, err := f.e.Publish(&sns.PublishInput{TopicARN: f.e.TopicARN("missing"), Message: "m"})
	assert.Equal(t, "NotFound", errCode(err))
}

func TestMessageStructurePerProtocol(t *testing.T) {
	f := newFixture(t)
	topic := f.topic(t, "multi", nil)
	_, err := f.e.Subscribe(topic.ARN, "sms", "+15555550100", nil)
	require.NoError(t, err)
	_, err = f.e.Subscribe(topic.ARN, "sqs", "arn:aws:sqs:us-east-1:123456789012:q", map[string]string{"RawMessageDelivery": "true"})
	require.NoError(t, err)
	_, err = f.e.Publish(&sns.PublishInput{TopicARN: topic.ARN, MessageStructure: "json", Message: `{"default":"d","sms":"short"}`})
	require.NoError(t, err)
	f.e.Flush()
	bodies := map[string]string{}
	for _, m := range f.rec.all() {
		bodies[m.Protocol] = m.Body
	}
	assert.Equal(t, "short", bodies["sms"])
	assert.Equal(t, "d", bodies["sqs"])
}

func TestPublishBatch(t *testing.T) {
	f := newFixture(t)
	topic := f.topic(t, "t", nil)
	res, err := f.e.PublishBatch(topic.ARN, []sns.BatchEntry{
		{ID: "1", PublishInput: sns.PublishInput{Message: "a"}},
		{ID: "2", PublishInput: sns.PublishInput{Message: ""}},
	})
	require.NoError(t, err)
	assert.Len(t, res.Successful, 1)
	require.Len(t, res.Failed, 1)
	assert.Equal(t, "2", res.Failed[0].ID)
	assert.True(t, res.Failed[0].SenderFault)

	_, err = f.e.PublishBatch(topic.ARN, nil)
	assert.Equal(t, "EmptyBatchRequest", errCode(err))
	_, err = f.e.PublishBatch(topic.ARN, []sns.BatchEntry{{ID: "a", PublishInput: sns.PublishInput{Message: "x"}}, {ID: "a", PublishInput: sns.PublishInput{Message: "y"}}})
	assert.Equal(t, "BatchEntryIdsNotDistinct", errCode(err))
}

func TestSMSOptOut(t *testing.T) {
	f := newFixture(t)
	phone := "+15555550100"
	require.NoError(t, f.e.OptOut(phone))
	out, err := f.e.IsOptedOut(phone)
	require.NoError(t, err)
	assert.True(t, out)
	_, err = f.e.Publish(&sns.PublishInput{PhoneNumber: phone, Message: "m"})
	assert.Equal(t, "InvalidParameter", errCode(err))

	phones, _, err := f.e.ListOptedOut(sns.Page{})
	require.NoError(t, err)
	assert.Equal(t, []string{phone}, phones)

	require.NoError(t, f.e.OptIn(phone))
	_, err = f.e.Publish(&sns.PublishInput{PhoneNumber: phone, Message: "m",
		Attributes: map[string]sns.MessageAttribute{"AWS.SNS.SMS.SMSType": {DataType: "String", StringValue: "Transactional"}}})
	require.NoError(t, err)
	f.e.Flush()
	msgs := f.rec.all()
	require.Len(t, msgs, 1)
	assert.Equal(t, "sms", msgs[0].Protocol)
	assert.Equal(t, "Transactional", msgs[0].MessageAttributes["AWS.SNS.SMS.SMSType"].StringValue)
}

func TestSMSAttributes(t *testing.T) {
	f := newFixture(t)
	attrs, err := f.e.SMSAttributes(nil)
	require.NoError(t, err)
	assert.Equal(t, "Promotional", attrs["DefaultSMSType"])
	require.NoError(t, f.e.SetSMSAttributes(map[string]string{"DefaultSMSType": "Transactional", "DefaultSenderID": "ACME"}))
	attrs, err = f.e.SMSAttributes([]string{"DefaultSenderID"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"DefaultSenderID": "ACME"}, attrs)
	assert.Error(t, f.e.SetSMSAttributes(map[string]string{"Bogus": "1"}))
}

func TestPipelineStartStop(t *testing.T) {
	f := newFixture(t)
	*f.clock = time.Now().UTC()
	topic := f.topic(t, "async", nil)
	_, err := f.e.Subscribe(topic.ARN, "sqs", "arn:aws:sqs:us-east-1:123456789012:q", nil)
	require.NoError(t, err)
	f.e.Start()
	defer f.e.Stop()
	_, err = f.e.Publish(&sns.PublishInput{TopicARN: topic.ARN, Message: "m"})
	require.NoError(t, err)
	assert.Eventually(t, func() bool { return len(f.rec.all()) == 1 }, 2*time.Second, 10*time.Millisecond)
}

func TestDeliveryLogTrim(t *testing.T) {
	rec := &recorder{}
	e, err := sns.New(memory.New(), sns.Options{
		Region: region, AccountID: account, Secret: "s", LogSize: 5,
		Providers: map[string]delivery.Provider{"sqs": rec},
	})
	require.NoError(t, err)
	topic, err := e.CreateTopic("t", nil, nil)
	require.NoError(t, err)
	_, err = e.Subscribe(topic.ARN, "sqs", "arn:aws:sqs:us-east-1:123456789012:q", nil)
	require.NoError(t, err)
	for i := 0; i < 12; i++ {
		_, err := e.Publish(&sns.PublishInput{TopicARN: topic.ARN, Message: "m"})
		require.NoError(t, err)
	}
	e.Flush()
	log, err := e.DeliveryLog(sns.LogFilter{})
	require.NoError(t, err)
	assert.Len(t, log, 5)
}
