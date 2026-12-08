// Package dispatcher delivers OpenTickets webhook events. The engine writes
// deliveries to an outbox inside the transaction of each change; the
// dispatcher polls the outbox (and is woken by Notify), POSTs each event to
// its webhook URL signed with HMAC-SHA256, and retries failures with
// exponential backoff until MaxAttempts.
package dispatcher

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/tickets"
)

// Headers sent with every delivery.
const (
	// SignatureHeader carries "sha256=<hex HMAC-SHA256(secret, timestamp + "." + body)>".
	SignatureHeader = "X-OpenTickets-Signature"
	// TimestampHeader carries the Unix time (seconds) the delivery was signed.
	TimestampHeader = "X-OpenTickets-Timestamp"
	// DeliveryHeader carries the delivery ID (stable across retries).
	DeliveryHeader = "X-OpenTickets-Delivery"
)

// Options configures a Dispatcher.
type Options struct {
	// MaxAttempts is the number of attempts before a delivery is FAILED (default 8).
	MaxAttempts int
	// Timeout bounds each HTTP attempt (default 10s).
	Timeout time.Duration
	// InitialBackoff is the delay before the first retry; it doubles on
	// every attempt up to MaxBackoff (defaults 5s and 1h).
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	// PollInterval is how often the outbox is scanned without notifications (default 5s).
	PollInterval time.Duration
	// AllowPrivateTargets permits webhook URLs resolving to loopback,
	// private, link-local or unspecified addresses (SSRF protection is on
	// by default).
	AllowPrivateTargets bool
	// Concurrency is the number of parallel deliveries (default 4).
	Concurrency int
	// Client overrides the HTTP client (tests).
	Client *http.Client
}

// Dispatcher delivers queued webhook events.
type Dispatcher struct {
	engine *tickets.Engine
	opts   Options
	client *http.Client
	log    logger.LoggerInterface
	wake   chan struct{}
	stop   chan struct{}
	done   chan struct{}
	once   sync.Once
}

// New creates a Dispatcher. Call Start to run it and Notify (wired to the
// engine's OnEvent hook) to deliver new events immediately.
func New(engine *tickets.Engine, opts Options, log logger.LoggerInterface) *Dispatcher {
	if opts.MaxAttempts <= 0 {
		opts.MaxAttempts = 8
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 10 * time.Second
	}
	if opts.InitialBackoff <= 0 {
		opts.InitialBackoff = 5 * time.Second
	}
	if opts.MaxBackoff <= 0 {
		opts.MaxBackoff = time.Hour
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = 5 * time.Second
	}
	if opts.Concurrency <= 0 {
		opts.Concurrency = 4
	}
	client := opts.Client
	if client == nil {
		client = newClient(opts)
	}
	return &Dispatcher{
		engine: engine, opts: opts, client: client, log: log,
		wake: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{}),
	}
}

