#!/usr/bin/env bash
# Lints and renders every openaws Helm chart and checks the expected resources.
# Optional: BOOT=1 also starts each server binary with the config rendered by
# its chart (requires bazel) to prove the chart produces a valid config.yaml.
set -euo pipefail
cd "$(dirname "$0")"

SERVICES=(ssm sqs)
fail() { echo "❌ $*" >&2; exit 1; }
expect_kinds() { # <rendered> <kind>...
  local out=$1; shift
  for k in "$@"; do grep -q "^kind: $k$" <<<"$out" || fail "missing kind $k"; done
}

for c in "${SERVICES[@]}" openaws; do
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

echo "▶ ssm agent DaemonSet"
expect_kinds "$(helm template t ssm --set secret.serverSecret=x --set agent.enabled=true --set agent.activationSecret=a)" DaemonSet

echo "▶ openaws umbrella"
helm lint openaws --set ssm.enabled=true --set ssm.secret.serverSecret=x --set sqs.enabled=true --set sqs.secret.serverSecret=x >/dev/null
out=$(helm template t openaws --set ssm.enabled=true --set ssm.secret.serverSecret=x --set sqs.enabled=true --set sqs.secret.serverSecret=x)
grep -q "name: t-ssm$" <<<"$out" || fail "umbrella: ssm not rendered"
grep -q "name: t-sqs$" <<<"$out" || fail "umbrella: sqs not rendered"
out=$(helm template t openaws --set sqs.enabled=true --set sqs.secret.serverSecret=x)
grep -q "name: t-ssm$" <<<"$out" && fail "umbrella: ssm rendered although disabled"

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
    (cd "$tmp" && env CONFIG_PATH="$tmp/config.yaml" "${s^^}__SERVERSECRET=x" "$root/$bin" >"$tmp/log" 2>&1 & echo $! >"$tmp/pid")
    ok=0; for _ in $(seq 1 30); do curl -s -o /dev/null "http://127.0.0.1:$port/" && { ok=1; break; }; sleep 0.5; done
    kill "$(cat "$tmp/pid")" 2>/dev/null || true
    [[ $ok == 1 ]] || { cat "$tmp/log"; fail "$s did not start with the chart-rendered config"; }
    rm -rf "$tmp"
  done
fi

echo "✅ helm charts OK"
