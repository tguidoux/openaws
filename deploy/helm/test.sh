#!/usr/bin/env bash
# Lints and renders every openaws Helm chart and checks the expected resources.
# Optional: BOOT=1 also starts each server binary with the config rendered by
# its chart (requires bazel) to prove the chart produces a valid config.yaml.
set -euo pipefail
cd "$(dirname "$0")"

SERVICES=(ssm sqs cloudwatch tickets flags iam ecr s3 sns)
SERVICES=(ssm sqs cloudwatch tickets flags iam codedeploy)
fail() { echo "❌ $*" >&2; exit 1; }
expect_kinds() { # <rendered> <kind>...
  local out=$1; shift
  for k in "$@"; do grep -q "^kind: $k$" <<<"$out" || fail "missing kind $k"; done
}

for c in "${SERVICES[@]}" console openaws; do
  helm dependency update "$c" >/dev/null
done

for s in "${SERVICES[@]}"; do
  echo "▶ $s"
  helm lint "$s" --set secret.serverSecret=x >/dev/null
  helm lint "$s" -f "$s/values.prod.yaml" --set secret.existingSecret=x >/dev/null
  out=$(helm template t "$s" --set secret.serverSecret=x)
  expect_kinds "$out" ServiceAccount Secret ConfigMap Service Deployment
  out=$(helm template t "$s" -f "$s/values.prod.yaml" --set secret.existingSecret=x \
    --set autoscaling.enabled=true --set networkPolicy.enabled=true --set serviceMonitor.enabled=true)
  expect_kinds "$out" ConfigMap Service Deployment Ingress PersistentVolumeClaim PodDisruptionBudget \
    HorizontalPodAutoscaler NetworkPolicy ServiceMonitor
  grep -q "kind: Secret$" <<<"$out" && fail "$s: Secret rendered although existingSecret is set"
  grep -q "${s^^}__SERVERSECRET" <<<"$out" || fail "$s: server secret env var not wired"
  if helm template t "$s" >/dev/null 2>&1; then fail "$s: rendering without a secret must fail"; fi
done

echo "▶ web UI exposure defaults"
out=$(helm template t sqs --set secret.serverSecret=x)
grep -q "kind: NetworkPolicy" <<<"$out" || fail "sqs: NetworkPolicy must be on by default"
grep -A4 "^    - name: ui$" <<<"$(awk '/^kind: Service$/,/selector:/' <<<"$out")" | grep -q port && fail "sqs: UI port must not be on the Service without a console"
grep -B3 -A1 "port: ui$" <<<"$out" | grep -q "app.kubernetes.io/name: console" || fail "sqs: NetworkPolicy must restrict the UI port to the console"
out=$(helm template t sqs --set secret.serverSecret=x --set service.exposeUI=true)
grep -q "targetPort: ui" <<<"$out" || fail "sqs: service.exposeUI must publish the UI port"
out=$(helm template t sqs --set secret.serverSecret=x --set networkPolicy.ingress.allowAll=true)
grep -q "port: ui$" <<<"$out" && fail "sqs: networkPolicy.ingress.allowAll must allow every port"
ui_ingress=(--set secret.serverSecret=x --set ingress.enabled=true --set 'ingress.hosts[0].host=a' --set 'ingress.hosts[0].port=ui'
  --set 'ingress.hosts[0].paths[0].path=/' --set 'ingress.hosts[0].paths[0].pathType=Prefix')
if helm template t sqs "${ui_ingress[@]}" >/dev/null 2>&1; then fail "sqs: an ingress to the UI must require ingress.allowUI"; fi
helm template t sqs "${ui_ingress[@]}" --set ingress.allowUI=true >/dev/null || fail "sqs: ingress.allowUI must allow a UI ingress"

echo "▶ cloudwatch extra listener ports"
out=$(helm template t cloudwatch --set secret.serverSecret=x)
grep -q "name: otlp-grpc" <<<"$out" || fail "cloudwatch: OTLP gRPC port not exposed"
grep -B1 -A2 "name: statsd" <<<"$out" | grep -q "protocol: UDP" || fail "cloudwatch: StatsD UDP port not exposed"
out=$(helm template t sqs --set secret.serverSecret=x)
grep -q "protocol: UDP" <<<"$out" && fail "sqs: extraPorts must default to none"

echo "▶ ssm agent DaemonSet"
expect_kinds "$(helm template t ssm --set secret.serverSecret=x --set agent.enabled=true --set agent.activationSecret=a)" DaemonSet

echo "▶ openaws umbrella"
helm lint openaws --set ssm.enabled=true --set ssm.secret.serverSecret=x --set sqs.enabled=true --set sqs.secret.serverSecret=x >/dev/null
out=$(helm template t openaws --set ssm.enabled=true --set ssm.secret.serverSecret=x --set sqs.enabled=true --set sqs.secret.serverSecret=x)
grep -q "name: t-ssm$" <<<"$out" || fail "umbrella: ssm not rendered"
grep -q "name: t-sqs$" <<<"$out" || fail "umbrella: sqs not rendered"
out=$(helm template t openaws --set sqs.enabled=true --set sqs.secret.serverSecret=x)
grep -q "name: t-ssm$" <<<"$out" && fail "umbrella: ssm rendered although disabled"
grep -q "name: t-cloudwatch$" <<<"$out" && fail "umbrella: cloudwatch rendered although disabled"
out=$(helm template t openaws --set cloudwatch.enabled=true --set cloudwatch.secret.serverSecret=x)
grep -q "name: t-cloudwatch$" <<<"$out" || fail "umbrella: cloudwatch not rendered"

echo "▶ console"
helm lint console --set openaws.token.value=x >/dev/null
expect_kinds "$(helm template t console --set openaws.token.value=x)" Secret ConfigMap PersistentVolumeClaim Service Deployment
if helm template t console >/dev/null 2>&1; then fail "console: rendering without a token must fail"; fi

