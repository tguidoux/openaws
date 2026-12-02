import 'dart:async';
import 'dart:convert';

import 'package:http/http.dart' as http;

import 'errors.dart';
import 'models.dart';
import 'store.dart';

/// Header carrying the app key of device API requests.
const appKeyHeader = 'X-OpenSNS-App-Key';

/// Client of the OpenSNS device API (`/opensns/v1/device/...`).
///
/// It registers this device (its FCM, APNs or Web Push token) as an SNS
/// platform endpoint with a public app key, keeps the endpoint up to date
/// when the token refreshes, attaches it to a user, and subscribes it to
/// topics. Your backend then sends notifications with any AWS SDK (Publish
/// to a topic, to the endpoint ARN, or to every device of a user).
///
/// ```dart
/// final sns = OpenSNS(endpoint: Uri.parse('https://sns.example.com'), appKey: 'osk_...');
/// final token = await FirebaseMessaging.instance.getToken();
/// await sns.register(token: token!, platform: PushPlatform.gcm, topics: ['news']);
/// FirebaseMessaging.instance.onTokenRefresh.listen((t) => sns.updateToken(t));
/// ```
class OpenSNS {
  /// Creates a client for the OpenSNS API at [endpoint] (e.g.
  /// `http://10.0.2.2:9420` from the Android emulator).
  OpenSNS({
    required Uri endpoint,
    required this.appKey,
    RegistrationStore? store,
    http.Client? httpClient,
    this.timeout = const Duration(seconds: 15),
  })  : endpoint = _trimSlash(endpoint),
        store = store ?? MemoryRegistrationStore(),
        _http = httpClient ?? http.Client();

  /// The OpenSNS API base URL.
  final Uri endpoint;

  /// The public app key (created in the OpenSNS web UI, "App keys").
  final String appKey;

  /// Where the device registration is persisted.
  final RegistrationStore store;

  /// Timeout of each request.
  final Duration timeout;

  final http.Client _http;
  DeviceConfig? _config;
  final _registrations = StreamController<Registration?>.broadcast();

  static Uri _trimSlash(Uri u) {
    final path =
        u.path.endsWith('/') ? u.path.substring(0, u.path.length - 1) : u.path;
    return u.replace(path: path);
  }

  /// Emits the registration whenever it changes (null after [deregister]).
  Stream<Registration?> get registrations => _registrations.stream;

  /// The stored registration, or null when the device is not registered.
  Future<Registration?> get registration => store.read();

  /// Fetches what the app key allows (applications and topics). The result
  /// is cached; pass [refresh] to fetch it again.
  Future<DeviceConfig> config({bool refresh = false}) async {
    if (_config != null && !refresh) return _config!;
    final json = await _send('GET', 'config');
    return _config = DeviceConfig.fromJson(json);
  }

  /// Registers this device: creates (or updates) its endpoint for [token]
  /// on the platform application of [platform] (or [platformApplicationArn]),
  /// optionally for [user] and subscribed to [topics].
  ///
  /// Calling it again with a new token moves the existing endpoint to the
  /// new token (same endpoint ARN, same subscriptions). Call it after sign-in
  /// with a [user] to attach the device to that user, and after sign-out
  /// without one to detach it.
  Future<Registration> register({
    required String token,
    PushPlatform? platform,
    String? platformApplicationArn,
    DeviceUser? user,
    List<String> topics = const [],
    String? customUserData,
  }) async {
    if (token.isEmpty) {
      throw const OpenSNSException(
          'InvalidParameter', 'token must not be empty');
    }
    final appArn = platformApplicationArn ?? await _applicationArn(platform);
    final previous = await store.read();
    final json = await _send('POST', 'register', {
      'platformApplicationArn': appArn,
      'token': token,
      if (previous != null &&
          previous.platformApplicationArn == appArn &&
          previous.token != token)
        'previousToken': previous.token,
      if (user != null) 'userId': user.id,
      if (user != null) 'userToken': user.token,
      if (customUserData != null) 'customUserData': customUserData,
      if (topics.isNotEmpty) 'topics': topics,
    });
    final reg = Registration(
      endpointArn: json['endpointArn'] as String,
      platformApplicationArn: appArn,
      token: token,
      userId: json['userId'] as String?,
      enabled: json['enabled'] as bool? ?? true,
    );
    await store.write(reg);
    _registrations.add(reg);
    return reg;
  }

