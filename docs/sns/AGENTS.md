# sns service guide (AGENTS)

> Service-specific guide. Read the monorepo-level [AGENTS.md](../../AGENTS.md) first.

Guide for AI agents and human contributors working on OpenSNS. This service was generated
with `bazel run //tools/scaffold`; read [docs/adding-a-service.md](../adding-a-service.md) for
the conventions every openaws service follows.

## Golden Rules

1. **Search before writing.** Look at how the other services (tickets and flags are the newest reference) solve
   the problem and reuse the pattern.
2. **Share, don't duplicate.** Code needed by more than one service belongs in `pkgs/v1/common`
   (libraries) or `pkgs/v1/server` (server components, see [server-components.md](../server-components.md)).
3. **Never create summary documents** of conversations, completed work, or code changes.
4. **Use Bazel** for builds, tests and dependencies.
5. **Keep AWS wire compatibility.** Action names, member names and error codes must match the
   AWS API reference for Simple Notification Service (topics, subscriptions, mobile push, SMS, email).
6. **Keep the service pattern.** Do not remove or rename shared config sections (`requestLogging`, `rateLimit`,
   `auth`, `openaws`, storage backends), chart files (`NOTES.txt`) or examples: `bazel run //tools/services:check`
   enforces them (see "The service pattern" in the root [AGENTS.md](../../AGENTS.md)).

## Project Layout

```
apps/go/sns/
├── server/                     # sns-server binary
│   ├── main.go                 # config → storage → providers → engine (Start/Stop) → middleware → servers
│   ├── config.go / config.yaml # ServerConfig: sns.delivery, sns.providers (http, sqs, email, sms, fake)
│   ├── providers.go            # builds the delivery providers from the config
│   ├── auth_middleware.go      # SigV4 (Query XML / JSON / extension errors); device API, cert and public links exempt
│   ├── iam_authorizer.go       # OpenIAM mapper: sns:<Action> on topic/app/endpoint ARNs (+ topic policy/tags)
│   ├── storage.go              # shared kv + credential stores
│   ├── handlers/               # Query + JSON 1.0 dispatch (actions.go, shapes.go), /opensns/v1 (extensions.go)
│   └── ui/                     # topics, subscriptions, mobile push, app keys, send test, delivery log, test inbox, SMS
└── playground/backend_example  # AWS SDK for Go publishing to a device, topic and user
pkgs/v1/sns/                    # domain engine on kv.Store (no HTTP)
├── engine.go                   # Engine, options, ARNs, credential encryption (AES-GCM from serverSecret)
├── topics.go subscriptions.go  # topics, policies, tags; subscriptions + confirmation tokens (hashed)
├── platform.go                 # platform applications (encrypted credentials), endpoints, UserId index
├── publish.go                  # Publish/PublishBatch, FIFO dedup, envelopes, platform payloads
├── pipeline.go                 # durable delivery queue (kv), workers, retries, DLQ redrive, delivery log
├── filterpolicy.go signing.go  # filter policy evaluator; SNS message signing (SignatureVersion 1/2)
├── appkeys.go sms.go           # app keys + device client + user tokens; SMS attributes and opt-outs
└── delivery/                   # providers: fcm, apns, webpush, http, sqs, email (SMTP), sms (Twilio, log), fake
sdks/flutter/opensns/           # Dart package (device API client, UserTokenSigner); `dart test`
examples/sns/flutter_app/       # Flutter app: firebase_messaging + opensns
```

## Key design points

- **AWS wire compatibility**: action, member and error names follow the SNS API reference (Query protocol
  `2010-03-31` namespace). Extensions (user targeting, app keys, `WEBPUSH`/`FAKE` platforms, delivery log)
  never change AWS behaviour.
- **Deliveries are durable**: `Publish` stores one task per delivery in the kv store in the same
  transaction, then wakes the pipeline. Workers claim due tasks (key `<due>/<seq>/<id>`), call the
  provider, and finish, reschedule (exponential backoff) or redrive them. `Engine.Flush()` processes due
  tasks synchronously in tests.
- **Providers only send**: the engine builds the payload (envelope, raw, platform JSON); a provider returns
  `delivery.Permanent(err)` for errors not worth retrying and `delivery.InvalidEndpoint(...)` to disable an
  endpoint. Add a provider in `pkgs/v1/sns/delivery` and wire it in `providers.go`.
- **Secrets**: platform credentials and the signing key are AES-GCM encrypted with a key derived from
  `serverSecret`; app keys and confirmation tokens are stored as SHA-256 hashes and compared in constant
  time; secrets created in the UI are rendered once, never put in URLs.
- **SSRF**: the HTTP and Web Push providers refuse non-public addresses unless
  `providers.http.allowPrivateNetworks` is set.
- **No cross-service imports**: SQS deliveries call the SQS HTTP API (OpenSQS or AWS) with SigV4.

## Common Tasks

| Task | Command |
|------|---------|
| Run the server | `bazel run //apps/go/sns/server:sns-server` |
| Run tests | `bazel test //apps/go/sns/... //pkgs/v1/sns/...` |
| Test the Dart SDK | `cd sdks/flutter/opensns && dart pub get && dart analyze && dart test` |
| Run the backend example | `bazel run //apps/go/sns/playground/backend_example:backend_example` |
| Regenerate BUILD files | `bazel run //:gazelle` |
| Check conventions | `bazel run //tools/services:check` |
| Test the Helm chart | `deploy/helm/test.sh` |
| Release | `bazel run //tools/release -- --service sns` |

## Adding an SNS action

1. Implement the domain logic in `pkgs/v1/sns` with a test in `pkgs/v1/sns/tests`.
2. Add the action to the `actions` map in `handlers/actions.go` and its result shape (XML + JSON tags) in
   `handlers/shapes.go`; test it in `handlers/tests` (Query and JSON).
3. Map its resource in `iam_authorizer.go` when it acts on a specific ARN.
4. Document it in `docs/sns/api-reference.md` and add a `CHANGELOG.md` entry.
