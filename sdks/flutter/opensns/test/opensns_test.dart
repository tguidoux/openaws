import 'dart:convert';

import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:opensns/opensns.dart';
import 'package:test/test.dart';

/// A fake device API: records requests and answers like OpenSNS.
class FakeServer {
  final requests = <http.Request>[];
  final endpoints = <String, String>{}; // token -> endpoint ARN
  final subscriptions = <String>{};
  int next = 0;

  static const appArn = 'arn:aws:sns:us-east-1:123456789012:app/GCM/android';

  late final client = MockClient((req) async {
    requests.add(req);
    if (req.headers[appKeyHeader] != 'osk_test') {
      return _json(
          401, {'code': 'AuthorizationError', 'message': 'Invalid app key'});
    }
    final body = req.body.isEmpty
        ? <String, dynamic>{}
        : jsonDecode(req.body) as Map<String, dynamic>;
    switch ('${req.method} ${req.url.path}') {
      case 'GET /opensns/v1/device/config':
        return _json(200, {
          'applications': [
            {
              'platformApplicationArn': appArn,
              'name': 'android',
              'platform': 'GCM'
            },
            {
              'platformApplicationArn':
                  'arn:aws:sns:us-east-1:123456789012:app/WEBPUSH/web',
              'name': 'web',
              'platform': 'WEBPUSH',
              'vapidPublicKey': 'BPk'
            },
          ],
          'topics': ['news', 'alerts-*'],
        });
      case 'POST /opensns/v1/device/register':
        final token = body['token'] as String;
        final prev = body['previousToken'] as String?;
        var arn = prev != null ? endpoints.remove(prev) : endpoints[token];
        arn ??=
            'arn:aws:sns:us-east-1:123456789012:endpoint/GCM/android/${next++}';
        endpoints[token] = arn;
        for (final t in (body['topics'] as List? ?? const [])) {
          subscriptions.add(t as String);
        }
        if (body['userId'] != null && body['userToken'] == 'bad') {
          return _json(403, {
            'code': 'AuthorizationError',
            'message': 'Invalid or expired user token'
          });
        }
        return _json(200, {
          'endpointArn': arn,
          'enabled': true,
          'userId': body['userId'],
          'subscriptionArns': []
        });
      case 'POST /opensns/v1/device/subscriptions':
        subscriptions.add(body['topic'] as String);
        return _json(200, {'subscriptionArn': 'arn:sub:${body['topic']}'});
      case 'DELETE /opensns/v1/device/subscriptions':
        subscriptions.remove(body['topic']);
        return _json(200, {'ok': true});
      case 'POST /opensns/v1/device/subscriptions/list':
        return _json(200, {'topics': subscriptions.toList()..sort()});
      case 'POST /opensns/v1/device/deregister':
        endpoints.remove(body['token']);
        return _json(200, {'ok': true});
    }
    return _json(404, {'code': 'NotFound', 'message': 'no route'});
  });

  static http.Response _json(int status, Object body) =>
      http.Response(jsonEncode(body), status,
          headers: {'content-type': 'application/json'});

  Map<String, dynamic> lastBody() =>
      jsonDecode(requests.last.body) as Map<String, dynamic>;
}

