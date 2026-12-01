// Package console lets an openaws service register itself with the optional
// openaws console. A registered service sends a heartbeat every Interval; the
// console lists only services whose last heartbeat is recent, so services that
// are not deployed (or stopped) disappear from the console automatically.
//
// Registration is off unless openaws.console.url is set (env override
// OPENAWS__CONSOLE__URL); see Integration and Setup.
package console

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
)

// RegisterPath is the console endpoint services POST their Registration to.
const RegisterPath = "/api/v1/register"

// DefaultInterval is the heartbeat interval. The console expires services that
// miss three heartbeats.
const DefaultInterval = 15 * time.Second

// Config is the `console` section of a service config file.
type Config struct {
	// URL is the console base URL (e.g. "http://openaws-console:8080").
	// Empty disables registration.
	URL string `yaml:"url"`
	// Token authenticates registrations (must match the console's
	// registrationToken). It is also the admin API token the console uses to
	// manage this service's credentials, so services and console share one
	// secret.
	Token string `yaml:"token"`
	// APIURL is the URL the console uses to reach this service's API (admin
	// API and AWS endpoint shown to users). Defaults to http://<nodeAddress>.
	APIURL string `yaml:"apiUrl"`
	// UIURL is the URL the console uses to reach this service's web UI.
	// Empty means the service has no UI to embed.
	UIURL string `yaml:"uiUrl"`
	// PublicURL is the AWS endpoint shown to users (AWS_ENDPOINT_URL).
	// Defaults to http://<nodeAddress>.
	PublicURL string `yaml:"publicUrl"`
}

// Enabled reports whether registration is configured.
func (c Config) Enabled() bool { return c.URL != "" }

// Registration is what a service announces to the console.
type Registration struct {
	// Name is the service name from services.yaml (e.g. "sqs").
	Name string `json:"name"`
	// Title is the display title (e.g. "OpenSQS").
	Title string `json:"title"`
	// Description describes the AWS-compatible service.
	Description string `json:"description,omitempty"`
	// APIURL is the internal API URL (admin API + AWS endpoint).
	APIURL string `json:"apiUrl"`
	// UIURL is the internal web UI URL (empty when the UI is disabled).
	UIURL string `json:"uiUrl,omitempty"`
	// PublicURL is the AWS endpoint users configure (defaults to APIURL).
	PublicURL string `json:"publicUrl,omitempty"`
	// Region and AccountID are the service defaults.
	Region    string `json:"region,omitempty"`
	AccountID string `json:"accountId,omitempty"`
	// AdminAPI reports whether the admin API is enabled on the service.
	AdminAPI bool `json:"adminApi"`
	// IAMManaged reports that OpenIAM authenticates the service
	// (openaws.iam.url): its access keys live in OpenIAM, not in the
	// service's own credential store.
	IAMManaged bool `json:"iamManaged,omitempty"`
	// Version is the service version, if known.
	Version string `json:"version,omitempty"`
}

// Validate checks the required fields.
func (r Registration) Validate() error {
	if r.Name == "" || r.APIURL == "" {
		return fmt.Errorf("registration requires name and apiUrl")
	}
	if !strings.HasPrefix(r.APIURL, "http://") && !strings.HasPrefix(r.APIURL, "https://") {
		return fmt.Errorf("apiUrl must be an http(s) URL")
	}
	for name, u := range map[string]string{"uiUrl": r.UIURL, "publicUrl": r.PublicURL} {
		if u != "" && !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			return fmt.Errorf("%s must be an http(s) URL", name)
		}
	}
	return nil
}

// Registrar sends heartbeats to the console until its context is cancelled.
type Registrar struct {
	cfg      Config
	reg      Registration
	log      logger.LoggerInterface
	http     *http.Client
	interval time.Duration
}

// NewRegistrar creates a registrar. Call Run in a goroutine.
func NewRegistrar(cfg Config, reg Registration, log logger.LoggerInterface) *Registrar {
	return &Registrar{cfg: cfg, reg: reg, log: log, http: &http.Client{Timeout: 5 * time.Second}, interval: DefaultInterval}
}

// WithInterval overrides the heartbeat interval (used in tests).
func (r *Registrar) WithInterval(d time.Duration) *Registrar {
	r.interval = d
	return r
}

// Start runs the registrar in the background when registration is enabled
// and returns a stop function (a no-op when disabled).
func Start(cfg Config, reg Registration, log logger.LoggerInterface) (stop func()) {
	if !cfg.Enabled() {
		return func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	go NewRegistrar(cfg, reg, log).Run(ctx)
	log.Infof("registering with the openaws console at %s", cfg.URL)
	return cancel
}

// Run sends a heartbeat immediately and then every interval. When the console
// is unreachable (it may start after the service) it retries quickly with
// exponential backoff up to the interval. Failures are logged once per outage.
func (r *Registrar) Run(ctx context.Context) {
	failing := false
	retry := minRetry(r.interval)
	for {
		wait := r.interval
		if err := r.Heartbeat(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			if !failing {
				r.log.Warningf("console registration failed (will retry): %v", err)
			}
			failing = true
			wait, retry = retry, min(2*retry, r.interval)
		} else {
			if failing {
				r.log.Infof("registered with the openaws console")
			}
			failing = false
			retry = minRetry(r.interval)
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func minRetry(interval time.Duration) time.Duration {
	return min(time.Second, interval)
}

// Heartbeat sends one registration.
func (r *Registrar) Heartbeat(ctx context.Context) error {
	data, err := json.Marshal(r.reg)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(r.cfg.URL, "/")+RegisterPath, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if r.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+r.cfg.Token)
	}
	resp, err := r.http.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("console returned HTTP %d", resp.StatusCode)
	}
	return nil
}
