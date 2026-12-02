package delivery

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"syscall"
	"time"
)

// HTTPOptions configures the HTTP/S provider.
type HTTPOptions struct {
	// Timeout bounds one delivery (default 15s, the AWS limit).
	Timeout time.Duration
	// AllowPrivateNetworks allows delivering to loopback, private and
	// link-local addresses. Off by default to prevent SSRF from publishers
	// that can create subscriptions; enable it for local development.
	AllowPrivateNetworks bool
	// Client overrides the HTTP client (tests).
	Client *http.Client
}

// HTTP delivers to http and https subscriptions: a POST with the SNS
// envelope (or raw message) and the x-amz-sns-* headers.
type HTTP struct {
	client *http.Client
}

// NewHTTP creates the HTTP/S provider.
func NewHTTP(opts HTTPOptions) *HTTP {
	if opts.Client != nil {
		return &HTTP{client: opts.Client}
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	if !opts.AllowPrivateNetworks {
		dialer.Control = denyPrivate
	}
	transport := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		DialContext:         dialer.DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
		MaxIdleConnsPerHost: 8,
	}
	return &HTTP{client: &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

// denyPrivate rejects connections to non-public addresses (resolved IPs,
// so DNS rebinding cannot bypass it).
func denyPrivate(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() {
		return Permanent(fmt.Errorf("delivery to non-public address %s is not allowed (set allowPrivateNetworks)", host))
	}
	return nil
}

// Deliver implements Provider.
func (h *HTTP) Deliver(ctx context.Context, msg *Message) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, msg.Target, strings.NewReader(msg.Body))
	if err != nil {
		return Permanent(err)
	}
	req.Header.Set("Content-Type", "text/plain; charset=UTF-8")
	req.Header.Set("User-Agent", "Amazon Simple Notification Service Agent")
	for k, v := range msg.Headers {
		req.Header.Set(k, v)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		// IsPermanent unwraps url.Error/net.OpError down to denyPrivate's error.
		if IsPermanent(err) {
			return Permanent(err)
		}
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	// SNS retries every non-2xx response to HTTP/S endpoints (client
	// errors included, except for redirects which are never followed).
	return fmt.Errorf("HTTP %d: %s", resp.StatusCode, Truncate(string(body), 300))
}
