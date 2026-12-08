package tickets

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

// MaxWebhooksPerWorkspace bounds the webhooks of a workspace.
const MaxWebhooksPerWorkspace = 20

// CreateWebhookInput is the input of CreateWebhook. ResourceTypes empty
// means every resource type. When Secret is empty one is generated; it is
// returned only by CreateWebhook.
type CreateWebhookInput struct {
	WorkspaceId   string      `json:"WorkspaceId"`
	Url           string      `json:"Url"`
	Label         string      `json:"Label,omitempty"`
	ResourceTypes []string    `json:"ResourceTypes,omitempty"`
	Enabled       *bool       `json:"Enabled,omitempty"`
	Secret        string      `json:"Secret,omitempty"`
	Tags          []types.Tag `json:"Tags,omitempty"`
	ClientToken   string      `json:"ClientToken,omitempty"`
}

// WebhookOutput wraps a webhook.
type WebhookOutput struct {
	Webhook *Webhook `json:"Webhook"`
}

// GetWebhookInput is the input of GetWebhook, DeleteWebhook and TestWebhook.
type GetWebhookInput struct {
	WebhookId string `json:"WebhookId"`
}

// UpdateWebhookInput is the input of UpdateWebhook. Secret rotates the
// signing secret.
type UpdateWebhookInput struct {
	WebhookId     string    `json:"WebhookId"`
	Url           *string   `json:"Url,omitempty"`
	Label         *string   `json:"Label,omitempty"`
	ResourceTypes *[]string `json:"ResourceTypes,omitempty"`
	Enabled       *bool     `json:"Enabled,omitempty"`
	Secret        *string   `json:"Secret,omitempty"`
}

// ListWebhooksInput is the input of ListWebhooks.
type ListWebhooksInput struct {
	WorkspaceId string `json:"WorkspaceId"`
	ListInput
}

// ListWebhooksOutput is the output of ListWebhooks.
type ListWebhooksOutput struct {
	Webhooks  []*Webhook `json:"Webhooks"`
	NextToken string     `json:"NextToken,omitempty"`
}

// ListWebhookDeliveriesInput is the input of ListWebhookDeliveries.
type ListWebhookDeliveriesInput struct {
	WebhookId string `json:"WebhookId"`
	Status    string `json:"Status,omitempty"`
	ListInput
}

// ListWebhookDeliveriesOutput is the output of ListWebhookDeliveries (newest first).
type ListWebhookDeliveriesOutput struct {
	Deliveries []*WebhookDelivery `json:"Deliveries"`
	NextToken  string             `json:"NextToken,omitempty"`
}

// TestWebhookOutput is the output of TestWebhook.
type TestWebhookOutput struct {
	DeliveryId string `json:"DeliveryId"`
}

func validateResourceTypes(rt []string) error {
	for _, t := range rt {
		if err := validateEnum("resourceTypes", t, EventResourceTypes); err != nil {
			return err
		}
	}
	return nil
}

func generateSecret() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return "whsec_" + hex.EncodeToString(b)
}

func redact(h *Webhook) *Webhook {
	c := *h
	c.Secret = ""
	return &c
}

