package handlers

import (
	"net/http"
	"sort"

	"github.com/tguidoux/openaws/pkgs/v1/sns"
)

// action runs one SNS action and returns its result shape (nil for actions
// without a result).
type action func(h *Handler, p params) (any, error)

// actions maps every supported SNS action.
var actions = map[string]action{
	// Topics
	"CreateTopic":         createTopic,
	"DeleteTopic":         deleteTopic,
	"ListTopics":          listTopics,
	"GetTopicAttributes":  getTopicAttributes,
	"SetTopicAttributes":  setTopicAttributes,
	"AddPermission":       addPermission,
	"RemovePermission":    removePermission,
	"TagResource":         tagResource,
	"UntagResource":       untagResource,
	"ListTagsForResource": listTagsForResource,
	// Subscriptions
	"Subscribe":                 subscribe,
	"ConfirmSubscription":       confirmSubscription,
	"Unsubscribe":               unsubscribe,
	"ListSubscriptions":         listSubscriptions,
	"ListSubscriptionsByTopic":  listSubscriptionsByTopic,
	"GetSubscriptionAttributes": getSubscriptionAttributes,
	"SetSubscriptionAttributes": setSubscriptionAttributes,
	// Publishing
	"Publish":      publish,
	"PublishBatch": publishBatch,
	// Mobile push
	"CreatePlatformApplication":          createPlatformApplication,
	"DeletePlatformApplication":          deletePlatformApplication,
	"GetPlatformApplicationAttributes":   getPlatformApplicationAttributes,
	"SetPlatformApplicationAttributes":   setPlatformApplicationAttributes,
	"ListPlatformApplications":           listPlatformApplications,
	"CreatePlatformEndpoint":             createPlatformEndpoint,
	"DeleteEndpoint":                     deleteEndpoint,
	"GetEndpointAttributes":              getEndpointAttributes,
	"SetEndpointAttributes":              setEndpointAttributes,
	"ListEndpointsByPlatformApplication": listEndpointsByPlatformApplication,
	// SMS
	"CheckIfPhoneNumberIsOptedOut": checkIfPhoneNumberIsOptedOut,
	"ListPhoneNumbersOptedOut":     listPhoneNumbersOptedOut,
	"OptInPhoneNumber":             optInPhoneNumber,
	"GetSMSAttributes":             getSMSAttributes,
	"SetSMSAttributes":             setSMSAttributes,
}

func required(p params, names ...string) error {
	for _, n := range names {
		if p.str(n) == "" {
			return &sns.Error{Code: "InvalidParameter", Message: "Invalid parameter: " + n + " Reason: no value for required parameter", Status: http.StatusBadRequest}
		}
	}
	return nil
}

func page(p params) sns.Page { return sns.Page{NextToken: p.str("NextToken")} }

// ---------------------------------------------------------------------------
// Topics
// ---------------------------------------------------------------------------

func createTopic(h *Handler, p params) (any, error) {
	if err := required(p, "Name"); err != nil {
		return nil, err
	}
	attrs := p.attrs("Attributes")
	if dp := p.str("DataProtectionPolicy"); dp != "" {
		attrs["DataProtectionPolicy"] = dp
	}
	t, err := h.engine.CreateTopic(p.str("Name"), attrs, p.tags("Tags"))
	if err != nil {
		return nil, err
	}
	return &xmlTopicArn{TopicArn: t.ARN}, nil
}

func deleteTopic(h *Handler, p params) (any, error) {
	if err := required(p, "TopicArn"); err != nil {
		return nil, err
	}
	return nil, h.engine.DeleteTopic(p.str("TopicArn"))
}

func listTopics(h *Handler, p params) (any, error) {
	topics, next, err := h.engine.ListTopics(page(p))
	if err != nil {
		return nil, err
	}
	out := &xmlListTopics{Topics: []xmlTopic{}, NextToken: next}
	for _, t := range topics {
		out.Topics = append(out.Topics, xmlTopic{TopicArn: t.ARN})
	}
	return out, nil
}

func getTopicAttributes(h *Handler, p params) (any, error) {
	if err := required(p, "TopicArn"); err != nil {
		return nil, err
	}
	attrs, err := h.engine.TopicAttributes(p.str("TopicArn"))
	if err != nil {
		return nil, err
	}
	return &xmlAttributes{Attributes: attrs}, nil
}

