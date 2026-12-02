package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
)

// TwilioOptions configures the Twilio SMS provider.
type TwilioOptions struct {
	AccountSID string
	AuthToken  string
	// From is the sender phone number, or MessagingServiceSID a Twilio
	// messaging service (one is required).
	From                string
	MessagingServiceSID string
	// BaseURL overrides https://api.twilio.com (tests).
	BaseURL string
	Client  *http.Client
}

// Twilio sends SMS through the Twilio Messages API.
type Twilio struct {
	opts   TwilioOptions
	client *http.Client
}

// NewTwilio creates the Twilio SMS provider.
func NewTwilio(opts TwilioOptions) (*Twilio, error) {
	if opts.AccountSID == "" || opts.AuthToken == "" || (opts.From == "" && opts.MessagingServiceSID == "") {
		return nil, errors.New("twilio: accountSid, authToken and from (or messagingServiceSid) are required")
	}
	if opts.BaseURL == "" {
		opts.BaseURL = "https://api.twilio.com"
	}
	c := opts.Client
	if c == nil {
		c = &http.Client{Timeout: 15 * time.Second}
	}
	return &Twilio{opts: opts, client: c}, nil
}

// Deliver implements Provider.
func (t *Twilio) Deliver(ctx context.Context, msg *Message) error {
	form := url.Values{"To": {msg.Target}, "Body": {msg.Body}}
	if t.opts.MessagingServiceSID != "" {
		form.Set("MessagingServiceSid", t.opts.MessagingServiceSID)
	} else {
		form.Set("From", t.opts.From)
	}
	if a, ok := msg.MessageAttributes["AWS.SNS.SMS.SenderID"]; ok && a.StringValue != "" && t.opts.MessagingServiceSID == "" {
		form.Set("From", a.StringValue)
	}
	endpoint := strings.TrimRight(t.opts.BaseURL, "/") + "/2010-04-01/Accounts/" + url.PathEscape(t.opts.AccountSID) + "/Messages.json"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return Permanent(err)
	}
	req.SetBasicAuth(t.opts.AccountSID, t.opts.AuthToken)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := t.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusOK {
		return nil
	}
	var e struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &e)
	switch e.Code {
	case 21211, 21614, 21610: // invalid number, not a mobile number, unsubscribed recipient
		return InvalidEndpoint("twilio %d: %s", e.Code, e.Message)
	}
	return HTTPStatusError(resp.StatusCode, fmt.Sprintf("twilio %d: %s", e.Code, e.Message))
}

// LogSMS writes SMS to the server log instead of sending them (development).
type LogSMS struct {
	Log logger.LoggerInterface
}

// Deliver implements Provider.
func (l LogSMS) Deliver(_ context.Context, msg *Message) error {
	if l.Log != nil {
		l.Log.Info("SMS (log provider)", map[string]any{"to": msg.Target, "body": msg.Body, "messageId": msg.MessageID})
	}
	return nil
}
