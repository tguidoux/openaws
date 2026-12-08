package tickets

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

// EventSource is the "source" of every OpenTickets event.
const EventSource = "openaws.tickets"

// Event is a change notification in the Amazon EventBridge envelope, so
// consumers written for EventBridge events can process it unchanged.
type Event struct {
	Version    string    `json:"version"`
	ID         string    `json:"id"`
	DetailType string    `json:"detail-type"`
	Source     string    `json:"source"`
	Account    string    `json:"account"`
	Time       string    `json:"time"`
	Region     string    `json:"region"`
	Resources  []string  `json:"resources"`
	Detail     EventBody `json:"detail"`
}

// EventBody is the "detail" member of an Event.
type EventBody struct {
	// Action is "Created", "Updated", "Deleted", "Archived", ...
	Action string `json:"action"`
	// ResourceType is one of the EventResource* constants.
	ResourceType string `json:"resourceType"`
	WorkspaceID  string `json:"workspaceId"`
	ActorID      string `json:"actorId,omitempty"`
	// Data is the resource after the change (before, for deletions).
	Data any `json:"data"`
	// Changes maps each updated member to its previous value.
	Changes map[string]any `json:"changes,omitempty"`
}

// emit queues an event for every enabled webhook of the workspace that
// subscribes to resourceType. It runs inside the mutation's transaction,
// so events are never lost nor emitted for rolled-back changes (outbox).
func (w *txn) emit(wsID, resourceType, action, arn, actorID string, data any, changes map[string]any) error {
	hooks, err := loadAll[Webhook](w, bWebhooks, idxWsWebhooks, wsID, "Webhook")
	if err != nil {
		return err
	}
	var targets []*Webhook
	for _, h := range hooks {
		if h.Enabled && (len(h.ResourceTypes) == 0 || slices.Contains(h.ResourceTypes, resourceType)) {
			targets = append(targets, h)
		}
	}
	return w.emitTo(targets, wsID, resourceType, action, arn, actorID, data, changes)
}

// emitTo queues one delivery of the event to each of targets.
func (w *txn) emitTo(targets []*Webhook, wsID, resourceType, action, arn, actorID string, data any, changes map[string]any) error {
	if len(targets) == 0 {
		return nil
	}
	now := types.Now()
	ev := Event{
		Version:    "0",
		ID:         newID("evt"),
		DetailType: resourceType + " " + action,
		Source:     EventSource,
		Account:    w.e.account.AccountID,
		Time:       now.Format(time.RFC3339),
		Region:     w.e.account.Region,
		Detail: EventBody{
			Action: action, ResourceType: resourceType, WorkspaceID: wsID,
			ActorID: actorID, Data: data, Changes: changes,
		},
	}
	if arn != "" {
		ev.Resources = []string{arn}
	} else {
		ev.Resources = []string{}
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("encoding event: %w", err)
	}
	for _, h := range targets {
		if err := w.queueDelivery(h.WebhookId, ev.ID, ev.DetailType, string(payload), now); err != nil {
			return err
		}
	}
	return nil
}

// deliveryRecord is the stored form of a WebhookDelivery (payload included).
type deliveryRecord struct {
	WebhookDelivery
	Payload string `json:"Payload"`
	// DueKey is the delivery's entry in the due index ("" when none). It is
	// stored rather than recomputed because timestamps lose precision when
	// the record is encoded.
	DueKey string `json:"DueKey,omitempty"`
	// LeaseUntil is when an in-flight attempt may be taken over by another
	// worker (nil when no attempt is in flight).
	LeaseUntil *types.Timestamp `json:"LeaseUntil,omitempty"`
}

func deliveryKey(webhookID string, created time.Time, deliveryID string) string {
	return webhookID + "/" + created.UTC().Format("20060102T150405.000") + "-" + deliveryID
}

func (w *txn) queueDelivery(webhookID, eventID, detailType, payload string, now time.Time) error {
	d := deliveryRecord{
		WebhookDelivery: WebhookDelivery{
			DeliveryId: newID("dlv"), WebhookId: webhookID, EventId: eventID, DetailType: detailType,
			Status: DeliveryPending, NextAttemptAt: types.NewTimestamp(now),
			CreatedAt: types.NewTimestamp(now), UpdatedAt: types.NewTimestamp(now),
		},
		Payload: payload,
	}
	key := deliveryKey(webhookID, now, d.DeliveryId)
	if err := kv.PutJSON(w, bDeliveries, key, d); err != nil {
		return err
	}
	if err := w.Put(bOutbox, d.DeliveryId, []byte(key)); err != nil {
		return err
	}
	d.DueKey = dueKey(now, d.DeliveryId)
	if err := w.Put(bDue, d.DueKey, []byte(key)); err != nil {
		return err
	}
	if err := kv.PutJSON(w, bDeliveries, key, d); err != nil {
		return err
	}
	w.queued = true
	return nil
}

// dueKey orders pending deliveries by next attempt then delivery ID.
func dueKey(at time.Time, deliveryID string) string {
	return at.UTC().Format("20060102T150405.000000000") + "\x00" + deliveryID
}

// dueKeyTime is the due time encoded in a due index key.
func dueKeyTime(key string) time.Time {
	t, _ := time.Parse("20060102T150405.000000000", key[:26])
	return t
}

// PendingDelivery is a delivery due for an attempt, returned to the
// dispatcher with everything needed to send it.
type PendingDelivery struct {
	Key        string
	DeliveryID string
	WebhookID  string
	URL        string
	Secret     string
	Payload    string
	Attempts   int
}