func setTopicAttributes(h *Handler, p params) (any, error) {
	if err := required(p, "TopicArn", "AttributeName"); err != nil {
		return nil, err
	}
	return nil, h.engine.SetTopicAttribute(p.str("TopicArn"), p.str("AttributeName"), p.str("AttributeValue"))
}

func addPermission(h *Handler, p params) (any, error) {
	if err := required(p, "TopicArn", "Label"); err != nil {
		return nil, err
	}
	return nil, h.engine.AddPermission(p.str("TopicArn"), p.str("Label"), p.list("AWSAccountId"), p.list("ActionName"))
}

func removePermission(h *Handler, p params) (any, error) {
	if err := required(p, "TopicArn", "Label"); err != nil {
		return nil, err
	}
	return nil, h.engine.RemovePermission(p.str("TopicArn"), p.str("Label"))
}

func tagResource(h *Handler, p params) (any, error) {
	if err := required(p, "ResourceArn"); err != nil {
		return nil, err
	}
	return nil, h.engine.TagResource(p.str("ResourceArn"), p.tags("Tags"))
}

func untagResource(h *Handler, p params) (any, error) {
	if err := required(p, "ResourceArn"); err != nil {
		return nil, err
	}
	return nil, h.engine.UntagResource(p.str("ResourceArn"), p.list("TagKeys"))
}

