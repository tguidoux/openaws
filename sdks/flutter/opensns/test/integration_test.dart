// Runs against a live OpenSNS server when these variables are set:
//
//   OPENSNS_ENDPOINT=http://localhost:9420
//   OPENSNS_APP_KEY=osk_...          (app key with a FAKE application and topic "news")
//   OPENSNS_USER_SECRET=...          (its user secret)
//
//   dart test test/integration_test.dart
import 'dart:io';

import 'package:opensns/opensns.dart';
import 'package:test/test.dart';

void main() {
  final endpoint = Platform.environment['OPENSNS_ENDPOINT'];
  final appKey = Platform.environment['OPENSNS_APP_KEY'];
  final userSecret = Platform.environment['OPENSNS_USER_SECRET'];
  final skip = endpoint == null || appKey == null || userSecret == null
      ? 'set OPENSNS_ENDPOINT, OPENSNS_APP_KEY and OPENSNS_USER_SECRET'
      : false;

  test('device lifecycle against a live server', () async {
    final sns = OpenSNS(endpoint: Uri.parse(endpoint!), appKey: appKey!);
    final cfg = await sns.config();
    expect(cfg.applicationFor(PushPlatform.fake), isNotNull);

    final user = DeviceUser(
        id: 'dart-it', token: UserTokenSigner(userSecret!).sign('dart-it'));
    final token = 'dart-it-${DateTime.now().microsecondsSinceEpoch}';
    final reg = await sns.register(
        token: token,
        platform: PushPlatform.fake,
        user: user,
        topics: ['news']);
    expect(reg.userId, 'dart-it');
    expect(await sns.subscriptions(), contains('news'));

    final refreshed = await sns.updateToken('$token-2', user: user);
    expect(refreshed!.endpointArn, reg.endpointArn);

    await expectLater(
      sns.register(
          token: token,
          platform: PushPlatform.fake,
          user: const DeviceUser(id: 'dart-it', token: '1.bad')),
      throwsA(isA<OpenSNSException>()
          .having((e) => e.isAuthorizationError, 'auth error', true)),
    );

    await sns.unsubscribe('news');
    expect(await sns.subscriptions(), isNot(contains('news')));
    await sns.deregister();
    expect(await sns.registration, isNull);
    sns.close();
  }, skip: skip);
}