// DueDeliveries returns up to limit deliveries whose next attempt is due.
func (e *Engine) DueDeliveries(now time.Time, limit int) ([]PendingDelivery, error) {
	var out []PendingDelivery
	err := e.view(func(r kv.Reader) error {
		// The due index is ordered by next attempt, so the scan stops at the
		// first delivery that is not due yet.
		return r.Scan(bDue, "", func(en kv.Entry, _ func(string)) error {
			if len(out) >= limit {
				return kv.ErrStopScan
			}
			if dueKeyTime(en.Key).After(now) {
				return kv.ErrStopScan
			}
			var d deliveryRecord
			if err := kv.GetJSON(r, bDeliveries, string(en.Value), &d); err != nil {
				return nil
			}
			h, err := getWebhook(r, d.WebhookId)
			if err != nil {
				return nil
			}
			out = append(out, PendingDelivery{
				Key: string(en.Value), DeliveryID: d.DeliveryId, WebhookID: d.WebhookId,
				URL: h.Url, Secret: h.Secret, Payload: d.Payload, Attempts: d.Attempts,
			})
			return nil
		})
	})
	if errors.Is(err, kv.ErrStopScan) {
		err = nil
	}
	return out, err
}

// ClaimDeliveries returns up to limit deliveries due at or before now and
// leases them until now+lease: a concurrent caller (or a worker that died
// mid-flight) does not take them again before the lease ends.
// RecordDeliveryAttempt ends the lease.
func (e *Engine) ClaimDeliveries(now time.Time, limit int, lease time.Duration) ([]PendingDelivery, error) {
	var out []PendingDelivery
	err := e.store.Update(func(tx kv.Tx) error {
		// The scan only collects; the writes happen once it has closed,
		// because deleting rows while a store cursor iterates them can make
		// the cursor visit a row twice.
		type candidate struct {
			key string
			d   deliveryRecord
		}
		var found []candidate
		err := tx.Scan(bDue, "", func(en kv.Entry, _ func(string)) error {
			if len(found) >= limit {
				return kv.ErrStopScan
			}
			// The index is ordered by due time, so the first entry in the
			// future ends the scan.
			if dueKeyTime(en.Key).After(now) {
				return kv.ErrStopScan
			}
			var d deliveryRecord
			if err := kv.GetJSON(tx, bDeliveries, string(en.Value), &d); err != nil {
				return nil
			}
			if d.LeaseUntil != nil && d.LeaseUntil.After(now) {
				return nil
			}
			found = append(found, candidate{key: string(en.Value), d: d})
			return nil
		})
		if err != nil && !errors.Is(err, kv.ErrStopScan) {
			return err
		}
		for _, c := range found {
			h, err := getWebhook(tx, c.d.WebhookId)
			if err != nil {
				continue
			}
			c.d.LeaseUntil = types.NewTimestamp(now.Add(lease))
			if err := kv.PutJSON(tx, bDeliveries, c.key, c.d); err != nil {
				return err
			}
			out = append(out, PendingDelivery{
				Key: c.key, DeliveryID: c.d.DeliveryId, WebhookID: c.d.WebhookId,
				URL: h.Url, Secret: h.Secret, Payload: c.d.Payload, Attempts: c.d.Attempts,
			})
		}
		return nil
	})
	if errors.Is(err, kv.ErrStopScan) {
		err = nil
	}
	return out, err
}

// NextDeliveryAt returns when the earliest pending delivery is due (zero
// time when nothing is pending).
func (e *Engine) NextDeliveryAt() (time.Time, error) {
	var next time.Time
	err := e.view(func(r kv.Reader) error {
		// The due index is ordered by next attempt: its first entry is the
		// earliest pending delivery.
		return r.Scan(bDue, "", func(en kv.Entry, _ func(string)) error {
			var d deliveryRecord
			if err := kv.GetJSON(r, bDeliveries, string(en.Value), &d); err != nil {
				return nil
			}
			next = types.TimeOf(d.NextAttemptAt)
			return kv.ErrStopScan
		})
	})
	if errors.Is(err, kv.ErrStopScan) {
		err = nil
	}
	return next, err
}

// RecordDeliveryAttempt stores the outcome of one attempt. When retryAt is
// zero and the attempt failed, the delivery is marked FAILED for good.
func (e *Engine) RecordDeliveryAttempt(key string, statusCode int, attemptErr string, success bool, retryAt time.Time) error {
	return e.store.Update(func(tx kv.Tx) error {
		var d deliveryRecord
		if err := kv.GetJSON(tx, bDeliveries, key, &d); err != nil {
			return err
		}
		now := types.Now()
		d.Attempts++
		d.LastStatusCode = statusCode
		d.LastError = attemptErr
		d.UpdatedAt = types.NewTimestamp(now)
		// The due index entry of the attempt just made goes away; a retry
		// gets a new one at its new time.
		if d.DueKey != "" {
			if err := tx.Delete(bDue, d.DueKey); err != nil {
				return err
			}
			d.DueKey = ""
		}
		d.LeaseUntil = nil
		switch {
		case success:
			d.Status = DeliverySucceeded
			d.NextAttemptAt = nil
		case retryAt.IsZero():
			d.Status = DeliveryFailed
			d.NextAttemptAt = nil
		default:
			d.NextAttemptAt = types.NewTimestamp(retryAt)
		}
		if d.Status != DeliveryPending {
			if err := tx.Delete(bOutbox, d.DeliveryId); err != nil {
				return err
			}
		} else {
			d.DueKey = dueKey(retryAt, d.DeliveryId)
			if err := tx.Put(bDue, d.DueKey, []byte(key)); err != nil {
				return err
			}
		}
		return kv.PutJSON(tx, bDeliveries, key, d)
	})
}

// changed records a member change in changes when old != new.
func changed[T comparable](changes map[string]any, field string, old, new T) {
	if old != new {
		changes[field] = old
	}
}
