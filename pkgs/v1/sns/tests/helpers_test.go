package tests

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/sns"
	"github.com/tguidoux/openaws/pkgs/v1/sns/delivery"
)

const (
	region  = "us-east-1"
	account = "123456789012"
)

// recorder is a provider that records messages and can fail on demand.
type recorder struct {
	mu   sync.Mutex
	msgs []*delivery.Message
	fail func(*delivery.Message) error
}

func (r *recorder) Deliver(_ context.Context, m *delivery.Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail != nil {
		if err := r.fail(m); err != nil {
			return err
		}
	}
	r.msgs = append(r.msgs, m)
	return nil
}

func (r *recorder) all() []*delivery.Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*delivery.Message(nil), r.msgs...)
}

type fixture struct {
	e     *sns.Engine
	rec   *recorder
	clock *time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	rec := &recorder{}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	f := &fixture{rec: rec, clock: &now}
	providers := map[string]delivery.Provider{}
	for _, k := range []string{"http", "https", "sqs", "email", "email-json", "sms", "GCM", "APNS", "APNS_SANDBOX", "WEBPUSH", "FAKE"} {
		providers[k] = rec
	}
	e, err := sns.New(memory.New(), sns.Options{
		Region: region, AccountID: account, Secret: "test-secret", PublicURL: "http://sns.local",
		Providers: providers, RetryBaseDelay: time.Second, MaxAttempts: 3,
		Now: func() time.Time { return *f.clock },
	})
	require.NoError(t, err)
	f.e = e
	return f
}

func (f *fixture) advance(d time.Duration) { *f.clock = f.clock.Add(d) }

func (f *fixture) topic(t *testing.T, name string, attrs map[string]string) *sns.Topic {
	t.Helper()
	topic, err := f.e.CreateTopic(name, attrs, nil)
	require.NoError(t, err)
	return topic
}

func (f *fixture) fakeApp(t *testing.T, name string) *sns.PlatformApplication {
	t.Helper()
	app, err := f.e.CreatePlatformApplication(name, sns.PlatformFake, nil)
	require.NoError(t, err)
	return app
}

func errCode(err error) string {
	if err == nil {
		return ""
	}
	return sns.AsError(err).Code
}
