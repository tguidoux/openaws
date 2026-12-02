# OpenSNS Examples

Ready-to-use examples for running OpenSNS in various environments.

## Quick Reference

| Example | Command |
|---------|---------|
| Run locally | `bazel run //apps/go/sns/server:sns-server` |
| Docker | `docker run -p 9420:9420 -p 9421:9421 -e SNS__SERVERSECRET=$(openssl rand -hex 32) ghcr.io/tguidoux/openaws/sns-server:latest` |
| Docker Compose | `docker compose -f examples/sns/docker-compose/docker-compose.yml up` |
| Local openaws stack | `bazel run //apps/docker_compose/openaws:stack.up` |
| Kubernetes (raw manifests) | `kubectl apply -f examples/sns/kubernetes/k8s.yaml` |
| Helm | `helm install sns deploy/helm/sns --set secret.serverSecret=$(openssl rand -hex 32)` |
| Helm (umbrella) | `helm install openaws deploy/helm/openaws --set sns.enabled=true --set sns.secret.serverSecret=...` |

## Calling the API

OpenSNS speaks the Amazon SNS API (Query and JSON protocols) signed with SigV4, so the AWS CLI and SDKs work
unchanged. [commands/quick-start.sh](commands/quick-start.sh) creates a topic, an SQS subscriber, a FAKE
mobile push application with a device, and publishes to all of them with the AWS CLI:

```bash
examples/sns/commands/quick-start.sh
```

## Flutter app

[flutter_app](flutter_app) is a Flutter app (Android, iOS, web) that receives push notifications through
Firebase Cloud Messaging and OpenSNS:

1. In the OpenSNS UI: create a platform application (**FAKE** to start, then **GCM** with your Firebase
   service account key), a topic `news`, and an **app key** for them.
2. `cd examples/sns/flutter_app && flutterfire configure` (generates `lib/firebase_options.dart`).
3. Run it:

   ```bash
   flutter run --dart-define=OPENSNS_ENDPOINT=http://10.0.2.2:9420 \
               --dart-define=OPENSNS_APP_KEY=osk_...        # Android emulator → host
   ```

4. Tap **Enable notifications**, then send from the UI (**Send test**) or your backend.

[lib/push_service.dart](flutter_app/lib/push_service.dart) is the reusable part: permission, token
registration, token refresh, user attachment. See the [Flutter guide](../../docs/sns/flutter.md).

## Backend

[apps/go/sns/playground/backend_example](../../apps/go/sns/playground/backend_example/main.go) publishes to a
device, a topic and a user with the AWS SDK for Go, and signs user tokens:

```bash
bazel run //apps/go/sns/playground/backend_example:backend_example
```
