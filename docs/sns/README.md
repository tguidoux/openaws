# OpenSNS

OpenSNS is a self-hosted notification service that speaks the **Amazon SNS** API, with first-class
**mobile push for Flutter apps** on top.

- **Publish/subscribe like AWS SNS**: standard and FIFO topics, subscriptions over SQS (OpenSQS or AWS),
  HTTP/S webhooks (signed messages, confirmation flow), email, email-json and SMS, filter policies,
  raw delivery, dead-letter queues, `Publish`, `PublishBatch`. Use the AWS CLI and SDKs unchanged
  (`AWS_ENDPOINT_URL=http://localhost:9420`).
- **Mobile push**: platform applications and endpoints for **FCM** (Android, iOS and web through Firebase),
  **APNs** (token-based `.p8` auth), **Web Push** (VAPID) and a **FAKE** platform for development. Invalid
  device tokens disable their endpoint automatically, like AWS.
- **Flutter integration**: a Dart package ([`sdks/flutter/opensns`](../../sdks/flutter/opensns)) lets apps
  register their own device with a public **app key** (no AWS credentials in the app), follow token
  refreshes and subscribe to topics; publish to **every device of a user** with one call.
- **Operations**: a web UI with topics, subscriptions, platform apps and devices, app keys, a "send test
  notification" form, the delivery log (status, attempts, errors) and a test inbox; durable deliveries with
  exponential-backoff retries.

| Document | Description |
|----------|-------------|
| [Mobile push](mobile-push.md) | Platform applications (FCM, APNs, Web Push, FAKE), endpoints, payloads, user targeting |
| [Flutter guide](flutter.md) | End-to-end integration of a Flutter app: Firebase setup, Dart SDK, backend |
| [API reference](api-reference.md) | Supported SNS actions and the `/opensns/v1` extension API |
| [Configuration](configuration.md) | Server configuration file format and options (providers, delivery) |
| [Agent guide](AGENTS.md) | Layout and conventions for contributors |

## Quick start

```bash
bazel run //apps/go/sns/server:sns-server
```

| Endpoint | URL |
|----------|-----|
| API (SNS Query + JSON protocols, `/opensns/v1`) | `http://localhost:9420` |
| Web UI | `http://localhost:9421` |
| Metrics | `http://localhost:9422/metrics` |
| Health | `http://localhost:8001/health` (non-local environments) |

The local configuration seeds an access key:

```bash
export AWS_ENDPOINT_URL=http://localhost:9420 AWS_DEFAULT_REGION=us-east-1
export AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE AWS_SECRET_ACCESS_KEY=dev-only-not-for-production

# Topic + SQS subscriber (OpenSQS on :9324, or AWS SQS)
aws sns create-topic --name orders
aws sns subscribe --topic-arn arn:aws:sns:us-east-1:123456789012:orders \
  --protocol sqs --notification-endpoint arn:aws:sqs:us-east-1:123456789012:orders-queue

# Mobile push with the FAKE platform (notifications land in the UI test inbox)
aws sns create-platform-application --name my-app --platform FAKE --attributes '{}'
aws sns create-platform-endpoint --token device-1 --attributes UserId=alice \
  --platform-application-arn arn:aws:sns:us-east-1:123456789012:app/FAKE/my-app

# Publish to a topic, and to every device of a user
aws sns publish --topic-arn arn:aws:sns:us-east-1:123456789012:orders --message "Order #42 shipped"
aws sns publish --target-arn arn:aws:sns:us-east-1:123456789012:user/alice \
  --subject "Hi Alice" --message "Your order shipped"
```

Open `http://localhost:9421` → **Test inbox** to see the notification, and **Delivery log** for every
delivery attempt.

## How it fits together

```mermaid
flowchart LR
  subgraph App["Flutter app"]
    FM["firebase_messaging"] -->|FCM token| SDK["opensns Dart SDK"]
  end
  SDK -->|"app key: register, subscribe"| API["OpenSNS API"]
  BE["Your backend<br/>(AWS SDK)"] -->|"SigV4: Publish"| API
  API --> Q[("Delivery queue<br/>(kv store)")]
  Q --> FCM["FCM"] & APNS["APNs"] & WP["Web Push"] & SQS["SQS"] & HTTP["HTTP/S"] & MAIL["SMTP / SMS"]
  FCM --> App
```

1. The app gets a push token from Firebase (or APNs / a browser push subscription) and registers it with
   the Dart SDK and an **app key**: OpenSNS creates (or updates) the device **endpoint**, optionally
   attached to a **user**, and subscribes it to topics.
2. Your backend publishes with any AWS SDK: to a topic, to an endpoint ARN, or to
   `arn:aws:sns:<region>:<account>:user/<userId>`.
3. OpenSNS stores each delivery durably, sends it through the platform provider, retries failures with
   exponential backoff and disables endpoints whose token is no longer valid.

## Deploy

| How | Command |
|-----|---------|
| Docker Compose | `docker compose -f examples/sns/docker-compose/docker-compose.yml up` |
| Helm | `helm install sns deploy/helm/sns --set secret.serverSecret=$(openssl rand -hex 32)` |
| Umbrella | `helm install openaws deploy/helm/openaws --set sns.enabled=true --set sns.secret.serverSecret=...` |

Set `sns.publicUrl` to the URL subscribers and apps use to reach the API, keep
`providers.http.allowPrivateNetworks: false` in production, and keep `SNS__SERVERSECRET` stable: it
encrypts the push credentials stored in platform applications. Run a single replica: the delivery
pipeline runs inside the server process and does not coordinate between replicas. See [examples/sns](../../examples/sns/README.md).