echo "▶ openaws umbrella: console + auto-registration"
umbrella=(--set global.openaws.token.value=tok --set console.enabled=true --set global.openaws.consoleEnabled=true)
for s in "${SERVICES[@]}"; do umbrella+=(--set "$s.enabled=true" --set "$s.secret.serverSecret=x"); done
helm lint openaws "${umbrella[@]}" >/dev/null
out=$(helm template t openaws "${umbrella[@]}")
grep -q "name: openaws-console$" <<<"$out" || fail "umbrella: console not rendered"
[[ $(grep -c "name: OPENAWS__CONSOLE__URL" <<<"$out") == "${#SERVICES[@]}" ]] || fail "umbrella: every service must register with the console"
[[ $(grep -c "targetPort: ui" <<<"$out") == "${#SERVICES[@]}" ]] || fail "umbrella: with the console, every Service must publish its UI port for the proxy"
[[ $(grep -c "name: openaws-token$" <<<"$out") -ge "$(( ${#SERVICES[@]} + 2 ))" ]] || fail "umbrella: services and console must share the openaws-token Secret"
out=$(helm template t openaws --set global.openaws.token.value=tok --set sqs.enabled=true --set sqs.secret.serverSecret=x)
grep -q "OPENAWS__TOKEN" <<<"$out" || fail "umbrella: admin API token not wired without console"
grep -q "OPENAWS__CONSOLE__URL" <<<"$out" && fail "umbrella: services must not register when the console is disabled"
out=$(helm template t openaws --set sqs.enabled=true --set sqs.secret.serverSecret=x)
grep -q "OPENAWS__" <<<"$out" && fail "umbrella: openaws integration must be off without a token"
out=$(helm template t openaws --set console.enabled=true --set global.openaws.consoleEnabled=true \
  --set global.openaws.token.secretName=mysec --set global.openaws.token.secretKey=mykey --set sqs.enabled=true --set sqs.secret.serverSecret=x)
[[ $(grep -c "key: mykey" <<<"$out") == 2 ]] || fail "umbrella: global.openaws.token.secretKey must reach the console and services"
grep -q "name: openaws-token$" <<<"$out" && fail "umbrella: must not create a token Secret when an existing one is used"
if helm template t openaws --set console.enabled=true --set global.openaws.consoleEnabled=true >/dev/null 2>&1; then fail "umbrella: console without token must fail"; fi
if helm template t openaws --set console.enabled=true --set global.openaws.token.value=x >/dev/null 2>&1; then fail "umbrella: console.enabled without global.openaws.consoleEnabled must fail"; fi

echo "▶ openaws umbrella: OpenIAM enforcement"
iam=(--set global.openaws.token.value=tok --set iam.enabled=true --set global.openaws.iamEnabled=true)
for s in "${SERVICES[@]}"; do iam+=(--set "$s.enabled=true" --set "$s.secret.serverSecret=x"); done
out=$(helm template t openaws "${iam[@]}")
grep -q "name: openaws-iam$" <<<"$out" || fail "umbrella: OpenIAM not rendered as openaws-iam"
[[ $(grep -c "value: \"http://openaws-iam:9380\"" <<<"$out") == "$(( ${#SERVICES[@]} - 1 ))" ]] || fail "umbrella: every service but iam must enforce OpenIAM"
out=$(helm template t openaws --set global.openaws.token.value=tok --set sqs.enabled=true --set sqs.secret.serverSecret=x)
grep -q "OPENAWS__IAM__URL" <<<"$out" && fail "umbrella: services must not use OpenIAM when it is disabled"
if helm template t openaws --set global.openaws.token.value=x --set global.openaws.iamEnabled=true >/dev/null 2>&1; then fail "umbrella: global.openaws.iamEnabled without iam.enabled must fail"; fi
if helm template t openaws --set iam.enabled=true --set global.openaws.iamEnabled=true --set iam.secret.serverSecret=x >/dev/null 2>&1; then fail "umbrella: OpenIAM without token must fail"; fi

if [[ "${BOOT:-0}" == "1" ]]; then
  root=$(git rev-parse --show-toplevel)
  for s in "${SERVICES[@]}"; do
    echo "▶ boot $s with chart-rendered config"
    tmp=$(mktemp -d)
    helm template t "$s" --set secret.serverSecret=x --set config.environment=local --show-only templates/all.yaml \
      | awk '/^kind: ConfigMap$/{f=1} f&&/^  config.yaml: \|$/{p=1;next} p&&/^---/{exit} p{sub(/^    /,"");print}' >"$tmp/config.yaml"
    (cd "$root" && bazel build "//apps/go/$s/server:$s-server" >/dev/null 2>&1)
    bin=$(cd "$root" && bazel cquery --output=files "//apps/go/$s/server:$s-server" 2>/dev/null | head -1)
    port=$(awk '/^server:/{f=1} f&&/port:/{print $2;exit}' "$tmp/config.yaml")
    # Start the server directly (not in a subshell) so $! is the server PID.
    pushd "$tmp" >/dev/null
    env CONFIG_PATH="$tmp/config.yaml" "${s^^}__SERVERSECRET=x" "$root/$bin" >"$tmp/log" 2>&1 &
    pid=$!
    popd >/dev/null
    ok=0; for _ in $(seq 1 30); do curl -s -o /dev/null "http://127.0.0.1:$port/" && { ok=1; break; }; sleep 0.5; done
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
    [[ $ok == 1 ]] || { cat "$tmp/log"; fail "$s did not start with the chart-rendered config"; }
    rm -rf "$tmp"
  done
fi

echo "✅ helm charts OK"
