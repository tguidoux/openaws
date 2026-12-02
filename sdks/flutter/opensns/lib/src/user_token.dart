import 'dart:convert';

import 'package:crypto/crypto.dart';

/// Signs user tokens: they prove to OpenSNS that a device acts for a user.
///
/// **Use it on your backend only** (a Dart server, Cloud Function, ...): the
/// user secret of an app key must never ship in an app. After authenticating
/// the user, return `signer.sign(userId)` to the app, which passes it to
/// [OpenSNS.register] as a `DeviceUser`.
///
/// The token is `<expiry unix seconds>.<hex HMAC-SHA256(secret, "<userId>.<expiry>")>`,
/// easy to compute in any language.
class UserTokenSigner {
  /// Creates a signer with the app key's user secret.
  UserTokenSigner(this.userSecret);

  /// The user secret of the app key.
  final String userSecret;

  /// Returns a token for [userId], valid for [ttl] (default 30 days).
  String sign(String userId,
      {Duration ttl = const Duration(days: 30), DateTime? now}) {
    final expires =
        (now ?? DateTime.now()).add(ttl).millisecondsSinceEpoch ~/ 1000;
    final mac = Hmac(sha256, utf8.encode(userSecret))
        .convert(utf8.encode('$userId.$expires'));
    return '$expires.$mac';
  }
}
