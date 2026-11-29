# OpenTickets events (webhooks)

Every change to a workspace's resources emits an event. Register a webhook (`CreateWebhook`, or
**Settings → Webhooks** in the UI) to receive them as HTTP `POST` requests.

## Payload

Events use the [Amazon EventBridge event envelope](https://docs.aws.amazon.com/eventbridge/latest/ref/overiew-event-structure.html),
so code written for EventBridge events can consume them:

```json
{
  "version": "0",
  "id": "evt-3f1c…",
  "detail-type": "Issue Updated",
  "source": "openaws.tickets",
  "account": "123456789012",
  "time": "2026-11-29T10:15:00Z",
  "region": "us-east-1",
  "resources": ["arn:aws:tickets:us-east-1:123456789012:issue/iss-…"],
  "detail": {
    "action": "Updated",
    "resourceType": "Issue",
    "workspaceId": "ws-…",
    "actorId": "mbr-…",
    "data": { "IssueId": "iss-…", "Identifier": "ENG-1", "StateId": "st-…", "…": "…" },
    "changes": { "StateId": "st-previous", "Priority": "LOW" }
  }
}
```

- `detail-type` is `<ResourceType> <Action>`.
- `detail.data` is the resource after the change (before, for deletions), in the same shape as the API.
- `detail.changes` maps each changed member to its **previous** value (updates only).

| Resource type | Actions |
|---------------|---------|
| `Workspace` | Updated |
| `Member`, `Team`, `WorkflowState`, `Label`, `Comment`, `ProjectMilestone` | Created, Updated, Deleted |
| `Issue` | Created, Updated, Archived, Unarchived, Deleted |
| `IssueRelation` | Created, Deleted |
| `Project` | Created, Updated, Deleted |
| `Cycle` | Created, Updated, Completed, Deleted |
| `Webhook` | Test (from `TestWebhook`) |

A webhook receives every type unless `ResourceTypes` lists the ones it wants.

## Headers and signature

| Header | Value |
|--------|-------|
| `Content-Type` | `application/json` |
| `X-OpenTickets-Delivery` | Delivery ID (the same on every retry, use it to deduplicate) |
| `X-OpenTickets-Timestamp` | Unix time (seconds) when the request was signed |
| `X-OpenTickets-Signature` | `sha256=` + hex HMAC-SHA256 of `<timestamp>.<raw body>` with the webhook secret |

The secret is returned once by `CreateWebhook` (or set with `Secret`), and rotated with
`UpdateWebhook`. Verify the signature in constant time and reject old timestamps:

```go
mac := hmac.New(sha256.New, []byte(secret))
mac.Write([]byte(r.Header.Get("X-OpenTickets-Timestamp") + "."))
mac.Write(body)
ok := hmac.Equal([]byte("sha256="+hex.EncodeToString(mac.Sum(nil))), []byte(r.Header.Get("X-OpenTickets-Signature")))
```

(`dispatcher.Verify` in `pkgs/v1/tickets/dispatcher` does the same.)

## Delivery

- Deliveries are written to an outbox in the transaction of the change, so an event is never lost
  nor sent for a change that was rolled back. Pending deliveries survive restarts.
- A `2xx` response marks the delivery `SUCCEEDED`. Other responses and network errors are retried
  with exponential backoff (5 s, 10 s, 20 s, … up to 1 h) until `events.maxAttempts` (default 8),
  then the delivery is `FAILED`. `4xx` responses other than `408` and `429` fail immediately.
- Redirects are not followed. Each attempt times out after `events.timeoutSeconds` (default 10).
- **SSRF protection**: URLs that resolve to loopback, private, link-local, multicast or unspecified
  addresses are refused at connection time unless `events.allowPrivateTargets` is `true`.
- Inspect deliveries with `ListWebhookDeliveries` or on the webhook page of the UI.
- Disabled webhooks (`Enabled: false`) receive nothing; `events.enabled: false` stops delivery
  for the whole server (events are still recorded).