// CreateWebhook registers a webhook for a workspace.
func (e *Engine) CreateWebhook(ctx context.Context, in *CreateWebhookInput) (*WebhookOutput, error) {
	if err := validateWebhookURL(in.Url); err != nil {
		return nil, err
	}
	if err := validateLength("label", in.Label, MaxNameLength); err != nil {
		return nil, err
	}
	if err := validateResourceTypes(in.ResourceTypes); err != nil {
		return nil, err
	}
	if in.Secret != "" && (len(in.Secret) < 16 || len(in.Secret) > 256) {
		return nil, types.NewValidationError("Secret must be between 16 and 256 characters")
	}
	if err := ValidateTags(in.Tags); err != nil {
		return nil, err
	}
	var out *Webhook
	err := e.update(func(w *txn) error {
		ws, err := getWorkspace(w, in.WorkspaceId)
		if err != nil {
			return err
		}
		if err := requireAdmin(ctx, w, ws.WorkspaceId); err != nil {
			return err
		}
		existing, commit, err := idempotent(w, "CreateWebhook", in.ClientToken, in)
		if err != nil {
			return err
		}
		if existing != "" {
			h, err := getWebhook(w, existing)
			if err == nil {
				out = redact(h)
			}
			return err
		}
		n, err := idxCount(w, idxWsWebhooks, ws.WorkspaceId)
		if err != nil {
			return err
		}
		if n >= MaxWebhooksPerWorkspace {
			return types.NewQuotaExceeded("Workspace %s already has the maximum of %d webhooks", ws.WorkspaceId, MaxWebhooksPerWorkspace)
		}
		now := types.NewTimestamp(types.Now())
		h := &Webhook{
			WebhookId: newID("wh"), WorkspaceId: ws.WorkspaceId, Url: in.Url, Label: in.Label,
			Enabled: in.Enabled == nil || *in.Enabled, ResourceTypes: dedupe(in.ResourceTypes),
			Secret: in.Secret, CreatedAt: now, UpdatedAt: now,
		}
		if h.Secret == "" {
			h.Secret = generateSecret()
		}
		h.Arn = e.account.ARN(types.ResourceWebhook, h.WebhookId)
		if err := kv.PutJSON(w, bWebhooks, h.WebhookId, h); err != nil {
			return err
		}
		if err := idxPut(w, idxWsWebhooks, ws.WorkspaceId, h.WebhookId); err != nil {
			return err
		}
		if err := setTagsTx(w, h.Arn, in.Tags); err != nil {
			return err
		}
		c := *h
		out = &c
		return commit(h.WebhookId)
	})
	if err != nil {
		return nil, err
	}
	return &WebhookOutput{Webhook: out}, nil
}

