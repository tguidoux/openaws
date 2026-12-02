package sns

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/mail"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// settableSubscriptionAttributes are the attributes Subscribe/SetSubscriptionAttributes accept.
var settableSubscriptionAttributes = map[string]bool{
	"DeliveryPolicy": true, "FilterPolicy": true, "FilterPolicyScope": true, "RawMessageDelivery": true,
	"RedrivePolicy": true, "SubscriptionRoleArn": true, "ReplayPolicy": true,
}

// confirmationTTL is how long a subscription confirmation token is valid (AWS: 3 days).
const confirmationTTL = 72 * time.Hour

var phoneRe = regexp.MustCompile(`^\+[1-9][0-9]{6,14}$`)

// needsConfirmation reports protocols whose endpoint must confirm.
func needsConfirmation(protocol string) bool {
	switch protocol {
	case ProtocolHTTP, ProtocolHTTPS, ProtocolEmail, ProtocolEmailJSON:
		return true
	}
	return false
}

// SubscribeResult is the result of Subscribe.
type SubscribeResult struct {
	Subscription *Subscription
	// Token is the confirmation token (only for new pending subscriptions;
	// it is also delivered to the endpoint).
	Token string
}

// Subscribe subscribes an endpoint to a topic. HTTP/S and email endpoints
// receive a confirmation message and stay pending until they confirm.
func (e *Engine) Subscribe(topicARN, protocol, endpoint string, attrs map[string]string) (*SubscribeResult, error) {
	protocol = strings.ToLower(protocol)
	topic, err := e.GetTopic(topicARN)
	if err != nil {
		return nil, err
	}
	if err := e.validateEndpoint(protocol, endpoint); err != nil {
		return nil, err
	}
	if topic.FIFO() && protocol != ProtocolSQS {
		return nil, errInvalidParameter("Invalid protocol type: %s (FIFO topics only support sqs subscriptions)", protocol)
	}
	if err := e.validateSubscriptionAttributes(protocol, attrs); err != nil {
		return nil, err
	}

	var res *SubscribeResult
	err = e.store.Update(func(tx kv.Tx) error {
		existing, err := kv.ListJSON[*Subscription](tx, bucketSubscriptions, topic.Name+"/")
		if err != nil {
			return err
		}
		for _, s := range existing {
			if s.Protocol == protocol && s.Endpoint == endpoint {
				for k, v := range attrs {
					if s.Attributes[k] != v {
						return errInvalidParameter("Attributes Reason: Subscription already exists with different attributes")
					}
				}
				res = &SubscribeResult{Subscription: s}
				return nil
			}
		}
		subID := newUUID()
		s := &Subscription{
			ID: subID, ARN: topic.ARN + ":" + subID, TopicARN: topic.ARN, Protocol: protocol, Endpoint: endpoint,
			Owner: e.opts.AccountID, Attributes: copyMap(attrs), CreatedAt: e.now(),
		}
		res = &SubscribeResult{Subscription: s}
		if needsConfirmation(protocol) {
			res.Token = randomHex(64)
			s.Pending = true
			s.TokenHash = sha256Hex(res.Token)
			s.TokenExpires = e.now().Add(confirmationTTL)
		}
		if err := kv.PutJSON(tx, bucketSubscriptions, topic.Name+"/"+subID, s); err != nil {
			return err
		}
		if res.Token != "" {
			return e.enqueueConfirmation(tx, topic, s, res.Token)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if res.Token != "" {
		e.signal()
	}
	return res, nil
}

func (e *Engine) validateEndpoint(protocol, endpoint string) error {
	switch protocol {
	case ProtocolHTTP, ProtocolHTTPS:
		u, err := url.Parse(endpoint)
		if err != nil || u.Scheme != protocol || u.Host == "" {
			return errInvalidParameter("Invalid parameter: Endpoint must match the specified protocol")
		}
	case ProtocolEmail, ProtocolEmailJSON:
		if _, err := mail.ParseAddress(endpoint); err != nil || strings.Contains(endpoint, "<") {
			return errInvalidParameter("Invalid parameter: Email address")
		}
	case ProtocolSMS:
		if !phoneRe.MatchString(endpoint) {
			return errInvalidParameter("Invalid parameter: SMS endpoint must be an E.164 phone number")
		}
	case ProtocolSQS:
		if !strings.HasPrefix(endpoint, "arn:aws:sqs:") || strings.Count(endpoint, ":") != 5 {
			return errInvalidParameter("Invalid parameter: SQS endpoint ARN")
		}
	case ProtocolApplication:
		if e.ParseARN(endpoint).Kind != ARNEndpoint {
			return errInvalidParameter("Invalid parameter: Application endpoint ARN")
		}
		if _, err := e.GetEndpoint(endpoint); err != nil {
			return err
		}
	case "lambda", "firehose":
		return errInvalidParameter("Invalid parameter: protocol %s is not supported by OpenSNS", protocol)
	default:
		return errInvalidParameter("Invalid protocol type: %s", protocol)
	}
	return nil
}

func (e *Engine) validateSubscriptionAttributes(protocol string, attrs map[string]string) error {
	for k, v := range attrs {
		if !settableSubscriptionAttributes[k] {
			return errInvalidParameter("Attributes Reason: Unknown attribute %s", k)
		}
		switch k {
		case "RawMessageDelivery":
			if v != "true" && v != "false" {
				return errInvalidParameter("Attributes Reason: RawMessageDelivery must be true or false")
			}
			if v == "true" && (protocol == ProtocolEmail || protocol == ProtocolEmailJSON || protocol == ProtocolSMS || protocol == ProtocolApplication) {
				return errInvalidParameter("Attributes Reason: Delivery protocol [%s] does not support raw message delivery.", protocol)
			}
		case "FilterPolicy":
			if v == "" {
				continue
			}
			if _, err := ParseFilterPolicy(v); err != nil {
				return errInvalidParameter("Filter Policy: %s", err.Error())
			}
		case "FilterPolicyScope":
			if v != "MessageAttributes" && v != "MessageBody" {
				return errInvalidParameter("Attributes Reason: FilterPolicyScope must be MessageAttributes or MessageBody")
			}
		case "RedrivePolicy":
			if v == "" {
				continue
			}
			var rp struct {
				DeadLetterTargetArn string `json:"deadLetterTargetArn"`
			}
			if err := json.Unmarshal([]byte(v), &rp); err != nil || !strings.HasPrefix(rp.DeadLetterTargetArn, "arn:aws:sqs:") {
				return errInvalidParameter("RedrivePolicy: deadLetterTargetArn must be an SQS queue ARN")
			}
		case "DeliveryPolicy", "ReplayPolicy":
			if v != "" && !json.Valid([]byte(v)) {
				return errInvalidParameter("Attributes Reason: %s must be valid JSON", k)
			}
		}
	}
	return nil
}

// ConfirmSubscription confirms a pending subscription with the token sent
// to its endpoint.
func (e *Engine) ConfirmSubscription(topicARN, token string, authenticateOnUnsubscribe bool) (*Subscription, error) {
	topic, err := e.GetTopic(topicARN)
	if err != nil {
		return nil, err
	}
	if token == "" {
		return nil, errInvalidParameter("Token")
	}
	hash := sha256Hex(token)
	var out *Subscription
	err = e.store.Update(func(tx kv.Tx) error {
		subs, err := kv.ListJSON[*Subscription](tx, bucketSubscriptions, topic.Name+"/")
		if err != nil {
			return err
		}
		for _, s := range subs {
			if s.TokenHash == "" || !hmac.Equal([]byte(s.TokenHash), []byte(hash)) {
				continue
			}
			if e.now().After(s.TokenExpires) {
				return errInvalidParameter("Token Reason: confirmation token expired")
			}
			s.Pending = false
			s.TokenHash = ""
			s.TokenExpires = time.Time{}
			if authenticateOnUnsubscribe {
				s.Attributes["ConfirmationWasAuthenticated"] = "true"
			}
			out = s
			return kv.PutJSON(tx, bucketSubscriptions, topic.Name+"/"+s.ID, s)
		}
		return errInvalidParameter("Token")
	})
	return out, err
}

// GetSubscription returns a subscription by ARN.
func (e *Engine) GetSubscription(arn string) (*Subscription, error) {
	p := e.ParseARN(arn)
	if p.Kind != ARNSubscription {
		return nil, errInvalidParameter("SubscriptionArn")
	}
	var s Subscription
	err := e.store.View(func(r kv.Reader) error { return kv.GetJSON(r, bucketSubscriptions, p.Topic+"/"+p.SubID, &s) })
	if isNotFound(err) {
		return nil, errNotFound("Subscription does not exist")
	}
	return &s, err
}

// Unsubscribe deletes a subscription (missing subscriptions succeed).
func (e *Engine) Unsubscribe(arn string) error {
	p := e.ParseARN(arn)
	if p.Kind != ARNSubscription {
		return errInvalidParameter("SubscriptionArn")
	}
	return e.store.Update(func(tx kv.Tx) error { return tx.Delete(bucketSubscriptions, p.Topic+"/"+p.SubID) })
}

// UnsubscribeSignature returns the token that authorizes the public
// unsubscribe link of a subscription (UnsubscribeURL).
func (e *Engine) UnsubscribeSignature(arn string) string {
	mac := hmac.New(sha256.New, []byte("opensns-unsubscribe:"+e.opts.Secret))
	mac.Write([]byte(arn))
	return hex.EncodeToString(mac.Sum(nil))
}

// UnsubscribeWithSignature unsubscribes through a public UnsubscribeURL.
// Subscriptions confirmed with AuthenticateOnUnsubscribe cannot be removed
// this way, like AWS.
func (e *Engine) UnsubscribeWithSignature(arn, signature string) error {
	if !hmac.Equal([]byte(signature), []byte(e.UnsubscribeSignature(arn))) {
		return errAuthorization("Invalid unsubscribe signature")
	}
	s, err := e.GetSubscription(arn)
	if err != nil {
		return err
	}
	if s.Attributes["ConfirmationWasAuthenticated"] == "true" {
		return errAuthorization("This subscription requires an authenticated Unsubscribe")
	}
	return e.Unsubscribe(arn)
}

// SubscriptionAttributes returns the attributes of GetSubscriptionAttributes.
func (e *Engine) SubscriptionAttributes(arn string) (map[string]string, error) {
	s, err := e.GetSubscription(arn)
	if err != nil {
		return nil, err
	}
	out := copyMap(s.Attributes)
	out["SubscriptionArn"] = s.ARN
	out["TopicArn"] = s.TopicARN
	out["Owner"] = s.Owner
	out["Protocol"] = s.Protocol
	out["Endpoint"] = s.Endpoint
	out["PendingConfirmation"] = boolString(s.Pending)
	if out["ConfirmationWasAuthenticated"] == "" {
		out["ConfirmationWasAuthenticated"] = "false"
	}
	if out["RawMessageDelivery"] == "" {
		out["RawMessageDelivery"] = "false"
	}
	if s.Protocol == ProtocolHTTP || s.Protocol == ProtocolHTTPS {
		if out["DeliveryPolicy"] != "" {
			out["EffectiveDeliveryPolicy"] = out["DeliveryPolicy"]
		} else {
			out["EffectiveDeliveryPolicy"] = defaultEffectiveDeliveryPolicy
		}
	}
	if out["FilterPolicy"] != "" && out["FilterPolicyScope"] == "" {
		out["FilterPolicyScope"] = "MessageAttributes"
	}
	return out, nil
}

// SetSubscriptionAttribute sets one subscription attribute.
func (e *Engine) SetSubscriptionAttribute(arn, name, value string) error {
	s, err := e.GetSubscription(arn)
	if err != nil {
		return err
	}
	if err := e.validateSubscriptionAttributes(s.Protocol, map[string]string{name: value}); err != nil {
		return err
	}
	p := e.ParseARN(arn)
	return e.store.Update(func(tx kv.Tx) error {
		var cur Subscription
		if err := kv.GetJSON(tx, bucketSubscriptions, p.Topic+"/"+p.SubID, &cur); err != nil {
			if isNotFound(err) {
				return errNotFound("Subscription does not exist")
			}
			return err
		}
		if cur.Attributes == nil {
			cur.Attributes = map[string]string{}
		}
		if value == "" {
			delete(cur.Attributes, name)
		} else {
			cur.Attributes[name] = value
		}
		return kv.PutJSON(tx, bucketSubscriptions, p.Topic+"/"+p.SubID, &cur)
	})
}

func (e *Engine) topicSubscriptions(topicName string) ([]*Subscription, error) {
	var subs []*Subscription
	err := e.store.View(func(r kv.Reader) error {
		var err error
		subs, err = kv.ListJSON[*Subscription](r, bucketSubscriptions, topicName+"/")
		return err
	})
	return subs, err
}

// ListSubscriptions lists all subscriptions sorted by ARN.
func (e *Engine) ListSubscriptions(page Page) ([]*Subscription, string, error) {
	var subs []*Subscription
	err := e.store.View(func(r kv.Reader) error {
		var err error
		subs, err = kv.ListJSON[*Subscription](r, bucketSubscriptions, "")
		return err
	})
	if err != nil {
		return nil, "", err
	}
	sort.Slice(subs, func(i, j int) bool { return subs[i].ARN < subs[j].ARN })
	out, next := paginate(subs, func(s *Subscription) string { return s.ARN }, page)
	return out, next, nil
}

// ListSubscriptionsByTopic lists the subscriptions of a topic.
func (e *Engine) ListSubscriptionsByTopic(topicARN string, page Page) ([]*Subscription, string, error) {
	topic, err := e.GetTopic(topicARN)
	if err != nil {
		return nil, "", err
	}
	subs, err := e.topicSubscriptions(topic.Name)
	if err != nil {
		return nil, "", err
	}
	sort.Slice(subs, func(i, j int) bool { return subs[i].ARN < subs[j].ARN })
	out, next := paginate(subs, func(s *Subscription) string { return s.ARN }, page)
	return out, next, nil
}

// ResendConfirmation sends a new confirmation message to a pending
// subscription (web UI action).
func (e *Engine) ResendConfirmation(arn string) error {
	s, err := e.GetSubscription(arn)
	if err != nil {
		return err
	}
	if !s.Pending {
		return errInvalidParameter("Subscription is already confirmed")
	}
	topic, err := e.GetTopic(s.TopicARN)
	if err != nil {
		return err
	}
	token := randomHex(64)
	p := e.ParseARN(arn)
	err = e.store.Update(func(tx kv.Tx) error {
		s.TokenHash = sha256Hex(token)
		s.TokenExpires = e.now().Add(confirmationTTL)
		if err := kv.PutJSON(tx, bucketSubscriptions, p.Topic+"/"+p.SubID, s); err != nil {
			return err
		}
		return e.enqueueConfirmation(tx, topic, s, token)
	})
	if err == nil {
		e.signal()
	}
	return err
}