void main() {
  late FakeServer server;
  late OpenSNS sns;

  setUp(() {
    server = FakeServer();
    sns = OpenSNS(
        endpoint: Uri.parse('http://sns.test/'),
        appKey: 'osk_test',
        httpClient: server.client);
  });

  test('config lists the allowed applications and topics', () async {
    final cfg = await sns.config();
    expect(cfg.topics, ['news', 'alerts-*']);
    expect(cfg.applicationFor(PushPlatform.gcm)!.arn, FakeServer.appArn);
    expect(cfg.applicationFor(PushPlatform.webPush)!.vapidPublicKey, 'BPk');
    expect(cfg.applicationFor(PushPlatform.apns), isNull);
    await sns.config();
    expect(server.requests, hasLength(1), reason: 'config is cached');
    expect(server.requests.single.url.toString(),
        'http://sns.test/opensns/v1/device/config');
  });

  test('register picks the application by platform and stores the endpoint',
      () async {
    final reg = await sns.register(
      token: 'fcm-1',
      platform: PushPlatform.gcm,
      user: const DeviceUser(id: 'alice', token: 'signed'),
      topics: ['news'],
    );
    expect(reg.endpointArn, endsWith('/0'));
    expect(reg.userId, 'alice');
    expect(server.lastBody(), {
      'platformApplicationArn': FakeServer.appArn,
      'token': 'fcm-1',
      'userId': 'alice',
      'userToken': 'signed',
      'topics': ['news'],
    });
    expect((await sns.registration)!.token, 'fcm-1');
  });

  test('token refresh keeps the same endpoint', () async {
    final first =
        await sns.register(token: 'fcm-1', platform: PushPlatform.gcm);
    final events = <Registration?>[];
    sns.registrations.listen(events.add);
    final second = await sns.updateToken('fcm-2');
    expect(server.lastBody()['previousToken'], 'fcm-1');
    expect(second!.endpointArn, first.endpointArn);
    expect(second.token, 'fcm-2');
    await sns.updateToken('fcm-2');
    expect(server.requests.where((r) => r.url.path.endsWith('/register')),
        hasLength(2),
        reason: 'same token is a no-op');
    await Future<void>.delayed(Duration.zero);
    expect(events.single!.token, 'fcm-2');
  });

  test('updateToken does nothing before register', () async {
    expect(await sns.updateToken('x'), isNull);
    expect(server.requests, isEmpty);
  });

  test('topics', () async {
    expect(() => sns.subscribe('news'), throwsA(isA<NotRegisteredException>()));
    await sns.register(token: 'fcm-1', platform: PushPlatform.gcm);
    await sns.subscribe('news');
    await sns.subscribe('alerts-eu');
    expect(server.lastBody(), {
      'endpointArn': endsWith('/0'),
      'token': 'fcm-1',
      'topic': 'alerts-eu'
    });
    expect(await sns.subscriptions(), ['alerts-eu', 'news']);
    await sns.unsubscribe('news');
    expect(await sns.subscriptions(), ['alerts-eu']);
  });

  test('deregister clears the registration', () async {
    await sns.register(token: 'fcm-1', platform: PushPlatform.gcm);
    await sns.deregister();
    expect(await sns.registration, isNull);
    expect(server.endpoints, isEmpty);
    await sns.deregister();
  });

  test('errors carry the OpenSNS code', () async {
    final bad = OpenSNS(
        endpoint: Uri.parse('http://sns.test'),
        appKey: 'nope',
        httpClient: server.client);
    await expectLater(
      bad.config(),
      throwsA(isA<OpenSNSException>()
          .having((e) => e.code, 'code', 'AuthorizationError')
          .having((e) => e.statusCode, 'status', 401)
          .having((e) => e.isAuthorizationError, 'isAuthorizationError', true)),
    );
    await expectLater(
      sns.register(
          token: 't',
          platform: PushPlatform.gcm,
          user: const DeviceUser(id: 'a', token: 'bad')),
      throwsA(
          isA<OpenSNSException>().having((e) => e.statusCode, 'status', 403)),
    );
    await expectLater(sns.register(token: 't', platform: PushPlatform.apns),
        throwsA(isA<OpenSNSException>()));
    await expectLater(
        sns.register(token: 't'), throwsA(isA<OpenSNSException>()),
        reason: 'several applications need an explicit platform');
  });

  test('network failures are OpenSNSExceptions', () async {
    final offline = OpenSNS(
      endpoint: Uri.parse('http://sns.test'),
      appKey: 'osk_test',
      httpClient:
          MockClient((_) => throw http.ClientException('connection refused')),
    );
    await expectLater(
        offline.config(),
        throwsA(isA<OpenSNSException>()
            .having((e) => e.code, 'code', 'NetworkError')));
  });

  test('JsonRegistrationStore round-trips and ignores corrupt data', () async {
    String? saved;
    final store = JsonRegistrationStore(
        read: () async => saved, write: (v) async => saved = v);
    const reg = Registration(
        endpointArn: 'arn:e',
        platformApplicationArn: 'arn:a',
        token: 't',
        userId: 'u');
    await store.write(reg);
    final back = await store.read();
    expect(back!.toJson(), reg.toJson());
    saved = '{not json';
    expect(await store.read(), isNull);
    await store.write(null);
    expect(saved, isNull);
  });

  test('UserTokenSigner matches the OpenSNS format', () {
    final signer = UserTokenSigner('secret');
    final token = signer.sign('alice',
        ttl: const Duration(hours: 1),
        now: DateTime.fromMillisecondsSinceEpoch(1700000000000));
    // printf "alice.1700003600" | openssl dgst -sha256 -hmac secret
    expect(token,
        '1700003600.fe02a303e6e357bbab7a6c644bd18f9e3e2db72ab954cccab1faab918d715e49');
  });
}
