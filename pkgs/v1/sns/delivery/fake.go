package delivery

import (
	"context"
	"strings"
	"sync"
	"time"
)

// Captured is a message recorded by the Fake provider.
type Captured struct {
	Protocol  string    `json:"protocol"`
	Platform  string    `json:"platform,omitempty"`
	Target    string    `json:"target"`
	Subject   string    `json:"subject,omitempty"`
	Body      string    `json:"body"`
	MessageID string    `json:"messageId"`
	At        time.Time `json:"at"`
}

// Fake records messages instead of sending them: local development without
// Firebase/APNs/SMTP, and tests. Tokens or targets starting with "invalid"
// are rejected as invalid endpoints and targets starting with "fail" fail
// with a retryable error, to exercise endpoint disabling and retries.
type Fake struct {
	mu       sync.Mutex
	messages []Captured
	max      int
}

// NewFake creates a Fake keeping the last max messages (default 500).
func NewFake(max int) *Fake {
	if max <= 0 {
		max = 500
	}
	return &Fake{max: max}
}

// Deliver implements Provider.
func (f *Fake) Deliver(_ context.Context, msg *Message) error {
	switch {
	case strings.HasPrefix(msg.Target, "invalid"):
		return InvalidEndpoint("fake provider rejected %q", msg.Target)
	case strings.HasPrefix(msg.Target, "fail"):
		return HTTPStatusError(503, "fake provider failure")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.messages = append(f.messages, Captured{
		Protocol: msg.Protocol, Platform: msg.Platform, Target: msg.Target, Subject: msg.Subject,
		Body: msg.Body, MessageID: msg.MessageID, At: time.Now().UTC(),
	})
	if len(f.messages) > f.max {
		f.messages = f.messages[len(f.messages)-f.max:]
	}
	return nil
}

// Messages returns the captured messages, newest first.
func (f *Fake) Messages() []Captured {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Captured, len(f.messages))
	for i, m := range f.messages {
		out[len(f.messages)-1-i] = m
	}
	return out
}

// Reset clears the captured messages.
func (f *Fake) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.messages = nil
}
