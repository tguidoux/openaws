# API reference

OpenSNS serves the Amazon SNS API on `http://localhost:9420`:

- **Query protocol** (what the AWS CLI and SDKs use): `POST /` with a form-encoded body
  `Action=<Action>&Version=2010-03-31&...`, XML responses in the `http://sns.amazonaws.com/doc/2010-03-31/`
  namespace, `ErrorResponse` errors.
- **JSON 1.0 protocol**: `POST /` with `X-Amz-Target: AmazonSNS.<Action>` and a JSON body.

Requests are authenticated with AWS Signature Version 4 (service `sns`) and, with OpenIAM, authorized as
`sns:<Action>` on the topic, platform application or endpoint ARN (topic policies apply as resource
policies).

## SNS actions

| Area | Actions |
|------|---------|
| Topics | `CreateTopic` (standard and FIFO, tags, attributes), `DeleteTopic`, `ListTopics`, `GetTopicAttributes`, `SetTopicAttributes`, `AddPermission`, `RemovePermission`, `TagResource`, `UntagResource`, `ListTagsForResource` |
| Subscriptions | `Subscribe` (`ReturnSubscriptionArn`), `ConfirmSubscription` (`AuthenticateOnUnsubscribe`), `Unsubscribe`, `ListSubscriptions`, `ListSubscriptionsByTopic`, `GetSubscriptionAttributes`, `SetSubscriptionAttributes` |
| Publishing | `Publish` (`TopicArn`, `TargetArn`, `PhoneNumber`, `MessageStructure=json`, message attributes, FIFO group/deduplication IDs), `PublishBatch` |
| Mobile push | `CreatePlatformApplication`, `DeletePlatformApplication`, `GetPlatformApplicationAttributes`, `SetPlatformApplicationAttributes`, `ListPlatformApplications`, `CreatePlatformEndpoint`, `DeleteEndpoint`, `GetEndpointAttributes`, `SetEndpointAttributes`, `ListEndpointsByPlatformApplication` |
| SMS | `CheckIfPhoneNumberIsOptedOut`, `ListPhoneNumbersOptedOut`, `OptInPhoneNumber`, `GetSMSAttributes`, `SetSMSAttributes` |

Lists return up to 100 items with a `NextToken`.

### Subscription protocols

