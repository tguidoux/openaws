# Mobile push

OpenSNS implements the SNS mobile push model: a **platform application** holds the credentials of one push
service, and every device registers as a **platform endpoint** (its push token). You publish to an endpoint
ARN, to a topic its endpoints subscribed to, or (OpenSNS extension) to every endpoint of a user.

## Platforms

| Platform | Push service | Reaches | `PlatformCredential` | `PlatformPrincipal` | Other attributes |
|----------|--------------|---------|----------------------|---------------------|------------------|
| `GCM` | Firebase Cloud Messaging HTTP v1 | Android, iOS (through APNs), web | Firebase service account JSON key | — | — |
| `APNS` | Apple Push Notification service | iOS, iPadOS, macOS | `.p8` signing key (PEM) | Key ID | `ApplePlatformTeamID`, `ApplePlatformBundleID` |
| `APNS_SANDBOX` | APNs development | Debug builds | `.p8` signing key | Key ID | `ApplePlatformTeamID`, `ApplePlatformBundleID` |
| `WEBPUSH` | Web Push (RFC 8030/8291/8292) | Browsers, Flutter web without Firebase | VAPID private key (base64url) | VAPID public key | `VapidSubject` (`mailto:` or URL) |
| `FAKE` | none: the UI **Test inbox** | Development, tests | — | — | — |

`GCM`, `APNS` and `APNS_SANDBOX` match AWS SNS (FCM uses the HTTP v1 API with a service account key, the
token-based authentication AWS recommends); `WEBPUSH` and `FAKE` are OpenSNS extensions.

**Which one for Flutter?** Use `GCM`: FCM covers Android, iOS (upload your APNs key in the Firebase console)
and web with one token API (`firebase_messaging`). Use `APNS` to send to iOS without Firebase, and
`WEBPUSH` for Flutter web without Firebase. Use `FAKE` until your Firebase project is ready.

Credentials are validated when you create the application in the web UI, stored encrypted with
`sns.serverSecret`, and never returned by `GetPlatformApplicationAttributes`. The VAPID public key is
returned as the `VapidPublicKey` attribute (browsers need it to subscribe). The web UI can generate VAPID
key pairs (**Mobile push → Generate VAPID keys**).

```bash
# FCM (Firebase console → Project settings → Service accounts → Generate new private key)
aws sns create-platform-application --name my-app --platform GCM \
  --attributes PlatformCredential="$(cat service-account.json)"

# APNs (Apple Developer → Keys → a key with APNs enabled)
aws sns create-platform-application --name my-app-ios --platform APNS \
  --attributes PlatformCredential="$(cat AuthKey_ABC123.p8)",PlatformPrincipal=ABC123,ApplePlatformTeamID=TEAM123,ApplePlatformBundleID=com.example.app
```

## Endpoints

`CreatePlatformEndpoint` registers a device token. Like AWS it is idempotent: the same token returns the
same endpoint ARN (and fails if you pass different attributes). Endpoint attributes:

