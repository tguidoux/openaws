import 'dart:convert';

import 'models.dart';

/// Persists the device registration between app launches, so token refreshes
/// update the same endpoint instead of creating a new one.
///
/// Implement it with shared_preferences or flutter_secure_storage in a
/// Flutter app (see [JsonRegistrationStore]); the default
/// [MemoryRegistrationStore] forgets the registration on restart.
abstract class RegistrationStore {
  /// Returns the stored registration, or null.
  Future<Registration?> read();

  /// Stores the registration (null deletes it).
  Future<void> write(Registration? registration);
}

/// A [RegistrationStore] kept in memory.
class MemoryRegistrationStore implements RegistrationStore {
  Registration? _registration;

  @override
  Future<Registration?> read() async => _registration;

  @override
  Future<void> write(Registration? registration) async =>
      _registration = registration;
}

/// A [RegistrationStore] backed by any string key-value storage, e.g.
/// shared_preferences:
///
/// ```dart
/// final prefs = await SharedPreferences.getInstance();
/// final store = JsonRegistrationStore(
///   read: () async => prefs.getString('opensns'),
///   write: (v) async => v == null ? prefs.remove('opensns') : prefs.setString('opensns', v),
/// );
/// ```
class JsonRegistrationStore implements RegistrationStore {
  /// Creates a store from read/write callbacks.
  JsonRegistrationStore({
    required Future<String?> Function() read,
    required Future<void> Function(String? value) write,
  })  : _read = read,
        _write = write;

  final Future<String?> Function() _read;
  final Future<void> Function(String? value) _write;

  @override
  Future<Registration?> read() async {
    final raw = await _read();
    if (raw == null || raw.isEmpty) return null;
    try {
      return Registration.fromJson(jsonDecode(raw) as Map<String, dynamic>);
    } on FormatException {
      return null;
    } on TypeError {
      return null;
    }
  }

  @override
  Future<void> write(Registration? registration) =>
      _write(registration == null ? null : jsonEncode(registration.toJson()));
}