// GetWebhook returns a webhook (without its secret).
func (e *Engine) GetWebhook(ctx context.Context, in *GetWebhookInput) (*WebhookOutput, error) {
	var out *Webhook
	err := e.view(func(r kv.Reader) error {
		h, err := getWebhook(r, in.WebhookId)
		if err != nil {
			return err
		}
		out = redact(h)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &WebhookOutput{Webhook: out}, nil
}

// UpdateWebhook changes a webhook.
func (e *Engine) UpdateWebhook(ctx context.Context, in *UpdateWebhookInput) (*WebhookOutput, error) {
	var out *Webhook
	err := e.update(func(w *txn) error {
		h, err := getWebhook(w, in.WebhookId)
		if err != nil {
			return err
		}
		if err := requireAdmin(ctx, w, h.WorkspaceId); err != nil {
			return err
		}
		if in.Url != nil {
			if err := validateWebhookURL(*in.Url); err != nil {
				return err
			}
			h.Url = *in.Url
		}
		if in.Label != nil {
			h.Label = *in.Label
		}
		if in.ResourceTypes != nil {
			if err := validateResourceTypes(*in.ResourceTypes); err != nil {
				return err
			}
			h.ResourceTypes = dedupe(*in.ResourceTypes)
		}
		if in.Enabled != nil {
			h.Enabled = *in.Enabled
		}
		if in.Secret != nil {
			if len(*in.Secret) < 16 || len(*in.Secret) > 256 {
				return types.NewValidationError("Secret must be between 16 and 256 characters")
			}
			h.Secret = *in.Secret
		}
		h.UpdatedAt = types.NewTimestamp(types.Now())
		if err := kv.PutJSON(w, bWebhooks, h.WebhookId, h); err != nil {
			return err
		}
		out = redact(h)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &WebhookOutput{Webhook: out}, nil
}

// DeleteWebhook deletes a webhook with its delivery history.
func (e *Engine) DeleteWebhook(ctx context.Context, in *GetWebhookInput) error {
	return e.update(func(w *txn) error {
		h, err := getWebhook(w, in.WebhookId)
		if err != nil {
			return err
		}
		if err := requireAdmin(ctx, w, h.WorkspaceId); err != nil {
			return err
		}
		deliveries, err := kv.ListJSON[deliveryRecord](w, bDeliveries, h.WebhookId+"/")
		if err != nil {
			return err
		}
		for _, d := range deliveries {
			if err := w.Delete(bOutbox, d.DeliveryId); err != nil {
				return err
			}
		}
		entries, err := w.List(bDeliveries, h.WebhookId+"/")
		if err != nil {
			return err
		}
		for _, en := range entries {
			if err := w.Delete(bDeliveries, en.Key); err != nil {
				return err
			}
		}
		if err := idxDelete(w, idxWsWebhooks, h.WorkspaceId, h.WebhookId); err != nil {
			return err
		}
		if err := deleteTagsTx(w, h.Arn); err != nil {
			return err
		}
		return w.Delete(bWebhooks, h.WebhookId)
	})
}

// ListWebhooks lists a workspace's webhooks (without secrets).
func (e *Engine) ListWebhooks(ctx context.Context, in *ListWebhooksInput) (*ListWebhooksOutput, error) {
	var all []*Webhook
	err := e.view(func(r kv.Reader) error {
		if _, err := getWorkspace(r, in.WorkspaceId); err != nil {
			return err
		}
		hooks, err := loadAll[Webhook](r, bWebhooks, idxWsWebhooks, in.WorkspaceId, "Webhook")
		for _, h := range hooks {
			all = append(all, redact(h))
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(all, func(i, j int) bool {
		return types.TimeOf(all[i].CreatedAt).Before(types.TimeOf(all[j].CreatedAt))
	})
	page, next, err := types.Paginate(all, in.NextToken, in.MaxResults)
	if err != nil {
		return nil, err
	}
	return &ListWebhooksOutput{Webhooks: page, NextToken: next}, nil
}

// ListWebhookDeliveries lists a webhook's deliveries, newest first.
func (e *Engine) ListWebhookDeliveries(ctx context.Context, in *ListWebhookDeliveriesInput) (*ListWebhookDeliveriesOutput, error) {
	if in.Status != "" {
		if err := validateEnum("status", in.Status, []string{DeliveryPending, DeliverySucceeded, DeliveryFailed}); err != nil {
			return nil, err
		}
	}
	limit, err := types.PageLimit(in.MaxResults)
	if err != nil {
		return nil, err
	}
	// Deliveries of a webhook are keyed by creation time, so they are read
	// newest first and the scan stops once the page is full. A token names
	// the last delivery returned; offset tokens are still accepted.
	after, isKey := types.DecodeKeyToken(in.NextToken)
	skip := 0
	if !isKey {
		skip, err = types.DecodeNextToken(in.NextToken)
		if err != nil {
			return nil, err
		}
	}
	var all []*WebhookDelivery
	next := ""
	lastKey := ""
	err = e.view(func(r kv.Reader) error {
		if _, err := getWebhook(r, in.WebhookId); err != nil {
			return err
		}
		return r.ScanReverse(bDeliveries, in.WebhookId+"/", func(en kv.Entry, _ func(string)) error {
			if after != "" && en.Key >= after {
				return nil
			}
			var rec deliveryRecord
			if err := json.Unmarshal(en.Value, &rec); err != nil {
				return fmt.Errorf("decoding %s/%s: %w", bDeliveries, en.Key, err)
			}
			if in.Status != "" && rec.Status != in.Status {
				return nil
			}
			if skip > 0 {
				skip--
				return nil
			}
			if len(all) == limit {
				next = types.EncodeKeyToken(lastKey)
				return kv.ErrStopScan
			}
			d := rec.WebhookDelivery
			all = append(all, &d)
			lastKey = en.Key
			return nil
		})
	})
	if errors.Is(err, kv.ErrStopScan) {
		err = nil
	}
	if err != nil {
		return nil, err
	}
	return &ListWebhookDeliveriesOutput{Deliveries: all, NextToken: next}, nil
}

// TestWebhook queues a "Webhook Test" event for the webhook, even when it
// is disabled.
func (e *Engine) TestWebhook(ctx context.Context, in *GetWebhookInput) (*TestWebhookOutput, error) {
	out := &TestWebhookOutput{}
	err := e.update(func(w *txn) error {
		h, err := getWebhook(w, in.WebhookId)
		if err != nil {
			return err
		}
		if err := requireAdmin(ctx, w, h.WorkspaceId); err != nil {
			return err
		}
		act, _ := actorID(ctx, w, h.WorkspaceId)
		// Temporarily treat the hook as the only, enabled, subscriber.
		ev := map[string]any{"webhookId": h.WebhookId, "message": "This is a test event from OpenTickets."}
		before, err := w.List(bOutbox, "")
		if err != nil {
			return err
		}
		if err := w.emitTo([]*Webhook{h}, h.WorkspaceId, "Webhook", "Test", h.Arn, act, ev, nil); err != nil {
			return err
		}
		after, err := w.List(bOutbox, "")
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, b := range before {
			seen[b.Key] = true
		}
		for _, a := range after {
			if !seen[a.Key] {
				out.DeliveryId = a.Key
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
