/// Push platforms of OpenSNS platform applications.
enum PushPlatform {
  /// Firebase Cloud Messaging (Android, iOS through APNs, web).
  gcm('GCM'),

  /// Apple Push Notification service (production).
  apns('APNS'),

  /// Apple Push Notification service (development builds).
  apnsSandbox('APNS_SANDBOX'),

  /// Web Push (VAPID), for Flutter web without Firebase.
  webPush('WEBPUSH'),

  /// Captured by OpenSNS (UI "Test inbox"), for development.
  fake('FAKE');

  const PushPlatform(this.wireName);

  /// The platform name used by the API ("GCM", "APNS", ...).
  final String wireName;

  /// Parses an API platform name (null when unknown).
  static PushPlatform? fromWire(String name) {
    for (final p in values) {
      if (p.wireName == name) return p;
    }
    return null;
  }
}

/// A platform application the app key may register devices to.
class DeviceApplication {
  /// Creates a device application.
  const DeviceApplication({
    required this.arn,
    required this.name,
    required this.platformName,
    this.vapidPublicKey,
  });

  /// Parses the JSON returned by the API.
  factory DeviceApplication.fromJson(Map<String, dynamic> json) =>
      DeviceApplication(
        arn: json['platformApplicationArn'] as String,
        name: json['name'] as String? ?? '',
        platformName: json['platform'] as String? ?? '',
        vapidPublicKey: json['vapidPublicKey'] as String?,
      );

  /// The platform application ARN.
  final String arn;

  /// The application name.
  final String name;

  /// The platform name ("GCM", "APNS", "WEBPUSH", ...).
  final String platformName;

  /// The VAPID public key (WEBPUSH applications), used as the
  /// applicationServerKey of a browser push subscription.
  final String? vapidPublicKey;

  /// The platform, or null when this SDK does not know it.
  PushPlatform? get platform => PushPlatform.fromWire(platformName);

  @override
  String toString() => 'DeviceApplication($name, $platformName)';
}

/// What an app key allows.
class DeviceConfig {
  /// Creates a device configuration.
  const DeviceConfig({required this.applications, required this.topics});

  /// Parses the JSON returned by the API.
  factory DeviceConfig.fromJson(Map<String, dynamic> json) => DeviceConfig(
        applications: [
          for (final a in (json['applications'] as List? ?? const []))
            DeviceApplication.fromJson(a as Map<String, dynamic>),
        ],
        topics: [
          for (final t in (json['topics'] as List? ?? const [])) t as String
        ],
      );

  /// Platform applications devices may register to.
  final List<DeviceApplication> applications;

  /// Topic names or patterns ("alerts-*") devices may subscribe to.
  final List<String> topics;

  /// The first application of [platform], or null.
  DeviceApplication? applicationFor(PushPlatform platform) {
    for (final a in applications) {
      if (a.platform == platform) return a;
    }
    return null;
  }
}

/// The endpoint of a registered device, persisted by a [RegistrationStore].
class Registration {
  /// Creates a registration.
  const Registration({
    required this.endpointArn,
    required this.platformApplicationArn,
    required this.token,
    this.userId,
    this.enabled = true,
  });

  /// Parses a stored registration.
  factory Registration.fromJson(Map<String, dynamic> json) => Registration(
        endpointArn: json['endpointArn'] as String,
        platformApplicationArn: json['platformApplicationArn'] as String,
        token: json['token'] as String,
        userId: json['userId'] as String?,
        enabled: json['enabled'] as bool? ?? true,
      );

  /// The endpoint ARN (use it as TargetArn to publish to this device).
  final String endpointArn;

  /// The platform application ARN.
  final String platformApplicationArn;

  /// The push token the endpoint delivers to.
  final String token;

  /// The user the device belongs to (null for anonymous devices).
  final String? userId;

  /// Whether the endpoint is enabled.
  final bool enabled;

  /// The JSON form, for persistence.
  Map<String, dynamic> toJson() => {
        'endpointArn': endpointArn,
        'platformApplicationArn': platformApplicationArn,
        'token': token,
        if (userId != null) 'userId': userId,
        'enabled': enabled,
      };

  @override
  String toString() => 'Registration($endpointArn, user: $userId)';
}

/// A user the device is registered for: the user ID and the user token your
/// backend computed with [UserTokenSigner] after authenticating the user.
class DeviceUser {
  /// Creates a device user.
  const DeviceUser({required this.id, required this.token});

  /// The user ID (as known by your backend).
  final String id;

  /// The user token signed by your backend.
  final String token;
}
