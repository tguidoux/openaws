package sns

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/sns/delivery"
)

// task is one queued delivery, stored in bucketQueue under "<due>/<id>".
type task struct {
	ID              string                      `json:"id"`
	MessageID       string                      `json:"messageId"`
	Protocol        string                      `json:"protocol"`
	Platform        string                      `json:"platform,omitempty"`
	Target          string                      `json:"target"`
	Body            string                      `json:"body"`
	Subject         string                      `json:"subject,omitempty"`
	Headers         map[string]string           `json:"headers,omitempty"`
	Attributes      map[string]MessageAttribute `json:"attributes,omitempty"`
	TopicARN        string                      `json:"topicArn,omitempty"`
	SubscriptionARN string                      `json:"subscriptionArn,omitempty"`
	EndpointARN     string                      `json:"endpointArn,omitempty"`
	ApplicationARN  string                      `json:"applicationArn,omitempty"`
	UserID          string                      `json:"userId,omitempty"`
	Raw             bool                        `json:"raw,omitempty"`
	Confirmation    bool                        `json:"confirmation,omitempty"`
	SequenceNumber  string                      `json:"sequenceNumber,omitempty"`
	GroupID         string                      `json:"groupId,omitempty"`
	DeduplicationID string                      `json:"deduplicationId,omitempty"`
	SMSType         string                      `json:"smsType,omitempty"`
	RedrivePolicy   string                      `json:"redrivePolicy,omitempty"`
	MaxAttempts     int                         `json:"maxAttempts,omitempty"`
	Attempts        int                         `json:"attempts"`
	LastError       string                      `json:"lastError,omitempty"`
	CreatedAt       time.Time                   `json:"createdAt"`
	// key is the queue key (not stored).
	key string
}

func (e *Engine) newTask(in *PublishInput, messageID, protocol, target string) *task {
	return &task{
		ID: newUUID(), MessageID: messageID, Protocol: protocol, Target: target,
		Attributes: in.Attributes, CreatedAt: e.now(),
	}
}

// queueKey orders deliveries by due time, then enqueue order (seq), so
// messages published together are delivered in order.
func (e *Engine) queueKey(due time.Time, id string) string {
	return fmt.Sprintf("%020d/%012d/%s", due.UnixNano(), e.seq.Add(1), id)
}

// enqueueTx stores a task due now and records it in the delivery log.
func (e *Engine) enqueueTx(tx kv.Tx, t *task) error {
	if err := kv.PutJSON(tx, bucketQueue, e.queueKey(e.now(), t.ID), t); err != nil {
		return err
	}
	return e.logTx(tx, t, StatusPending)
}

func (e *Engine) signal() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// Start runs the delivery pipeline until Stop. Deliveries stored before a
// restart resume automatically.
func (e *Engine) Start() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.started {
		return
	}
	e.started = true
	work := make(chan *task)
	for i := 0; i < e.opts.Workers; i++ {
		e.wg.Add(1)
		go func() {
			defer e.wg.Done()
			for t := range work {
				e.process(t)
				e.mu.Lock()
				delete(e.inflight, t.key)
				e.mu.Unlock()
			}
		}()
	}
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		defer close(work)
		ticker := time.NewTicker(e.opts.PollInterval)
		defer ticker.Stop()
		for {
			for _, t := range e.dueTasks() {
				select {
				case work <- t:
				case <-e.stop:
					return
				}
			}
			select {
			case <-e.stop:
				return
			case <-ticker.C:
			case <-e.wake:
			}
		}
	}()
}

// Stop stops the pipeline and waits for in-flight deliveries.
func (e *Engine) Stop() {
	e.stopOnce.Do(func() { close(e.stop) })
	e.wg.Wait()
}

// Flush processes every due delivery synchronously (tests and tools).
func (e *Engine) Flush() {
	for {
		tasks := e.dueTasks()
		if len(tasks) == 0 {
			return
		}
		for _, t := range tasks {
			e.process(t)
			e.mu.Lock()
			delete(e.inflight, t.key)
			e.mu.Unlock()
		}
	}
}

