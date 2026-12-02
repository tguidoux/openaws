# Flutter guide

This guide sends push notifications to a Flutter app (Android, iOS, web) through OpenSNS. The app
registers its device with the [`opensns`](../../sdks/flutter/opensns) Dart package and a public **app key**;
your backend publishes with any AWS SDK. A complete app lives in
[`examples/sns/flutter_app`](../../examples/sns/flutter_app).

```mermaid
sequenceDiagram
  participant App as Flutter app
  participant FCM as Firebase (FCM)
  participant SNS as OpenSNS
  participant BE as Your backend
  App->>FCM: getToken()
  App->>BE: sign in
  BE-->>App: user token (UserTokenSigner)
  App->>SNS: register(token, user, topics) [app key]
  SNS-->>App: endpoint ARN
  BE->>SNS: Publish TargetArn=…:user/alice [SigV4]
  SNS->>FCM: messages:send
  FCM->>App: notification
```

## 1. Run OpenSNS and create the resources

```bash
bazel run //apps/go/sns/server:sns-server        # or docker compose -f examples/sns/docker-compose/docker-compose.yml up
```

In the web UI (`http://localhost:9421`, sign in with the access key of `config.yaml`):

1. **Mobile push → Create platform application**
   - Start with platform **FAKE** (no Firebase needed: notifications appear in **Test inbox**).
   - Then **GCM** with your Firebase service account key (Firebase console → Project settings → Service
     accounts → *Generate new private key*). FCM delivers to Android, iOS and web.
2. **Topics → Create topic**, e.g. `news`.
3. **App keys → Create app key**: select the application(s), allow topics `news` (patterns such as
   `alerts-*` work), and copy the **app key** (for the app) and the **user secret** (for your backend).

## 2. Configure Firebase in the app

```bash
dart pub global activate flutterfire_cli
flutterfire configure          # generates lib/firebase_options.dart
flutter pub add firebase_core firebase_messaging shared_preferences
flutter pub add opensns --path ../path/to/openaws/sdks/flutter/opensns   # or a git dependency
```

- **iOS**: enable the *Push Notifications* capability and *Background Modes → Remote notifications* in
  Xcode, and upload your APNs authentication key in the Firebase console (Project settings → Cloud
  Messaging). Push needs a real device.
- **Android 13+**: `firebase_messaging` asks for the `POST_NOTIFICATIONS` permission with
  `requestPermission()`. From the emulator, reach a local OpenSNS at `http://10.0.2.2:9420` (allow cleartext
  traffic in development).
- **Web**: add `web/firebase-messaging-sw.js` (see the example) and pass your Web Push certificate key
  (Firebase console → Cloud Messaging → Web configuration) as `vapidKey` to `getToken`.

## 3. Register the device

```dart
import 'package:firebase_messaging/firebase_messaging.dart';
import 'package:opensns/opensns.dart';
import 'package:shared_preferences/shared_preferences.dart';

final sns = OpenSNS(
  endpoint: Uri.parse('https://sns.example.com'),
  appKey: 'osk_…',
  // Persist the registration so token refreshes update the same endpoint.
  store: JsonRegistrationStore(
    read: () async => (await SharedPreferences.getInstance()).getString('opensns'),
    write: (v) async {
      final prefs = await SharedPreferences.getInstance();
      v == null ? await prefs.remove('opensns') : await prefs.setString('opensns', v);
    },
  ),
);

Future<void> enableNotifications(DeviceUser? user) async {
  final messaging = FirebaseMessaging.instance;
  await messaging.requestPermission();
  final token = await messaging.getToken();
  if (token == null) return;

  final reg = await sns.register(
    token: token,
    platform: PushPlatform.gcm,   // or PushPlatform.fake during development
    user: user,                   // DeviceUser(id: 'alice', token: '<from your backend>')
    topics: ['news'],
  );
  print('endpoint: ${reg.endpointArn}');

  // FCM rotates tokens: keep the endpoint up to date (same ARN, same subscriptions).
  messaging.onTokenRefresh.listen((t) => sns.updateToken(t, user: user));
}
```

Other operations:

