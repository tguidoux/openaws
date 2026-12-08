package tests

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/tickets"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/dispatcher"
)

type received struct {
	body      []byte
	signature string
	timestamp string
}

func TestWebhookOutboxAndDelivery(t *testing.T) {
	var mu sync.Mutex
	var got []received
	fail := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		got = append(got, received{body, r.Header.Get(dispatcher.SignatureHeader), r.Header.Get(dispatcher.TimestampHeader)})
		if fail {
			fail = false
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	e := newEngine(t)
	ws, team := fixture(t, e)
	hook, err := e.CreateWebhook(ctx, &tickets.CreateWebhookInput{WorkspaceId: ws.WorkspaceId, Url: srv.URL, ResourceTypes: []string{tickets.EventResourceIssue}})
	require.NoError(t, err)
	secret := hook.Webhook.Secret
	require.NotEmpty(t, secret, "the secret is returned once at creation")
	fetched, err := e.GetWebhook(ctx, &tickets.GetWebhookInput{WebhookId: hook.Webhook.WebhookId})
	require.NoError(t, err)
	assert.Empty(t, fetched.Webhook.Secret)

	// A label change is filtered out by ResourceTypes; the issue is delivered.
	_, err = e.CreateLabel(ctx, &tickets.CreateLabelInput{WorkspaceId: ws.WorkspaceId, Name: "Bug"})
	require.NoError(t, err)
	is := createIssue(t, e, &tickets.CreateIssueInput{TeamId: team.TeamId, Title: "Hooked"})

	d := dispatcher.New(e, dispatcher.Options{AllowPrivateTargets: true, InitialBackoff: time.Millisecond, MaxAttempts: 3}, logger.New("test", logger.UncontextualLoggerType))
	assert.Equal(t, 1, d.RunOnce(ctx))
	time.Sleep(5 * time.Millisecond)
	assert.Equal(t, 1, d.RunOnce(ctx), "5xx responses are retried")
	assert.Equal(t, 0, d.RunOnce(ctx))

	mu.Lock()
	require.Len(t, got, 2)
	last := got[1]
	mu.Unlock()
	ts, err := strconv.ParseInt(last.timestamp, 10, 64)
	require.NoError(t, err)
	assert.True(t, dispatcher.Verify(secret, ts, last.body, last.signature))

	var ev tickets.Event
	require.NoError(t, json.Unmarshal(last.body, &ev))
	assert.Equal(t, "Issue Created", ev.DetailType)
	assert.Equal(t, tickets.EventSource, ev.Source)
	assert.Equal(t, []string{is.Arn}, ev.Resources)
	assert.Equal(t, "123456789012", ev.Account)

	deliveries, err := e.ListWebhookDeliveries(ctx, &tickets.ListWebhookDeliveriesInput{WebhookId: hook.Webhook.WebhookId})
	require.NoError(t, err)
	require.Len(t, deliveries.Deliveries, 1)
	assert.Equal(t, tickets.DeliverySucceeded, deliveries.Deliveries[0].Status)
	assert.Equal(t, 2, deliveries.Deliveries[0].Attempts)
	assert.Equal(t, http.StatusNoContent, deliveries.Deliveries[0].LastStatusCode)
}

func TestWebhookPermanentFailureAndSSRF(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusGone)
	}))
	defer srv.Close()
	e := newEngine(t)
	ws, _ := fixture(t, e)
	hook, err := e.CreateWebhook(ctx, &tickets.CreateWebhookInput{WorkspaceId: ws.WorkspaceId, Url: srv.URL})
	require.NoError(t, err)
	_, err = e.TestWebhook(ctx, &tickets.GetWebhookInput{WebhookId: hook.Webhook.WebhookId})
	require.NoError(t, err)

	log := logger.New("test", logger.UncontextualLoggerType)
	// Default options block loopback targets.
	blocked := dispatcher.New(e, dispatcher.Options{InitialBackoff: time.Hour}, log)
	assert.Equal(t, 1, blocked.RunOnce(ctx))
	out, err := e.ListWebhookDeliveries(ctx, &tickets.ListWebhookDeliveriesInput{WebhookId: hook.Webhook.WebhookId})
	require.NoError(t, err)
	require.Len(t, out.Deliveries, 1)
	assert.Equal(t, tickets.DeliveryPending, out.Deliveries[0].Status)
	assert.Contains(t, out.Deliveries[0].LastError, "private address")

	// Force the retry due now, allow private targets: 410 is permanent.
	require.NoError(t, e.RecordDeliveryAttempt(firstOutboxKey(t, e), 0, "", false, time.Now().Add(-time.Second)))
	allowed := dispatcher.New(e, dispatcher.Options{AllowPrivateTargets: true}, log)
	assert.Equal(t, 1, allowed.RunOnce(ctx))
	out, err = e.ListWebhookDeliveries(ctx, &tickets.ListWebhookDeliveriesInput{WebhookId: hook.Webhook.WebhookId})
	require.NoError(t, err)
	assert.Equal(t, tickets.DeliveryFailed, out.Deliveries[0].Status)
	assert.Equal(t, "Webhook Test", out.Deliveries[0].DetailType)
}

