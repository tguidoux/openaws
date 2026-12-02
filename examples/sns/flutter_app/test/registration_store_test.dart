import 'package:flutter_test/flutter_test.dart';
import 'package:opensns/opensns.dart';
import 'package:shared_preferences/shared_preferences.dart';

// The registration survives app restarts through shared_preferences, so a
// refreshed FCM token updates the same endpoint (see PushService).
void main() {
  test('registration is persisted in shared_preferences', () async {
    SharedPreferences.setMockInitialValues({});
    final store = JsonRegistrationStore(
      read: () async => (await SharedPreferences.getInstance()).getString('opensns.registration'),
      write: (v) async {
        final prefs = await SharedPreferences.getInstance();
        v == null ? await prefs.remove('opensns.registration') : await prefs.setString('opensns.registration', v);
      },
    );
    const reg = Registration(endpointArn: 'arn:e', platformApplicationArn: 'arn:a', token: 'fcm', userId: 'alice');
    await store.write(reg);
    expect((await store.read())!.userId, 'alice');
    await store.write(null);
    expect(await store.read(), isNull);
  });
}
