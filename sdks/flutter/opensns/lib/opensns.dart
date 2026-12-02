/// Client for OpenSNS (openaws): register Flutter/Dart devices for push
/// notifications with an app key, subscribe them to topics, and sign user
/// tokens on your backend.
///
/// See https://github.com/tguidoux/openaws/blob/main/docs/sns/flutter.md.
library;

export 'src/client.dart' show OpenSNS, appKeyHeader;
export 'src/errors.dart';
export 'src/models.dart';
export 'src/store.dart';
export 'src/user_token.dart';
