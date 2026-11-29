package tests

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/flags"
	"github.com/tguidoux/openaws/pkgs/v1/flags/schema"
)

// clock is a controllable time source.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type fixture struct {
	e       *flags.Engine
	clock   *clock
	ctx     context.Context
	app     *flags.Application
	env     *flags.Environment
	profile *flags.ConfigurationProfile
}

func newEngine(t *testing.T) (*flags.Engine, *clock) {
	t.Helper()
	c := &clock{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	e, err := flags.New(memory.New(), flags.Options{
		Region: "us-east-1", AccountID: "123456789012", Secret: []byte("test-secret"), Now: c.Now,
	})
	require.NoError(t, err)
	return e, c
}

// newFixture creates an app, a "prod" environment and a feature flag profile.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	e, c := newEngine(t)
	ctx := flags.WithActor(context.Background(), "AKIATEST")
	app, err := e.CreateApplication(ctx, "shop", "", nil)
	require.NoError(t, err)
	env, err := e.CreateEnvironment(ctx, app.Id, "prod", "", nil, nil)
	require.NoError(t, err)
	p, err := e.CreateConfigurationProfile(ctx, app.Id, flags.CreateProfileInput{
		Name: "flags", LocationUri: flags.LocationHosted, Type: schema.ProfileTypeFeatureFlags,
	})
	require.NoError(t, err)
	return &fixture{e: e, clock: c, ctx: ctx, app: app, env: env, profile: p}
}

const checkoutDoc = `{
  "version": "1",
  "flags": {
    "checkout": {
      "name": "New checkout",
      "attributes": {"color": {"constraints": {"type": "string", "enum": ["red", "blue"]}}},
      "_openflags": {
        "rules": [
          {"id": "beta", "type": "force", "condition": {"plan": "beta"}, "value": {"enabled": true, "color": "blue"}}
        ]
      }
    },
    "banner": {"name": "Banner"}
  },
  "values": {"checkout": {"enabled": false, "color": "red"}, "banner": {"enabled": true}}
}`

func (f *fixture) createVersion(t *testing.T, content string) *flags.HostedConfigurationVersion {
	t.Helper()
	v, err := f.e.CreateHostedConfigurationVersion(f.ctx, f.app.Id, f.profile.Id, flags.CreateVersionInput{
		Content: []byte(content), ContentType: "application/json",
	})
	require.NoError(t, err)
	return v
}
