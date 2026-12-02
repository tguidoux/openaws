# OpenSNS Flutter example

A Flutter app (Android, iOS, web) receiving push notifications from OpenSNS through Firebase Cloud
Messaging, with the [`opensns`](../../../sdks/flutter/opensns) Dart package.

- [lib/push_service.dart](lib/push_service.dart): permission, FCM token registration as an SNS endpoint,
  token refresh, user attachment, deregistration (copy it into your app).
- [lib/main.dart](lib/main.dart): UI to enable notifications, attach a user, toggle topics and list
  received messages.

## Run

1. Start OpenSNS (`bazel run //apps/go/sns/server:sns-server`) and, in its web UI, create a platform
   application (`FAKE` to try without Firebase delivery, `GCM` with your Firebase service account key), a
   topic `news`, and an app key allowing them.
2. Configure Firebase: `flutterfire configure` (replaces `lib/firebase_options.dart`). For iOS, enable
   Push Notifications and upload your APNs key to Firebase; for web, fill in `web/firebase-messaging-sw.js`.
3. Run:

   ```bash
   flutter run --dart-define=OPENSNS_ENDPOINT=http://10.0.2.2:9420 --dart-define=OPENSNS_APP_KEY=osk_...
   # web: add --dart-define=FIREBASE_VAPID_KEY=<Firebase web push certificate key>
   ```

4. Tap **Enable notifications** and send a notification from the OpenSNS UI (**Send test**), the AWS CLI
   (`aws sns publish --target-arn <endpoint ARN> --message hi`) or your backend.

To receive messages sent to a user, enter the user ID and a user token (OpenSNS UI → App keys → User token,
or signed by your backend with `UserTokenSigner`), then **Update user**.

See the [Flutter guide](../../../docs/sns/flutter.md).