func listTagsForResource(h *Handler, p params) (any, error) {
	if err := required(p, "ResourceArn"); err != nil {
		return nil, err
	}
	tags, err := h.engine.ListTags(p.str("ResourceArn"))
	if err != nil {
		return nil, err
	}
	out := &xmlListTags{Tags: []xmlTag{}}
	for _, k := range sortedKeys(tags) {
		out.Tags = append(out.Tags, xmlTag{Key: k, Value: tags[k]})
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Subscriptions
// ---------------------------------------------------------------------------

func subscribe(h *Handler, p params) (any, error) {
	if err := required(p, "TopicArn", "Protocol"); err != nil {
		return nil, err
	}
	res, err := h.engine.Subscribe(p.str("TopicArn"), p.str("Protocol"), p.str("Endpoint"), p.attrs("Attributes"))
	if err != nil {
		return nil, err
	}
	arn := res.Subscription.PublicARN()
	if p.str("ReturnSubscriptionArn") == "true" {
		arn = res.Subscription.ARN
	}
	return &xmlSubscriptionArn{SubscriptionArn: arn}, nil
}

func confirmSubscription(h *Handler, p params) (any, error) {
	if err := required(p, "TopicArn", "Token"); err != nil {
		return nil, err
	}
	s, err := h.engine.ConfirmSubscription(p.str("TopicArn"), p.str("Token"), p.str("AuthenticateOnUnsubscribe") == "true")
	if err != nil {
		return nil, err
	}
	return &xmlSubscriptionArn{SubscriptionArn: s.ARN}, nil
}

func unsubscribe(h *Handler, p params) (any, error) {
	if err := required(p, "SubscriptionArn"); err != nil {
		return nil, err
	}
	return nil, h.engine.Unsubscribe(p.str("SubscriptionArn"))
}

func subscriptionShapes(subs []*sns.Subscription) []xmlSubscription {
	out := []xmlSubscription{}
	for _, s := range subs {
		out = append(out, xmlSubscription{SubscriptionArn: s.PublicARN(), Owner: s.Owner, Protocol: s.Protocol, Endpoint: s.Endpoint, TopicArn: s.TopicARN})
	}
	return out
}

func listSubscriptions(h *Handler, p params) (any, error) {
	subs, next, err := h.engine.ListSubscriptions(page(p))
	if err != nil {
		return nil, err
	}
	return &xmlListSubscriptions{Subscriptions: subscriptionShapes(subs), NextToken: next}, nil
}

func listSubscriptionsByTopic(h *Handler, p params) (any, error) {
	if err := required(p, "TopicArn"); err != nil {
		return nil, err
	}
	subs, next, err := h.engine.ListSubscriptionsByTopic(p.str("TopicArn"), page(p))
	if err != nil {
		return nil, err
	}
	return &xmlListSubscriptions{Subscriptions: subscriptionShapes(subs), NextToken: next}, nil
}

func getSubscriptionAttributes(h *Handler, p params) (any, error) {
	if err := required(p, "SubscriptionArn"); err != nil {
		return nil, err
	}
	attrs, err := h.engine.SubscriptionAttributes(p.str("SubscriptionArn"))
	if err != nil {
		return nil, err
	}
	return &xmlAttributes{Attributes: attrs}, nil
}

func setSubscriptionAttributes(h *Handler, p params) (any, error) {
	if err := required(p, "SubscriptionArn", "AttributeName"); err != nil {
		return nil, err
	}
	return nil, h.engine.SetSubscriptionAttribute(p.str("SubscriptionArn"), p.str("AttributeName"), p.str("AttributeValue"))
}

// ---------------------------------------------------------------------------
// Publishing
// ---------------------------------------------------------------------------

func publishInput(p params) (*sns.PublishInput, error) {
	attrs, err := p.messageAttributes("MessageAttributes")
	if err != nil {
		return nil, err
	}
	return &sns.PublishInput{
		TopicARN: p.str("TopicArn"), TargetARN: p.str("TargetArn"), PhoneNumber: p.str("PhoneNumber"),
		TargetUserID: p.str("TargetUserId"), Message: p.str("Message"), Subject: p.str("Subject"),
		MessageStructure: p.str("MessageStructure"), Attributes: attrs,
		GroupID: p.str("MessageGroupId"), DeduplicationID: p.str("MessageDeduplicationId"),
	}, nil
}

func publish(h *Handler, p params) (any, error) {
	in, err := publishInput(p)
	if err != nil {
		return nil, err
	}
	out, err := h.engine.Publish(in)
	if err != nil {
		return nil, err
	}
	return &xmlPublish{MessageID: out.MessageID, SequenceNumber: out.SequenceNumber}, nil
}

func publishBatch(h *Handler, p params) (any, error) {
	if err := required(p, "TopicArn"); err != nil {
		return nil, err
	}
	var entries []sns.BatchEntry
	for _, e := range p.batchEntries("PublishBatchRequestEntries") {
		in, err := publishInput(e)
		if err != nil {
			return nil, err
		}
		in.TopicARN, in.TargetARN, in.PhoneNumber, in.TargetUserID = "", "", "", ""
		entries = append(entries, sns.BatchEntry{ID: e.str("Id"), PublishInput: *in})
	}
	res, err := h.engine.PublishBatch(p.str("TopicArn"), entries)
	if err != nil {
		return nil, err
	}
	out := &xmlPublishBatch{Successful: []xmlBatchSuccess{}, Failed: []xmlBatchFailure{}}
	for _, s := range res.Successful {
		out.Successful = append(out.Successful, xmlBatchSuccess{ID: s.ID, MessageID: s.MessageID, SequenceNumber: s.SequenceNumber})
	}
	for _, f := range res.Failed {
		out.Failed = append(out.Failed, xmlBatchFailure{ID: f.ID, Code: f.Code, Message: f.Message, SenderFault: f.SenderFault})
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Mobile push
// ---------------------------------------------------------------------------

func createPlatformApplication(h *Handler, p params) (any, error) {
	if err := required(p, "Name", "Platform"); err != nil {
		return nil, err
	}
	app, err := h.engine.CreatePlatformApplication(p.str("Name"), p.str("Platform"), p.attrs("Attributes"))
	if err != nil {
		return nil, err
	}
	return &xmlPlatformApplicationArn{PlatformApplicationArn: app.ARN}, nil
}

func deletePlatformApplication(h *Handler, p params) (any, error) {
	if err := required(p, "PlatformApplicationArn"); err != nil {
		return nil, err
	}
	return nil, h.engine.DeletePlatformApplication(p.str("PlatformApplicationArn"))
}

func getPlatformApplicationAttributes(h *Handler, p params) (any, error) {
	if err := required(p, "PlatformApplicationArn"); err != nil {
		return nil, err
	}
	attrs, err := h.engine.PlatformApplicationAttributes(p.str("PlatformApplicationArn"))
	if err != nil {
		return nil, err
	}
	return &xmlAttributes{Attributes: attrs}, nil
}

func setPlatformApplicationAttributes(h *Handler, p params) (any, error) {
	if err := required(p, "PlatformApplicationArn"); err != nil {
		return nil, err
	}
	return nil, h.engine.SetPlatformApplicationAttributes(p.str("PlatformApplicationArn"), p.attrs("Attributes"))
}

func listPlatformApplications(h *Handler, p params) (any, error) {
	apps, next, err := h.engine.ListPlatformApplications(page(p))
	if err != nil {
		return nil, err
	}
	out := &xmlListPlatformApplications{PlatformApplications: []xmlPlatformApplication{}, NextToken: next}
	for _, a := range apps {
		out.PlatformApplications = append(out.PlatformApplications, xmlPlatformApplication{PlatformApplicationArn: a.ARN, Attributes: a.Attributes})
	}
	return out, nil
}

func createPlatformEndpoint(h *Handler, p params) (any, error) {
	if err := required(p, "PlatformApplicationArn", "Token"); err != nil {
		return nil, err
	}
	ep, err := h.engine.CreatePlatformEndpoint(p.str("PlatformApplicationArn"), p.str("Token"), p.str("CustomUserData"), p.attrs("Attributes"))
	if err != nil {
		return nil, err
	}
	return &xmlEndpointArn{EndpointArn: ep.ARN}, nil
}

func deleteEndpoint(h *Handler, p params) (any, error) {
	if err := required(p, "EndpointArn"); err != nil {
		return nil, err
	}
	return nil, h.engine.DeleteEndpoint(p.str("EndpointArn"))
}

func getEndpointAttributes(h *Handler, p params) (any, error) {
	if err := required(p, "EndpointArn"); err != nil {
		return nil, err
	}
	ep, err := h.engine.GetEndpoint(p.str("EndpointArn"))
	if err != nil {
		return nil, err
	}
	return &xmlAttributes{Attributes: ep.Attributes()}, nil
}

func setEndpointAttributes(h *Handler, p params) (any, error) {
	if err := required(p, "EndpointArn"); err != nil {
		return nil, err
	}
	return nil, h.engine.SetEndpointAttributes(p.str("EndpointArn"), p.attrs("Attributes"))
}

func listEndpointsByPlatformApplication(h *Handler, p params) (any, error) {
	if err := required(p, "PlatformApplicationArn"); err != nil {
		return nil, err
	}
	eps, next, err := h.engine.ListEndpointsByPlatformApplication(p.str("PlatformApplicationArn"), page(p))
	if err != nil {
		return nil, err
	}
	out := &xmlListEndpoints{Endpoints: []xmlEndpoint{}, NextToken: next}
	for _, ep := range eps {
		out.Endpoints = append(out.Endpoints, xmlEndpoint{EndpointArn: ep.ARN, Attributes: ep.Attributes()})
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// SMS
// ---------------------------------------------------------------------------

func checkIfPhoneNumberIsOptedOut(h *Handler, p params) (any, error) {
	if err := required(p, "phoneNumber"); err != nil {
		return nil, err
	}
	out, err := h.engine.IsOptedOut(p.str("phoneNumber"))
	if err != nil {
		return nil, err
	}
	return &xmlOptedOut{IsOptedOut: out}, nil
}

func listPhoneNumbersOptedOut(h *Handler, p params) (any, error) {
	phones, next, err := h.engine.ListOptedOut(sns.Page{NextToken: p.str("nextToken")})
	if err != nil {
		return nil, err
	}
	if phones == nil {
		phones = []string{}
	}
	return &xmlListOptedOut{PhoneNumbers: phones, NextToken: next}, nil
}

func optInPhoneNumber(h *Handler, p params) (any, error) {
	if err := required(p, "phoneNumber"); err != nil {
		return nil, err
	}
	return nil, h.engine.OptIn(p.str("phoneNumber"))
}

func getSMSAttributes(h *Handler, p params) (any, error) {
	attrs, err := h.engine.SMSAttributes(p.list("attributes"))
	if err != nil {
		return nil, err
	}
	return &xmlSMSAttributes{Attributes: attrs}, nil
}

func setSMSAttributes(h *Handler, p params) (any, error) {
	return nil, h.engine.SetSMSAttributes(p.attrs("attributes"))
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
