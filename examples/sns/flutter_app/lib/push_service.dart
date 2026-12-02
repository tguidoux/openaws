import 'dart:async';

import 'package:firebase_messaging/firebase_messaging.dart';
import 'package:flutter/foundation.dart';
import 'package:opensns/opensns.dart';
import 'package:shared_preferences/shared_preferences.dart';

/// Wires Firebase Cloud Messaging to OpenSNS: asks for permission, registers
/// the FCM token as an SNS endpoint (GCM platform application), follows
/// token refreshes and exposes incoming messages.
///
/// FCM delivers to Android, to iOS (through APNs: upload your APNs key in the
/// Firebase console) and to the web, so one GCM platform application covers
/// every Flutter target.
class PushService {
  PushService(
      {required Uri endpoint,
      required String appKey,
      FirebaseMessaging? messaging})
      : _messaging = messaging ?? FirebaseMessaging.instance,
        sns = OpenSNS(endpoint: endpoint, appKey: appKey, store: _prefsStore());

  final FirebaseMessaging _messaging;

  /// The OpenSNS client (registration, topics).
  final OpenSNS sns;

  StreamSubscription<String>? _refresh;
  DeviceUser? _user;

  static RegistrationStore _prefsStore() => JsonRegistrationStore(
        read: () async => (await SharedPreferences.getInstance())
            .getString('opensns.registration'),
        write: (v) async {
          final prefs = await SharedPreferences.getInstance();
          v == null
              ? await prefs.remove('opensns.registration')
              : await prefs.setString('opensns.registration', v);
        },
      );

  /// Messages received while the app is in the foreground.
  Stream<RemoteMessage> get foregroundMessages => FirebaseMessaging.onMessage;

  /// Messages whose notification the user tapped (app in background).
  Stream<RemoteMessage> get openedMessages =>
      FirebaseMessaging.onMessageOpenedApp;

  /// Asks for permission, registers the device and subscribes it to
  /// [topics]. Pass [user] (from your backend) to receive messages sent to
  /// that user on every device. Returns null when permission is denied.
  Future<Registration?> start(
      {DeviceUser? user,
      List<String> topics = const [],
      String? vapidKey}) async {
    final settings = await _messaging.requestPermission();
    if (settings.authorizationStatus == AuthorizationStatus.denied) return null;

    // iOS needs the APNs token before FCM can issue its token.
    if (defaultTargetPlatform == TargetPlatform.iOS && !kIsWeb) {
      await _messaging.getAPNSToken();
    }
    final token = await _messaging.getToken(vapidKey: vapidKey);
    if (token == null) return null;

    _user = user;
    final reg = await sns.register(
        token: token, platform: PushPlatform.gcm, user: user, topics: topics);
    _refresh ??= _messaging.onTokenRefresh
        .listen((t) => sns.updateToken(t, user: _user));
    return reg;
  }

  /// Attaches the device to a user after sign-in (or detaches it with null).
  Future<Registration?> setUser(DeviceUser? user) async {
    _user = user;
    final reg = await sns.registration;
    if (reg == null) return null;
    return sns.register(
        token: reg.token,
        platformApplicationArn: reg.platformApplicationArn,
        user: user);
  }

  /// Stops notifications: deletes the endpoint and the FCM token.
  Future<void> stop() async {
    await _refresh?.cancel();
    _refresh = null;
    await sns.deregister();
    await _messaging.deleteToken();
  }
}
