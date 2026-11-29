// Package client is the OpenFlags Go SDK. It downloads the compiled flags of
// one environment from the SDK endpoint (/openflags/v1/sdk/{sdkKey}),
// refreshes them in the background (ETag-cached), and evaluates flags
// locally with the same engine as the server (pkgs/v1/flags/eval):
// targeting rules, percentage rollouts and experiments, with no network
// call per evaluation.
//
//	c, err := client.New(ctx, client.Options{Endpoint: "http://localhost:9340", SDKKey: "sdk-..."})
//	defer c.Close()
//	user := client.Attributes{"id": "user-42", "country": "FR"}
//	if c.IsOn("new_checkout", user) { ... }
//	color := c.String("checkout", "color", user, "red")
package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/flags/eval"
)

// Attributes describe the user or request flags are evaluated for.
type Attributes = eval.Attributes

// Options configures a Client.
type Options struct {
	// Endpoint is the OpenFlags API URL (e.g. http://localhost:9340).
	Endpoint string
	// SDKKey identifies the application, environment and profile.
	SDKKey string
	// RefreshInterval is how often flags are refreshed (default 30s;
	// negative disables background refresh).
	RefreshInterval time.Duration
	// HTTPClient overrides the HTTP client (default: 10s timeout).
	HTTPClient *http.Client
	// OnExperimentViewed is called when a user is bucketed into an
	// experiment, to forward exposures to your analytics pipeline.
	OnExperimentViewed func(experimentKey, variationKey string, attrs Attributes)
	// OnError receives background refresh errors.
	OnError func(error)
}

// payload is the SDK endpoint response (format=appconfig).
type payload struct {
	Features map[string]eval.Feature `json:"features"`
	Version  int                     `json:"version"`
}

// Client evaluates OpenFlags flags locally. It is safe for concurrent use.
type Client struct {
	opts Options
	url  string

	mu       sync.RWMutex
	features map[string]eval.Feature
	version  int
	etag     string

	cancel context.CancelFunc
	done   chan struct{}
}

// New creates a client and performs the initial download. The background
// refresh stops when Close is called.
func New(ctx context.Context, opts Options) (*Client, error) {
	if opts.Endpoint == "" || opts.SDKKey == "" {
		return nil, errors.New("openflags client: Endpoint and SDKKey are required")
	}
	if opts.RefreshInterval == 0 {
		opts.RefreshInterval = 30 * time.Second
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: 10 * time.Second}
	}
	c := &Client{
		opts:     opts,
		url:      strings.TrimRight(opts.Endpoint, "/") + "/openflags/v1/sdk/" + url.PathEscape(opts.SDKKey) + "?format=appconfig",
		features: map[string]eval.Feature{},
		done:     make(chan struct{}),
	}
	if err := c.Refresh(ctx); err != nil {
		return nil, err
	}
	bg, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	if opts.RefreshInterval > 0 {
		go c.loop(bg)
	} else {
		close(c.done)
	}
	return c, nil
}

func (c *Client) loop(ctx context.Context) {
	defer close(c.done)
	ticker := time.NewTicker(c.opts.RefreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := c.Refresh(ctx); err != nil && c.opts.OnError != nil && ctx.Err() == nil {
				c.opts.OnError(err)
			}
		}
	}
}

// Close stops the background refresh.
func (c *Client) Close() {
	if c.cancel != nil {
		c.cancel()
	}
	<-c.done
}

// Refresh downloads the flags now (no-op when unchanged).
func (c *Client) Refresh(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return err
	}
	c.mu.RLock()
	if c.etag != "" {
		req.Header.Set("If-None-Match", c.etag)
	}
	c.mu.RUnlock()
	resp, err := c.opts.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("openflags client: fetching flags: %w", err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotModified:
		return nil
	case http.StatusOK:
	default:
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("openflags client: fetching flags: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var p payload
	if err := json.NewDecoder(resp.Body).Decode(&p); err != nil {
		return fmt.Errorf("openflags client: decoding flags: %w", err)
	}
	if p.Features == nil {
		p.Features = map[string]eval.Feature{}
	}
	c.mu.Lock()
	c.features, c.version, c.etag = p.Features, p.Version, resp.Header.Get("ETag")
	c.mu.Unlock()
	return nil
}

// Version returns the configuration version currently loaded.
func (c *Client) Version() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.version
}

// Keys returns the loaded flag keys.
func (c *Client) Keys() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	keys := make([]string, 0, len(c.features))
	for k := range c.features {
		keys = append(keys, k)
	}
	return keys
}

// Result is the evaluation of one flag.
type Result struct {
	// Enabled is the flag's "enabled" value.
	Enabled bool
	// Value is the full flag value ({"enabled": ..., attributes...}).
	Value map[string]any
	// Source explains the result (defaultValue, force, experiment, ...).
	Source eval.Source
	// RuleID is the matching rule, if any.
	RuleID string
	// VariationKey is set when the user is in an experiment.
	VariationKey string
}

// Evaluate evaluates one flag for attrs. Unknown flags are disabled.
func (c *Client) Evaluate(key string, attrs Attributes) Result {
	c.mu.RLock()
	features := c.features
	c.mu.RUnlock()
	ctx := &eval.Context{Attributes: normalise(attrs), Features: features}
	if c.opts.OnExperimentViewed != nil {
		ctx.OnExperimentViewed = func(exp *eval.Experiment, res *eval.ExperimentResult) {
			c.opts.OnExperimentViewed(exp.Key, res.Key, attrs)
		}
	}
	res := ctx.EvalFeature(key)
	value, _ := res.Value.(map[string]any)
	if value == nil {
		value = map[string]any{"enabled": false}
	}
	out := Result{Enabled: value["enabled"] == true, Value: value, Source: res.Source, RuleID: res.RuleID}
	if res.ExperimentResult != nil && res.ExperimentResult.InExperiment {
		out.VariationKey = res.ExperimentResult.Key
	}
	return out
}

// IsOn reports whether the flag is enabled for attrs.
func (c *Client) IsOn(key string, attrs Attributes) bool { return c.Evaluate(key, attrs).Enabled }

// Attribute returns a flag attribute value for attrs, or def when the flag
// is disabled or the attribute is missing.
func (c *Client) Attribute(key, attribute string, attrs Attributes, def any) any {
	r := c.Evaluate(key, attrs)
	if !r.Enabled {
		return def
	}
	if v, ok := r.Value[attribute]; ok {
		return v
	}
	return def
}

// String returns a string attribute (see Attribute).
func (c *Client) String(key, attribute string, attrs Attributes, def string) string {
	if s, ok := c.Attribute(key, attribute, attrs, def).(string); ok {
		return s
	}
	return def
}

// Number returns a number attribute (see Attribute).
func (c *Client) Number(key, attribute string, attrs Attributes, def float64) float64 {
	if f, ok := c.Attribute(key, attribute, attrs, def).(float64); ok {
		return f
	}
	return def
}

// normalise converts attributes to JSON-decoded types (float64 numbers,
// []any lists) so they compare like the server-side evaluation.
func normalise(attrs Attributes) Attributes {
	if attrs == nil {
		return Attributes{}
	}
	data, err := json.Marshal(attrs)
	if err != nil {
		return attrs
	}
	var out Attributes
	if err := json.Unmarshal(data, &out); err != nil {
		return attrs
	}
	return out
}