// newClient builds an HTTP client that refuses private targets at dial time
// (after DNS resolution, so DNS rebinding cannot bypass it) and does not
// follow redirects.
func newClient(opts Options) *http.Client {
	dialer := &net.Dialer{Timeout: opts.Timeout}
	if !opts.AllowPrivateTargets {
		dialer.Control = func(network, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip := net.ParseIP(host)
			if ip == nil || IsPrivate(ip) {
				return fmt.Errorf("webhook target %s is a private address (set events.allowPrivateTargets to allow it)", host)
			}
			return nil
		}
	}
	transport := &http.Transport{
		Proxy:               nil,
		DialContext:         dialer.DialContext,
		TLSHandshakeTimeout: opts.Timeout,
		MaxIdleConns:        16,
		IdleConnTimeout:     90 * time.Second,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   opts.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// IsPrivate reports whether ip is loopback, private, link-local, multicast
// or unspecified.
func IsPrivate(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified()
}

// Sign returns the signature header value for body signed at timestamp.
func Sign(secret string, timestamp int64, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strconv.FormatInt(timestamp, 10)))
	mac.Write([]byte("."))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// Verify checks a signature produced by Sign in constant time.
func Verify(secret string, timestamp int64, body []byte, signature string) bool {
	return hmac.Equal([]byte(Sign(secret, timestamp, body)), []byte(signature))
}

// Notify wakes the dispatcher to deliver newly queued events.
func (d *Dispatcher) Notify() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// Start runs the delivery loop in the background.
func (d *Dispatcher) Start() {
	go d.loop()
}

// Stop stops the loop and waits for in-flight deliveries (bounded by ctx).
func (d *Dispatcher) Stop(ctx context.Context) error {
	d.once.Do(func() { close(d.stop) })
	select {
	case <-d.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *Dispatcher) loop() {
	defer close(d.done)
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-d.stop:
			return
		case <-d.wake:
		case <-timer.C:
		}
		d.RunOnce(context.Background())
		wait := d.opts.PollInterval
		if next, err := d.engine.NextDeliveryAt(); err == nil && !next.IsZero() {
			wait = min(wait, max(time.Until(next), 10*time.Millisecond))
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(wait)
	}
}

// RunOnce attempts every due delivery once and returns how many it attempted.
func (d *Dispatcher) RunOnce(ctx context.Context) int {
	// Deliveries are claimed with a lease so that concurrent runs (or a
	// worker that died mid-flight) never deliver the same event twice.
	due, err := d.engine.ClaimDeliveries(time.Now(), 100, d.opts.Timeout+time.Minute)
	if err != nil {
		d.log.Errorf("claiming due webhook deliveries: %v", err)
		return 0
	}
	sem := make(chan struct{}, d.opts.Concurrency)
	var wg sync.WaitGroup
	for _, p := range due {
		wg.Add(1)
		sem <- struct{}{}
		go func(p tickets.PendingDelivery) {
			defer wg.Done()
			defer func() { <-sem }()
			d.deliver(ctx, p)
		}(p)
	}
	wg.Wait()
	return len(due)
}

func (d *Dispatcher) deliver(ctx context.Context, p tickets.PendingDelivery) {
	status, err := d.send(ctx, p)
	success := err == nil && status >= 200 && status < 300
	errMsg := ""
	if err != nil {
		errMsg = err.Error()
	} else if !success {
		errMsg = fmt.Sprintf("unexpected HTTP status %d", status)
	}
	var retryAt time.Time
	attempt := p.Attempts + 1
	// 4xx other than 408/429 are permanent failures; everything else retries.
	permanent := err == nil && status >= 400 && status < 500 && status != http.StatusRequestTimeout && status != http.StatusTooManyRequests
	if !success && !permanent && attempt < d.opts.MaxAttempts {
		backoff := d.opts.InitialBackoff << (attempt - 1)
		if backoff <= 0 || backoff > d.opts.MaxBackoff {
			backoff = d.opts.MaxBackoff
		}
		retryAt = time.Now().Add(backoff)
	}
	if !success {
		d.log.Warningf("webhook delivery %s to %s failed (attempt %d): %s", p.DeliveryID, p.URL, attempt, errMsg)
	}
	if err := d.engine.RecordDeliveryAttempt(p.Key, status, errMsg, success, retryAt); err != nil {
		d.log.Errorf("recording webhook delivery %s: %v", p.DeliveryID, err)
	}
}

func (d *Dispatcher) send(ctx context.Context, p tickets.PendingDelivery) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, d.opts.Timeout)
	defer cancel()
	body := []byte(p.Payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.URL, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	ts := time.Now().Unix()
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "OpenTickets-Webhooks/1.0")
	req.Header.Set(DeliveryHeader, p.DeliveryID)
	req.Header.Set(TimestampHeader, strconv.FormatInt(ts, 10))
	req.Header.Set(SignatureHeader, Sign(p.Secret, ts, body))
	resp, err := d.client.Do(req)
	if err != nil {
		var opErr *net.OpError
		if errors.As(err, &opErr) {
			return 0, opErr
		}
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode, nil
}
