/// An error returned by OpenSNS (or a transport failure).
class OpenSNSException implements Exception {
  /// Creates an exception.
  const OpenSNSException(this.code, this.message, {this.statusCode});

  /// The OpenSNS error code ("AuthorizationError", "InvalidParameter",
  /// "NotFound", ...), or "NetworkError" for transport failures.
  final String code;

  /// The human-readable message.
  final String message;

  /// The HTTP status code (null for transport failures).
  final int? statusCode;

  /// True when the app key, the user token or the device token was refused.
  bool get isAuthorizationError => code == 'AuthorizationError';

  /// True when the endpoint no longer exists (deleted on the server).
  bool get isNotFound => code == 'NotFound' || statusCode == 404;

  @override
  String toString() =>
      'OpenSNSException($code${statusCode != null ? ', HTTP $statusCode' : ''}): $message';
}

/// Thrown when an operation needs a registered device.
class NotRegisteredException extends OpenSNSException {
  /// Creates the exception.
  const NotRegisteredException()
      : super('NotRegistered',
            'The device is not registered: call register() first');
}