// dueTasks claims the due tasks that are not in flight.
func (e *Engine) dueTasks() []*task {
	limit := fmt.Sprintf("%020d/~", e.now().UnixNano())
	var out []*task
	err := e.store.View(func(r kv.Reader) error {
		entries, err := r.List(bucketQueue, "")
		if err != nil {
			return err
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		for _, en := range entries {
			if en.Key > limit || len(out) >= 256 {
				break
			}
			if e.inflight[en.Key] {
				continue
			}
			var t task
			if err := json.Unmarshal(en.Value, &t); err != nil {
				continue
			}
			t.key = en.Key
			e.inflight[en.Key] = true
			out = append(out, &t)
		}
		return nil
	})
	if err != nil {
		e.logf("sns: listing deliveries: %v", err)
	}
	return out
}

// process attempts one delivery and records the outcome.
func (e *Engine) process(t *task) {
	t.Attempts++
	err := e.deliver(t)
	if err == nil {
		e.finish(t, StatusSuccess, "")
		return
	}
	t.LastError = delivery.Truncate(err.Error(), 500)
	if delivery.IsInvalidEndpoint(err) && t.EndpointARN != "" {
		e.disableEndpoint(t.EndpointARN, t.LastError)
	}
	maxAttempts := t.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = e.opts.MaxAttempts
	}
	if delivery.IsPermanent(err) || t.Attempts >= maxAttempts {
		if t.RedrivePolicy != "" && !t.Confirmation && e.redrive(t) == nil {
			e.finish(t, StatusDLQ, t.LastError)
			return
		}
		e.finish(t, StatusFailed, t.LastError)
		return
	}
	e.retry(t)
}

func (e *Engine) retryDelay(attempts int) time.Duration {
	d := float64(e.opts.RetryBaseDelay) * math.Pow(2, float64(attempts-1))
	if d > float64(e.opts.RetryMaxDelay) {
		return e.opts.RetryMaxDelay
	}
	return time.Duration(d)
}

func (e *Engine) retry(t *task) {
	due := e.now().Add(e.retryDelay(t.Attempts))
	err := e.store.Update(func(tx kv.Tx) error {
		if err := tx.Delete(bucketQueue, t.key); err != nil {
			return err
		}
		if err := kv.PutJSON(tx, bucketQueue, e.queueKey(due, t.ID), t); err != nil {
			return err
		}
		return e.logTx(tx, t, StatusRetrying)
	})
	if err != nil {
		e.logf("sns: rescheduling delivery %s: %v", t.ID, err)
	}
}

func (e *Engine) finish(t *task, status, lastErr string) {
	t.LastError = lastErr
	err := e.store.Update(func(tx kv.Tx) error {
		if err := tx.Delete(bucketQueue, t.key); err != nil {
			return err
		}
		return e.logTx(tx, t, status)
	})
	if err != nil {
		e.logf("sns: completing delivery %s: %v", t.ID, err)
	}
}

