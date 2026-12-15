package admin

import (
	"context"
	"net/http"
	"time"
)

// OverviewLimit caps the attention and recent items a service returns; the
// console shows a few per service and links to the service for the rest.
const OverviewLimit = 5

// Overview is a service's at-a-glance state, served at GET /overview and shown
// on the console home. Every value is read from the service's own engine:
// a service reports only what it actually tracks.
type Overview struct {
	// Stats are a few resource counts ("Queues", "Messages available").
	Stats []OverviewStat `json:"stats,omitempty"`
	// Attention lists what needs someone now (an alarm in ALARM, a deployment
	// waiting for approval, messages in a dead-letter queue), most urgent
	// first.
	Attention []OverviewItem `json:"attention,omitempty"`
	// AttentionTotal is the number of attention items before the limit.
	AttentionTotal int `json:"attentionTotal,omitempty"`
	// Recent lists the latest recorded changes, newest first. Empty when the
	// service keeps no change history.
	Recent []OverviewItem `json:"recent,omitempty"`
}

// OverviewStat is one count of the overview.
type OverviewStat struct {
	Label string `json:"label"`
	Value int    `json:"value"`
	// Href is the service UI page listing these resources (root-relative).
	Href string `json:"href,omitempty"`
}

// OverviewItem is one attention item or recent change.
type OverviewItem struct {
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	// Href is the service UI page of the resource (root-relative, e.g.
	// "/alarms"); the console prefixes it with the service's proxy path.
	Href string `json:"href,omitempty"`
	// Tone is "danger", "warning", "ok", "info" or "" (neutral).
	Tone string    `json:"tone,omitempty"`
	Time time.Time `json:"time,omitzero"`
}

// OverviewFunc computes a service's overview.
type OverviewFunc func(ctx context.Context) (*Overview, error)

// Trim applies OverviewLimit to the attention and recent lists and records
// the attention total.
func (o *Overview) Trim() *Overview {
	if o.AttentionTotal < len(o.Attention) {
		o.AttentionTotal = len(o.Attention)
	}
	if len(o.Attention) > OverviewLimit {
		o.Attention = o.Attention[:OverviewLimit]
	}
	if len(o.Recent) > OverviewLimit {
		o.Recent = o.Recent[:OverviewLimit]
	}
	return o
}

func (h *Handler) serveOverview(w http.ResponseWriter, r *http.Request) {
	if h.overview == nil {
		writeError(w, http.StatusNotFound, "this service publishes no overview")
		return
	}
	out, err := h.overview(r.Context())
	if err != nil {
		h.log.Errorf("admin: computing overview: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to compute the overview")
		return
	}
	writeJSON(w, http.StatusOK, out.Trim())
}

// Overview returns the service's overview. A service without one returns a
// *StatusError with status 404.
func (c *Client) Overview(ctx context.Context) (*Overview, error) {
	var out Overview
	return &out, c.do(ctx, http.MethodGet, "overview", nil, &out)
}