  /// Updates the endpoint after the push service refreshed the token (keeps
  /// the user). Does nothing when the device is not registered.
  Future<Registration?> updateToken(String token, {DeviceUser? user}) async {
    final current = await store.read();
    if (current == null || current.token == token) return current;
    return register(
        token: token,
        platformApplicationArn: current.platformApplicationArn,
        user: user);
  }

  /// Subscribes the device to [topic] (a topic name allowed by the app key).
  Future<String> subscribe(String topic) async {
    final reg = await _requireRegistration();
    final json = await _send('POST', 'subscriptions', _device(reg, topic));
    return json['subscriptionArn'] as String;
  }

  /// Unsubscribes the device from [topic].
  Future<void> unsubscribe(String topic) async {
    final reg = await _requireRegistration();
    await _send('DELETE', 'subscriptions', _device(reg, topic));
  }

  /// Lists the topics the device is subscribed to.
  Future<List<String>> subscriptions() async {
    final reg = await _requireRegistration();
    final json = await _send('POST', 'subscriptions/list', _device(reg));
    return [for (final t in (json['topics'] as List? ?? const [])) t as String];
  }

  /// Deletes the device endpoint and its subscriptions (e.g. when the user
  /// disables notifications).
  Future<void> deregister() async {
    final reg = await store.read();
    if (reg == null) return;
    try {
      await _send('POST', 'deregister', _device(reg));
    } on OpenSNSException catch (e) {
      if (!e.isNotFound) rethrow;
    }
    await store.write(null);
    _registrations.add(null);
  }

  /// Closes the HTTP client.
  void close() {
    _http.close();
    _registrations.close();
  }

  Map<String, dynamic> _device(Registration reg, [String? topic]) => {
        'endpointArn': reg.endpointArn,
        'token': reg.token,
        if (topic != null) 'topic': topic,
      };

  Future<Registration> _requireRegistration() async {
    final reg = await store.read();
    if (reg == null) throw const NotRegisteredException();
    return reg;
  }

  Future<String> _applicationArn(PushPlatform? platform) async {
    final cfg = await config();
    if (platform != null) {
      final app = cfg.applicationFor(platform);
      if (app == null) {
        throw OpenSNSException('InvalidParameter',
            'The app key has no ${platform.wireName} platform application');
      }
      return app.arn;
    }
    if (cfg.applications.length == 1) return cfg.applications.single.arn;
    throw const OpenSNSException('InvalidParameter',
        'The app key has several platform applications: pass platform or platformApplicationArn');
  }

  Future<Map<String, dynamic>> _send(String method, String path,
      [Map<String, dynamic>? body]) async {
    final uri =
        endpoint.replace(path: '${endpoint.path}/opensns/v1/device/$path');
    final req = http.Request(method, uri)
      ..headers[appKeyHeader] = appKey
      ..headers['Accept'] = 'application/json';
    if (body != null) {
      req.headers['Content-Type'] = 'application/json';
      req.body = jsonEncode(body);
    }
    http.Response resp;
    try {
      resp = await http.Response.fromStream(
          await _http.send(req).timeout(timeout));
    } on TimeoutException {
      throw const OpenSNSException('NetworkError', 'request timed out');
    } on http.ClientException catch (e) {
      throw OpenSNSException('NetworkError', e.message);
    }
    Map<String, dynamic> json = const {};
    if (resp.body.isNotEmpty) {
      try {
        json = jsonDecode(resp.body) as Map<String, dynamic>;
      } on FormatException {
        throw OpenSNSException(
            'InvalidResponse', 'unexpected response: ${resp.body}',
            statusCode: resp.statusCode);
      }
    }
    if (resp.statusCode < 200 || resp.statusCode >= 300) {
      throw OpenSNSException(
        json['code'] as String? ?? 'HTTP${resp.statusCode}',
        json['message'] as String? ?? resp.reasonPhrase ?? 'request failed',
        statusCode: resp.statusCode,
      );
    }
    return json;
  }
}