// redrive sends a failed message to the subscription dead-letter queue.
func (e *Engine) redrive(t *task) error {
	var rp struct {
		DeadLetterTargetArn string `json:"deadLetterTargetArn"`
	}
	if err := json.Unmarshal([]byte(t.RedrivePolicy), &rp); err != nil || rp.DeadLetterTargetArn == "" {
		return fmt.Errorf("invalid redrive policy")
	}
	p, ok := e.opts.Providers[ProtocolSQS]
	if !ok {
		return fmt.Errorf("no sqs provider")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	msg := e.message(t)
	msg.Protocol, msg.Target = ProtocolSQS, rp.DeadLetterTargetArn
	if err := p.Deliver(ctx, msg); err != nil {
		e.logf("sns: dead-lettering %s to %s: %v", t.MessageID, rp.DeadLetterTargetArn, err)
		return err
	}
	return nil
}

func (e *Engine) message(t *task) *delivery.Message {
	msg := &delivery.Message{
		Protocol: t.Protocol, Platform: t.Platform, Target: t.Target, Body: t.Body, Subject: t.Subject,
		Headers: t.Headers, MessageID: t.MessageID, GroupID: t.GroupID, DeduplicationID: t.DeduplicationID,
		Raw: t.Raw,
	}
	if len(t.Attributes) > 0 {
		msg.MessageAttributes = map[string]delivery.Attribute{}
		for k, a := range t.Attributes {
			msg.MessageAttributes[k] = delivery.Attribute{DataType: a.DataType, StringValue: a.StringValue, BinaryValue: a.BinaryValue}
		}
	}
	if t.SMSType != "" {
		if msg.MessageAttributes == nil {
			msg.MessageAttributes = map[string]delivery.Attribute{}
		}
		msg.MessageAttributes["AWS.SNS.SMS.SMSType"] = delivery.Attribute{DataType: "String", StringValue: t.SMSType}
	}
	return msg
}

func (e *Engine) deliver(t *task) error {
	key := t.Protocol
	if t.Protocol == ProtocolApplication {
		key = t.Platform
	}
	p, ok := e.opts.Providers[key]
	if !ok {
		return delivery.Permanent(fmt.Errorf("no delivery provider configured for %s", key))
	}
	msg := e.message(t)
	if t.Protocol == ProtocolApplication {
		app, err := e.GetPlatformApplication(t.ApplicationARN)
		if err != nil {
			return delivery.Permanent(err)
		}
		if !app.Enabled() {
			return delivery.Permanent(errPlatformApplicationDisabled(app.ARN))
		}
		if t.EndpointARN != "" {
			ep, err := e.GetEndpoint(t.EndpointARN)
			if err != nil {
				return delivery.Permanent(err)
			}
			if !ep.Enabled {
				return delivery.Permanent(errEndpointDisabled(ep.ARN))
			}
			msg.Target = ep.Token
		}
		if msg.Credential, msg.Principal, err = e.appCredentials(app); err != nil {
			return delivery.Permanent(err)
		}
		msg.AppAttributes = copyMap(app.Attributes)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return p.Deliver(ctx, msg)
}

// ---------------------------------------------------------------------------
// Delivery log
// ---------------------------------------------------------------------------

func logKey(created time.Time, id string) string {
	return fmt.Sprintf("%020d/%s", math.MaxInt64-created.UnixNano(), id)
}

func (e *Engine) logTx(tx kv.Tx, t *task, status string) error {
	e.logMu.Lock()
	defer e.logMu.Unlock()
	key := logKey(t.CreatedAt, t.ID)
	var rec DeliveryRecord
	isNew := false
	if err := kv.GetJSON(tx, bucketLog, key, &rec); err != nil {
		if !isNotFound(err) {
			return err
		}
		isNew = true
		target := t.Target
		if t.Protocol == ProtocolApplication {
			target = t.EndpointARN
		}
		rec = DeliveryRecord{
			ID: t.ID, MessageID: t.MessageID, TopicARN: t.TopicARN, SubscriptionARN: t.SubscriptionARN,
			EndpointARN: t.EndpointARN, UserID: t.UserID, Protocol: t.Protocol, Platform: t.Platform,
			Target: target, Payload: delivery.Truncate(t.Body, 4096), CreatedAt: t.CreatedAt,
		}
		if t.Confirmation {
			rec.Payload = "(subscription confirmation)"
		}
	}
	rec.Status, rec.Attempts, rec.LastError, rec.UpdatedAt = status, t.Attempts, t.LastError, e.now()
	if err := kv.PutJSON(tx, bucketLog, key, &rec); err != nil {
		return err
	}
	if !isNew {
		return nil
	}
	if err := tx.Put(bucketLogIndex, t.ID, []byte(key)); err != nil {
		return err
	}
	return e.trimLogTx(tx)
}

func (e *Engine) trimLogTx(tx kv.Tx) error {
	entries, err := tx.List(bucketLogIndex, "")
	if err != nil || len(entries) <= e.opts.LogSize {
		return err
	}
	keys := make([]string, 0, len(entries))
	idOf := map[string]string{}
	for _, en := range entries {
		keys = append(keys, string(en.Value))
		idOf[string(en.Value)] = en.Key
	}
	sort.Strings(keys)
	for _, k := range keys[e.opts.LogSize:] {
		if err := tx.Delete(bucketLog, k); err != nil {
			return err
		}
		if err := tx.Delete(bucketLogIndex, idOf[k]); err != nil {
			return err
		}
	}
	return nil
}

// LogFilter selects delivery log records.
type LogFilter struct {
	MessageID string
	TopicARN  string
	Endpoint  string // endpoint ARN
	UserID    string
	Status    string
	Limit     int
}

// DeliveryLog returns delivery records, newest first.
func (e *Engine) DeliveryLog(f LogFilter) ([]*DeliveryRecord, error) {
	limit := f.Limit
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	var out []*DeliveryRecord
	err := e.store.View(func(r kv.Reader) error {
		recs, err := kv.ListJSON[*DeliveryRecord](r, bucketLog, "")
		if err != nil {
			return err
		}
		for _, rec := range recs {
			if (f.MessageID != "" && rec.MessageID != f.MessageID) ||
				(f.TopicARN != "" && rec.TopicARN != f.TopicARN) ||
				(f.Endpoint != "" && rec.EndpointARN != f.Endpoint) ||
				(f.UserID != "" && rec.UserID != f.UserID) ||
				(f.Status != "" && !strings.EqualFold(rec.Status, f.Status)) {
				continue
			}
			out = append(out, rec)
			if len(out) >= limit {
				break
			}
		}
		return nil
	})
	return out, err
}

// PendingDeliveries returns the number of queued deliveries.
func (e *Engine) PendingDeliveries() int {
	n := 0
	_ = e.store.View(func(r kv.Reader) error {
		entries, err := r.List(bucketQueue, "")
		n = len(entries)
		return err
	})
	return n
}