| Attribute | Description |
|-----------|-------------|
| `Token` | The device token (FCM registration token, APNs device token, or the browser `PushSubscription` JSON for `WEBPUSH`) |
| `Enabled` | `false` stops deliveries. OpenSNS sets it when the push service says the token is invalid (FCM `UNREGISTERED`, APNs `BadDeviceToken`/`Unregistered`, Web Push `404/410`), like AWS |
| `CustomUserData` | Free-form data (up to 2 KB) |
| `UserId` | **OpenSNS extension**: the user the device belongs to (see [user targeting](#user-targeting)) |

Publishing to a disabled endpoint fails with `EndpointDisabled`. Re-registering the token (the app does it
at every start with the Flutter SDK) re-enables it.

In practice devices register themselves through the [device API](api-reference.md#device-api) with an
[app key](#app-keys), or your backend calls `CreatePlatformEndpoint` with the token the app sent it.

## Payloads

Publish a plain message and OpenSNS builds a displayable notification for each platform (the `Subject`
becomes the title):

| Platform | Generated payload |
|----------|-------------------|
| `GCM` | `{"notification": {"title": Subject, "body": Message}, "data": {"default": Message}}` |
| `APNS`, `APNS_SANDBOX` | `{"aps": {"alert": {"title": Subject, "body": Message}, "sound": "default"}}` |
| `WEBPUSH`, `FAKE` | `{"title": Subject, "body": Message}` |

For full control, publish with `MessageStructure=json` and one entry per platform, exactly like AWS:

```json
{
  "default": "Order #42 shipped",
  "GCM": "{\"notification\":{\"title\":\"Order shipped\",\"body\":\"Order #42\"},\"data\":{\"route\":\"/orders/42\"},\"priority\":\"high\"}",
  "APNS": "{\"aps\":{\"alert\":{\"title\":\"Order shipped\",\"body\":\"Order #42\"},\"badge\":1},\"route\":\"/orders/42\"}",
  "WEBPUSH": "{\"title\":\"Order shipped\",\"body\":\"Order #42\",\"data\":{\"route\":\"/orders/42\"}}"
}
```

- **GCM** accepts the legacy format above (`notification`, `data`, `priority`, `time_to_live`,
  `collapse_key`, `android_channel_id`, ...) and the FCM v1 format
  `{"fcmV1Message": {"message": {...}}}` (OpenSNS sets `message.token`). FCM `data` values must be strings:
  other JSON values are serialized.
- **APNS** payloads are sent as is (max 4 KB). `APNS_SANDBOX` falls back to the `APNS` entry. The
  `apns-push-type` is `background` for `content-available`-only payloads and `alert` otherwise; override it
  with the `AWS.SNS.MOBILE.APNS.PUSH_TYPE` message attribute (`voip`, `liveactivity`, ...), and set
  `AWS.SNS.MOBILE.APNS.PRIORITY`, `AWS.SNS.MOBILE.APNS.TTL` or `AWS.SNS.MOBILE.APNS.COLLAPSE_ID` like AWS.
- **WEBPUSH** payloads (max ~4 KB) are encrypted with `aes128gcm`; `AWS.SNS.MOBILE.WEBPUSH.TTL` sets the
  `TTL` header (default one day). Your service worker decides how to display them.

## User targeting

An OpenSNS extension for "notify Alice on all her devices": endpoints carry a `UserId` attribute, set by
your backend (`CreatePlatformEndpoint`/`SetEndpointAttributes`) or by the device with a user token signed by
your backend ([app keys](#app-keys)). Publish to a user in any of these ways:

```bash
# A virtual ARN accepted by Publish TargetArn (works with every AWS SDK)
aws sns publish --target-arn arn:aws:sns:us-east-1:123456789012:user/alice --message "Hi"

# The TargetUserId parameter (Query/JSON protocols)
curl ... -d 'Action=Publish&TargetUserId=alice&Message=Hi'

# The extension endpoint (SigV4-signed)
POST /opensns/v1/users/alice/publish   {"message": "Hi", "subject": "Hello"}
```

OpenSNS delivers to every **enabled** endpoint of the user across all platform applications (Android,
iOS and web at once); `Publish` succeeds with no deliveries when the user has no device. The delivery log
can be filtered by user, and the web UI shows a user's devices (**Mobile push → Find a user's devices**).

## App keys

Mobile apps must not embed AWS credentials. An **app key** (`osk_...`) is a public client key that only
lets a device manage **its own** endpoint through the [device API](api-reference.md#device-api):

- it is scoped to platform applications (devices register only there) and topic patterns
  (`news`, `alerts-*`; devices subscribe only to matching topics);
- updating, subscribing or deleting an endpoint requires the endpoint's current push token, which only the
  device knows;
- attaching the device to a user requires a **user token**:
  `<expiry unix seconds>.<hex HMAC-SHA256(userSecret, "<userId>.<expiry>")>`, computed by your backend with
  the key's user secret after authenticating the user (`UserTokenSigner` in the Dart package,
  `sns.UserToken` in Go, a few lines in any language). Keys created with "allow unverified user IDs" skip
  this check: development only.

Create app keys in the web UI (**App keys**). The key and its user secret are shown once; only a hash of
the key is stored, and keys can be revoked at any time.

## Development without a push service

1. Create a `FAKE` platform application and an app key for it.
2. Point the Flutter app (or `curl`) at OpenSNS and register any token string.
3. Publish: the notification appears in **Test inbox**. Tokens starting with `invalid` are rejected (the
   endpoint gets disabled), tokens starting with `fail` fail temporarily (watch the retries in the delivery
   log).

With `sns.providers.fake.capture: true`, every delivery (SQS, HTTP, email, SMS, FCM, APNs...) is captured
instead of sent.