| Call | Effect |
|------|--------|
| `sns.config()` | Applications and topics the app key allows (and the VAPID public key of `WEBPUSH` apps) |
| `sns.subscribe('news')` / `sns.unsubscribe('news')` / `sns.subscriptions()` | Manage the device's topics |
| `sns.register(token: …, user: newUser)` | Attach the device to another user after sign-in (pass no user to detach it after sign-out) |
| `sns.deregister()` | Delete the endpoint and its subscriptions (user turned notifications off) |
| `sns.registrations` | Stream of registration changes |

Errors are `OpenSNSException`s with the OpenSNS code (`AuthorizationError` for a revoked app key or an
expired user token, `NetworkError` for transport failures).

Display notifications as usual with `firebase_messaging` (`FirebaseMessaging.onMessage`,
`onMessageOpenedApp`, `onBackgroundMessage`), optionally with `flutter_local_notifications` for foreground
messages on Android.

## 4. Sign user tokens on your backend

To receive messages addressed to a user, the device must prove it acts for that user. After authenticating
the user, your backend returns a user token signed with the app key's **user secret** (never ship the
secret in the app):

```dart
// Dart backend
final token = UserTokenSigner(Platform.environment['OPENSNS_USER_SECRET']!).sign(userId);
```

```go
// Go backend
token := sns.UserToken(secret, userID, time.Now().Add(30*24*time.Hour)) // github.com/tguidoux/openaws/pkgs/v1/sns
```

```js
// Node.js backend
const exp = Math.floor(Date.now() / 1000) + 30 * 24 * 3600;
const mac = require('crypto').createHmac('sha256', secret).update(`${userId}.${exp}`).digest('hex');
const token = `${exp}.${mac}`;
```

During development you can mint tokens in the web UI (**App keys → User token**).

## 5. Send notifications from your backend

Use any AWS SDK pointed at OpenSNS (credentials from the OpenSNS UI or OpenIAM):

```go
client := awssns.New(awssns.Options{
    Region:       "us-east-1",
    BaseEndpoint: aws.String("https://sns.example.com"),
    Credentials:  credentials.NewStaticCredentialsProvider(accessKey, secretKey, ""),
})

// Every device of a user (Android + iOS + web)
client.Publish(ctx, &awssns.PublishInput{
    TargetArn: aws.String("arn:aws:sns:us-east-1:123456789012:user/alice"),
    Subject:   aws.String("Order shipped"),
    Message:   aws.String("Order #42 is on its way"),
})

// Everybody subscribed to a topic
client.Publish(ctx, &awssns.PublishInput{TopicArn: aws.String(newsTopicARN), Message: aws.String("Breaking news")})
```

```js
// Node.js (AWS SDK v3)
import { SNSClient, PublishCommand } from '@aws-sdk/client-sns';
const sns = new SNSClient({ region: 'us-east-1', endpoint: 'https://sns.example.com' });
await sns.send(new PublishCommand({
  TargetArn: 'arn:aws:sns:us-east-1:123456789012:user/alice',
  MessageStructure: 'json',
  Message: JSON.stringify({
    default: 'Order #42 is on its way',
    GCM: JSON.stringify({ notification: { title: 'Order shipped', body: 'Order #42' }, data: { route: '/orders/42' } }),
  }),
}));
```

Use `MessageStructure=json` with a `GCM` entry to send FCM `data` (e.g. a route to open on tap); see
[payloads](mobile-push.md#payloads). The runnable Go version is
[`apps/go/sns/playground/backend_example`](../../apps/go/sns/playground/backend_example/main.go).

## 6. Check deliveries

- **Delivery log**: every delivery with its status (`pending`, `retrying`, `success`, `failed`), attempts
  and error (e.g. `FCM 404 UNREGISTERED`). Filter by message or user.
- **Mobile push → app**: endpoints, their user, and whether delivery disabled them (hover the badge for the
  reason). **Send test** sends a notification to one device or user.
- **Test inbox**: what `FAKE` endpoints received.

## Without Firebase

- **iOS only**: create an `APNS` (or `APNS_SANDBOX` for debug builds) application with your `.p8` key and
  register the APNs device token (e.g. from `FirebaseMessaging.instance.getAPNSToken()` or a native plugin)
  with `platform: PushPlatform.apns`.
- **Web only**: create a `WEBPUSH` application (generate VAPID keys in the UI), subscribe in the browser
  with `applicationServerKey` = `config().applicationFor(PushPlatform.webPush)!.vapidPublicKey`, and
  register `jsonEncode(pushSubscription)` as the token with `platform: PushPlatform.webPush`.
