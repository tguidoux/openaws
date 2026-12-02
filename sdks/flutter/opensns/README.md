# opensns

Dart/Flutter client for [OpenSNS](../../../docs/sns/README.md), the self-hosted, Amazon SNS-compatible
notification service of openaws.

- Register the device's push token (FCM, APNs, Web Push) as an SNS platform endpoint with a public **app
  key**: no AWS credentials in the app.
- Keep the endpoint up to date when the token refreshes (same endpoint ARN, same subscriptions).
- Attach the device to a user (user token signed by your backend) so your backend can notify all of a
  user's devices with one `Publish`.
- Subscribe the device to topics allowed by the app key.

```dart
import 'package:firebase_messaging/firebase_messaging.dart';
import 'package:opensns/opensns.dart';

final sns = OpenSNS(endpoint: Uri.parse('https://sns.example.com'), appKey: 'osk_...');

final token = await FirebaseMessaging.instance.getToken();
await sns.register(
  token: token!,
  platform: PushPlatform.gcm,
  user: DeviceUser(id: 'alice', token: userTokenFromYourBackend),
  topics: ['news'],
);
FirebaseMessaging.instance.onTokenRefresh.listen((t) => sns.updateToken(t));
```

On your backend (never in the app):

```dart
final userToken = UserTokenSigner(userSecret).sign('alice');
```

Persist the registration across launches with a `JsonRegistrationStore` backed by shared_preferences.
See the [Flutter guide](../../../docs/sns/flutter.md) and the
[example app](../../../examples/sns/flutter_app).

## Development

```bash
dart pub get
dart analyze
dart test                       # unit tests
OPENSNS_ENDPOINT=http://localhost:9420 OPENSNS_APP_KEY=osk_... OPENSNS_USER_SECRET=... \
  dart test test/integration_test.dart   # against a running OpenSNS (FAKE application + topic "news")
```