| Protocol | Endpoint | Confirmation | Delivered body |
|----------|----------|--------------|----------------|
| `sqs` | SQS queue ARN | none | SNS JSON envelope, or the raw message with `RawMessageDelivery` (attributes become SQS message attributes) |
| `http`, `https` | URL | `SubscriptionConfirmation` POST; visit `SubscribeURL` or call `ConfirmSubscription` | Envelope (or raw), `x-amz-sns-message-type`, `-message-id`, `-topic-arn`, `-subscription-arn` headers |
| `email` | address | confirmation email with a link | Text message + unsubscribe link |
| `email-json` | address | confirmation email (JSON envelope) | Envelope |
| `sms` | E.164 phone number | none | Message text (opted-out numbers are skipped) |
| `application` | platform endpoint ARN | none | Platform payload ([mobile-push.md](mobile-push.md#payloads)) |

FIFO topics accept only `sqs` subscriptions. `lambda` and `firehose` are not supported.

Envelopes (`Notification`, `SubscriptionConfirmation`) are signed like AWS: `SignatureVersion` 1
(SHA1withRSA, default) or 2 (SHA256withRSA, topic attribute `SignatureVersion=2`), verifiable with the
certificate at `SigningCertURL` (`<publicUrl>/opensns/v1/signing-cert.pem`). Note that SDK helpers which
only accept certificates hosted on `amazonaws.com` must be configured to trust this URL.

### Subscription attributes

| Attribute | Description |
|-----------|-------------|
| `FilterPolicy` | JSON filter policy: exact strings/numbers/null, `prefix`, `suffix`, `equals-ignore-case`, `anything-but` (values, `prefix`, `suffix`, `equals-ignore-case`), `numeric` (`=`, `<`, `<=`, `>`, `>=`, ranges), `exists`, `cidr`, nested keys and `$or` |
| `FilterPolicyScope` | `MessageAttributes` (default) or `MessageBody` (JSON bodies) |
| `RawMessageDelivery` | `true` for sqs and http/s |
| `RedrivePolicy` | `{"deadLetterTargetArn": "<sqs queue arn>"}`: undeliverable messages go to this queue |
| `DeliveryPolicy` | HTTP/S: `healthyRetryPolicy.numRetries` sets the number of retries |

### Publish to a user (extension)

`Publish` also accepts `TargetUserId=<userId>` or `TargetArn=arn:aws:sns:<region>:<account>:user/<userId>`:
the message goes to every enabled endpoint whose `UserId` attribute is that user. Endpoints accept a
`UserId` attribute in `CreatePlatformEndpoint` and `SetEndpointAttributes`.

### Errors

`InvalidParameter`, `InvalidParameterValue`, `NotFound`, `ResourceNotFound`, `AuthorizationError`,
`EndpointDisabled`, `PlatformApplicationDisabled`, `TagLimitExceeded`, `EmptyBatchRequest`,
`TooManyEntriesInBatchRequest`, `BatchEntryIdsNotDistinct`, `InvalidBatchEntryId`, `BatchRequestTooLong`,
`InvalidAction` (Query) / `UnknownOperationException` (JSON), plus the SigV4 errors (`SignatureDoesNotMatch`,
`InvalidClientTokenId`, ...).

## Extension API (`/opensns/v1`)

JSON request and response bodies; errors are `{"code": "...", "message": "..."}`.

### Device API

Authenticated by an app key in the `X-OpenSNS-App-Key` header (no SigV4), CORS-enabled for
`sns.corsAllowedOrigins`. Used by the [Flutter SDK](flutter.md).

| Route | Body | Response |
|-------|------|----------|
| `GET /opensns/v1/device/config` | — | `{"applications": [{"platformApplicationArn", "name", "platform", "vapidPublicKey"?}], "topics": ["news", "alerts-*"]}` |
| `POST /opensns/v1/device/register` | `{"platformApplicationArn", "token", "previousToken"?, "userId"?, "userToken"?, "customUserData"?, "topics"?}` | `{"endpointArn", "enabled", "userId", "subscriptionArns"}` |
| `POST /opensns/v1/device/subscriptions` | `{"endpointArn", "token", "topic"}` | `{"subscriptionArn"}` |
| `DELETE /opensns/v1/device/subscriptions` | `{"endpointArn", "token", "topic"}` | `{"ok": true}` |
| `POST /opensns/v1/device/subscriptions/list` | `{"endpointArn", "token"}` | `{"topics": [...]}` |
| `POST /opensns/v1/device/deregister` | `{"endpointArn", "token"}` | `{"ok": true}` |

- `register` creates the endpoint of `token`, or updates and re-enables the existing one. With
  `previousToken` (token refresh), the endpoint of the previous token moves to the new token (same ARN and
  subscriptions).
- `userId` requires `userToken` = `<expiry>.<hex HMAC-SHA256(userSecret, "<userId>.<expiry>")>` unless the
  key allows unverified user IDs.
- The other routes require the endpoint's current `token` (proof that the caller is the device).
- Errors: `401 AuthorizationError` (unknown or revoked app key), `403 AuthorizationError` (application or
  topic not allowed by the key, wrong token, invalid user token).

### Server API

SigV4-signed like the SNS actions.

| Route | IAM action | Description |
|-------|------------|-------------|
| `POST /opensns/v1/users/{userId}/publish` | `sns:Publish` on `…:user/{userId}` | Body `{"message", "subject"?, "messageStructure"?, "messageAttributes"?: {"name": {"dataType", "stringValue"}}}` → `{"messageId", "deliveries"}` |
| `GET /opensns/v1/users/{userId}/endpoints` | `sns:ListEndpointsByPlatformApplication` | The user's devices |
| `GET /opensns/v1/deliveries?messageId=&topicArn=&endpointArn=&userId=&status=&limit=` | `sns:GetDeliveryLog` | Delivery log (newest first) and the number of queued deliveries |
| `POST /opensns/v1/appkeys/{id}/usertoken` | `sns:CreateAppKeyUserToken` | Body `{"userId", "ttlSeconds"?}` → `{"userToken"}` (testing; backends should sign tokens themselves) |

### Public routes

| Route | Description |
|-------|-------------|
| `GET /opensns/v1/signing-cert.pem` | Certificate verifying message signatures |
| `GET /?Action=ConfirmSubscription&TopicArn=…&Token=…` | `SubscribeURL` of confirmation messages |
| `GET /?Action=Unsubscribe&SubscriptionArn=…&Signature=…` | `UnsubscribeURL` of notifications (refused for subscriptions confirmed with `AuthenticateOnUnsubscribe`) |