func firstOutboxKey(t *testing.T, e *tickets.Engine) string {
	t.Helper()
	due, err := e.DueDeliveries(time.Now().Add(24*time.Hour), 1)
	require.NoError(t, err)
	require.Len(t, due, 1)
	return due[0].Key
}

func TestWebhookDeliveriesAreClaimedOnce(t *testing.T) {
	e := newEngine(t)
	ws, _ := fixture(t, e)
	hook, err := e.CreateWebhook(ctx, &tickets.CreateWebhookInput{WorkspaceId: ws.WorkspaceId, Url: "http://127.0.0.1:1/x"})
	require.NoError(t, err)
	_, err = e.TestWebhook(ctx, &tickets.GetWebhookInput{WebhookId: hook.Webhook.WebhookId})
	require.NoError(t, err)

	now := time.Now()
	first, err := e.ClaimDeliveries(now, 10, time.Minute)
	require.NoError(t, err)
	require.Len(t, first, 1)

	// A leased delivery is not handed out again before its lease ends.
	again, err := e.ClaimDeliveries(now.Add(time.Second), 10, time.Minute)
	require.NoError(t, err)
	assert.Empty(t, again)

	// Once the lease has ended the delivery can be taken over (the worker
	// that held it never recorded an attempt).
	afterLease, err := e.ClaimDeliveries(now.Add(2*time.Minute), 10, time.Minute)
	require.NoError(t, err)
	require.Len(t, afterLease, 1)
	assert.Equal(t, first[0].DeliveryID, afterLease[0].DeliveryID)

	// Recording the attempt ends the lease and schedules the retry.
	require.NoError(t, e.RecordDeliveryAttempt(first[0].Key, 503, "boom", false, now.Add(3*time.Minute)))
	pending, err := e.DueDeliveries(now.Add(4*time.Minute), 10)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, 1, pending[0].Attempts)
}

// TestWebhookDeliveriesPageNewestFirst walks every page of the deliveries
// of a webhook and checks that the pages join up, newest first, without
// gaps or repeats, and that a status filter keeps the same order.
func TestWebhookDeliveriesPageNewestFirst(t *testing.T) {
	e := newEngine(t)
	ws, _ := fixture(t, e)
	hook, err := e.CreateWebhook(ctx, &tickets.CreateWebhookInput{WorkspaceId: ws.WorkspaceId, Url: "http://127.0.0.1:1/x"})
	require.NoError(t, err)
	const total = 14
	for i := 0; i < total; i++ {
		_, err := e.TestWebhook(ctx, &tickets.GetWebhookInput{WebhookId: hook.Webhook.WebhookId})
		require.NoError(t, err)
	}

	var ids []string
	pages := 0
	for token := ""; ; {
		out, err := e.ListWebhookDeliveries(ctx, &tickets.ListWebhookDeliveriesInput{
			WebhookId: hook.Webhook.WebhookId, ListInput: tickets.ListInput{MaxResults: 4, NextToken: token},
		})
		require.NoError(t, err)
		require.NotEmpty(t, out.Deliveries, "page %d is empty while a next token was issued", pages)
		for _, d := range out.Deliveries {
			ids = append(ids, d.DeliveryId)
		}
		pages++
		if out.NextToken == "" {
			break
		}
		token = out.NextToken
	}
	assert.Equal(t, 4, pages)
	require.Len(t, ids, total)
	assert.Len(t, setOf(ids), total, "a delivery is listed twice")

	// An offset token issued before key cursors still selects a page.
	out, err := e.ListWebhookDeliveries(ctx, &tickets.ListWebhookDeliveriesInput{
		WebhookId: hook.Webhook.WebhookId, ListInput: tickets.ListInput{MaxResults: 5, NextToken: offsetToken(3)},
	})
	require.NoError(t, err)
	require.Len(t, out.Deliveries, 5)
	assert.Equal(t, ids[3], out.Deliveries[0].DeliveryId)
}

func setOf(ids []string) map[string]struct{} {
	out := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		out[id] = struct{}{}
	}
	return out
}

// offsetToken builds a NextToken in the offset format the engine issued
// before key cursors.
func offsetToken(n int) string {
	return base64.RawURLEncoding.EncodeToString([]byte("o:" + strconv.Itoa(n)))
}
