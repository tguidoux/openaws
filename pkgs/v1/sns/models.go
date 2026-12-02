package sns

import "time"

// Subscription protocols supported by OpenSNS.
const (
	ProtocolHTTP        = "http"
	ProtocolHTTPS       = "https"
	ProtocolSQS         = "sqs"
	ProtocolEmail       = "email"
	ProtocolEmailJSON   = "email-json"
	ProtocolSMS         = "sms"
	ProtocolApplication = "application"
)

// Platforms of platform applications. GCM, APNS and APNS_SANDBOX match AWS;
// WEBPUSH and FAKE are OpenSNS extensions.
const (
	PlatformGCM         = "GCM"
	PlatformAPNS        = "APNS"
	PlatformAPNSSandbox = "APNS_SANDBOX"
	PlatformWebPush     = "WEBPUSH"
	PlatformFake        = "FAKE"
)

// Platforms lists every supported platform.
var Platforms = []string{PlatformGCM, PlatformAPNS, PlatformAPNSSandbox, PlatformWebPush, PlatformFake}

// Topic is an SNS topic.
type Topic struct {
	Name       string            `json:"name"`
	ARN        string            `json:"arn"`
	Attributes map[string]string `json:"attributes"`
	Tags       map[string]string `json:"tags,omitempty"`
	CreatedAt  time.Time         `json:"createdAt"`
	// Sequence is the last FIFO sequence number.
	Sequence int64 `json:"sequence,omitempty"`
}

// FIFO reports whether the topic is a FIFO topic.
func (t *Topic) FIFO() bool { return t.Attributes["FifoTopic"] == "true" }

// Subscription is a topic subscription.
type Subscription struct {
	ID         string            `json:"id"`
	ARN        string            `json:"arn"`
	TopicARN   string            `json:"topicArn"`
	Protocol   string            `json:"protocol"`
	Endpoint   string            `json:"endpoint"`
	Owner      string            `json:"owner"`
	Attributes map[string]string `json:"attributes"`
	// Pending is true until the endpoint confirms the subscription.
	Pending bool `json:"pending"`
	// TokenHash is the SHA-256 of the confirmation token (pending only).
	TokenHash string `json:"tokenHash,omitempty"`
	// TokenExpires is when the confirmation token expires.
	TokenExpires time.Time `json:"tokenExpires,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
}

// PendingARN is the value AWS returns instead of the ARN of a subscription
// that is not confirmed yet.
const PendingARN = "pending confirmation"

// PublicARN returns the ARN shown in list results (PendingARN while pending).
func (s *Subscription) PublicARN() string {
	if s.Pending {
		return PendingARN
	}
	return s.ARN
}

// PlatformApplication is a mobile push application (FCM, APNs, Web Push...).
type PlatformApplication struct {
	Name     string `json:"name"`
	ARN      string `json:"arn"`
	Platform string `json:"platform"`
	// Attributes holds the public attributes (never the credential).
	Attributes map[string]string `json:"attributes"`
	// Credential is the encrypted PlatformCredential.
	Credential string `json:"credential,omitempty"`
	// Principal is the encrypted PlatformPrincipal.
	Principal string    `json:"principal,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// Enabled reports whether the application can deliver.
func (a *PlatformApplication) Enabled() bool { return a.Attributes["Enabled"] != "false" }

// Endpoint is a device (platform endpoint) of a platform application.
type Endpoint struct {
	ID             string    `json:"id"`
	ARN            string    `json:"arn"`
	ApplicationARN string    `json:"applicationArn"`
	Token          string    `json:"token"`
	CustomUserData string    `json:"customUserData,omitempty"`
	Enabled        bool      `json:"enabled"`
	UserID         string    `json:"userId,omitempty"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
	// DisabledReason explains why delivery disabled the endpoint.
	DisabledReason string `json:"disabledReason,omitempty"`
}

// Attributes returns the endpoint attributes (AWS names + the UserId extension).
func (e *Endpoint) Attributes() map[string]string {
	out := map[string]string{"Token": e.Token, "Enabled": boolString(e.Enabled)}
	if e.CustomUserData != "" {
		out["CustomUserData"] = e.CustomUserData
	}
	if e.UserID != "" {
		out["UserId"] = e.UserID
	}
	return out
}

// AppKey is a public client key that lets devices register their own
// endpoints without AWS credentials (OpenSNS extension).
type AppKey struct {
	ID string `json:"id"`
	// Prefix is the first characters of the key, shown in listings.
	Prefix string `json:"prefix"`
	// Hash is the SHA-256 of the key.
	Hash string `json:"hash"`
	// ApplicationARNs are the platform applications devices may register to.
	ApplicationARNs []string `json:"applicationArns"`
	// Topics are the topic names devices may subscribe to ("news", "alerts-*", "*").
	Topics      []string  `json:"topics,omitempty"`
	Description string    `json:"description,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
}

// MessageAttribute is an SNS message attribute.
type MessageAttribute struct {
	DataType    string `json:"dataType"`
	StringValue string `json:"stringValue,omitempty"`
	BinaryValue []byte `json:"binaryValue,omitempty"`
}

// PublishInput is the input of Publish.
type PublishInput struct {
	TopicARN    string
	TargetARN   string
	PhoneNumber string
	// TargetUserID publishes to every enabled endpoint of a user (extension).
	TargetUserID     string
	Message          string
	Subject          string
	MessageStructure string
	Attributes       map[string]MessageAttribute
	GroupID          string
	DeduplicationID  string
}

// PublishOutput is the result of Publish.
type PublishOutput struct {
	MessageID      string
	SequenceNumber string
	// Deliveries is the number of deliveries enqueued.
	Deliveries int
}

// BatchEntry is one entry of PublishBatch.
type BatchEntry struct {
	ID string
	PublishInput
}

// BatchResult is the result of PublishBatch.
type BatchResult struct {
	Successful []BatchSuccess
	Failed     []BatchFailure
}

// BatchSuccess is a successful PublishBatch entry.
type BatchSuccess struct {
	ID             string
	MessageID      string
	SequenceNumber string
}

// BatchFailure is a failed PublishBatch entry.
type BatchFailure struct {
	ID          string
	Code        string
	Message     string
	SenderFault bool
}

// Delivery statuses.
const (
	StatusPending  = "pending"
	StatusRetrying = "retrying"
	StatusSuccess  = "success"
	StatusFailed   = "failed"
	StatusDLQ      = "dead-lettered"
	StatusFiltered = "filtered"
)

// DeliveryRecord is one entry of the delivery log.
type DeliveryRecord struct {
	ID              string    `json:"id"`
	MessageID       string    `json:"messageId"`
	TopicARN        string    `json:"topicArn,omitempty"`
	SubscriptionARN string    `json:"subscriptionArn,omitempty"`
	EndpointARN     string    `json:"endpointArn,omitempty"`
	UserID          string    `json:"userId,omitempty"`
	Protocol        string    `json:"protocol"`
	Platform        string    `json:"platform,omitempty"`
	Target          string    `json:"target"`
	Status          string    `json:"status"`
	Attempts        int       `json:"attempts"`
	LastError       string    `json:"lastError,omitempty"`
	Payload         string    `json:"payload,omitempty"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

// Page is a pagination request: NextToken from a previous response.
type Page struct {
	NextToken string
	// Limit is the page size (default and max 100).
	Limit int
}

func (p Page) limit() int {
	if p.Limit <= 0 || p.Limit > 100 {
		return 100
	}
	return p.Limit
}

func boolString(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
