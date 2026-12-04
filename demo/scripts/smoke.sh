#!/usr/bin/env bash
# Smoke test for a running lab (start it with `make lab-up`).
#
# Proves the whole path works, not just that containers are "healthy":
# checkouts succeed, a staged provider failure (mockpay suspended) gives the
# customer a 502, and the traces of both reach SigNoz with the evidence
# wasitus needs. A healthy-looking lab once stored nothing at all because
# SigNoz's first-run setup was missing; this test would have caught it.
#
# Needs curl and docker. Reads SigNoz's ClickHouse directly, so it is tied to
# the pinned SigNoz version (see demo/signoz/README.md).
set -euo pipefail

store=${STOREFRONT_URL:-http://localhost:8000}
mockpay=${MOCKPAY_URL:-http://localhost:8090}
body='{"customer_id":"cus_42","amount":2500,"currency":"GHS"}'

# curl prints 000 when it cannot connect; `|| true` keeps set -e from exiting
# before fail() can say so.
checkout() { curl -s -o /dev/null -w '%{http_code}' -X POST "$store/checkout" -d "$body" || true; }
set_mode() { curl -fsS -o /dev/null -X PUT "$mockpay/admin/mode" -d "{\"mode\":\"$1\"}"; }
ch() { docker exec signoz-telemetrystore-clickhouse-0-0 clickhouse-client -q "$1"; }
fail() {
  echo "SMOKE FAIL: $*" >&2
  exit 1
}

# Pause the background customers (trafficgen) so the counts below are this
# test's own requests, not traffic that would pass the checks on its own.
compose=(docker compose -f "$(dirname "$0")/../compose.yaml")
paused_traffic=false
if [[ -n "$("${compose[@]}" ps -q --status running trafficgen 2>/dev/null)" ]]; then
  "${compose[@]}" stop trafficgen >/dev/null 2>&1
  paused_traffic=true
  sleep 2 # let in-flight requests finish before the window starts
fi
restore() {
  set_mode healthy || true
  if [[ "$paused_traffic" == true ]]; then "${compose[@]}" start trafficgen >/dev/null 2>&1 || true; fi
}
trap restore EXIT
start=$(date -u +%s)

# Prometheus (ADR-0012): storefront's 502 counter, read before the test so a
# lab that already holds 502s from earlier runs cannot pass on old data.
prom=${PROMETHEUS_URL:-http://localhost:9090}
prom_value() {
  curl -fsS --data-urlencode "query=$1" "$prom/api/v1/query" |
    sed -n 's/.*"value":\[[^,]*,"\([^"]*\)"\].*/\1/p' | head -n1
}
storefront_502s='sum(http_server_request_duration_seconds_count{job="storefront",http_response_status_code="502"})'
before_502=$(prom_value "$storefront_502s")
before_502=${before_502:-0}

for i in 1 2 3 4 5; do
  code=$(checkout)
  [[ "$code" == 201 ]] || fail "healthy checkout $i returned $code, want 201 (000 means storefront is unreachable)"
done

set_mode suspended
for i in 1 2 3; do
  code=$(checkout)
  [[ "$code" == 502 ]] || fail "checkout $i with mockpay suspended returned $code, want 502"
done
set_mode healthy

echo "Checkouts behave. Waiting for their traces in SigNoz..."
services=0 healthy=0 suspended=0
for _ in $(seq 1 30); do
  services=$(ch "SELECT uniqExact(serviceName) FROM signoz_traces.distributed_signoz_index_v3
                 WHERE timestamp >= toDateTime($start)")
  # The 5 healthy checkouts, as stored: storefront's server span with a 201.
  healthy=$(ch "SELECT count() FROM signoz_traces.distributed_signoz_index_v3
                WHERE timestamp >= toDateTime($start) AND serviceName = 'storefront'
                  AND kind_string = 'Server' AND response_status_code = '201'")
  # The 3 failures, with the evidence wasitus needs.
  suspended=$(ch "SELECT count() FROM signoz_traces.distributed_signoz_index_v3
                  WHERE timestamp >= toDateTime($start) AND serviceName = 'wallet-service'
                    AND attributes_string['payment.provider.error_code'] = 'AccountSuspended'")
  if [[ "$services" -ge 3 && "$healthy" -ge 5 && "$suspended" -ge 3 ]]; then
    echo "SigNoz OK: spans from $services services; $healthy healthy checkouts stored;" \
      "$suspended wallet-service spans carry AccountSuspended"
    break
  fi
  sleep 3
done
if [[ "$services" -lt 3 || "$healthy" -lt 5 || "$suspended" -lt 3 ]]; then
  fail "after 90s SigNoz has spans from $services services, $healthy healthy checkouts and" \
    "$suspended AccountSuspended spans (want at least 3, 5 and 3)"
fi

# The services push metrics every 15s, so allow a few intervals.
echo "Waiting for the failed checkouts in Prometheus..."
new_502=0
for _ in $(seq 1 20); do
  now_502=$(prom_value "$storefront_502s")
  new_502=$(awk -v a="${now_502:-0}" -v b="$before_502" 'BEGIN { printf "%d", a - b }')
  [[ "$new_502" -ge 3 ]] && break
  sleep 3
done
[[ "$new_502" -ge 3 ]] || fail "after 60s Prometheus counts $new_502 new storefront 502s, want at least 3"
rules=$(curl -fsS "$prom/api/v1/rules" | grep -o '"health":"ok"' | wc -l | tr -d ' ')
[[ "$rules" -ge 2 ]] || fail "Prometheus has $rules healthy alert rules, want 2 (see demo/prometheus/rules.yml)"
echo "Prometheus OK: $new_502 new storefront 502s counted; $rules alert rules healthy"

# Dependency probes (ADR-0015): blackbox_exporter scrapes every 15s. Both
# probes answer in this test (suspended does not take mockpay's ping down),
# so both must be stored as successes under the URL wasitus's config names.
probe_ok() { prom_value "probe_success{job=\"blackbox\",instance=\"$1\"}"; }
for _ in $(seq 1 20); do
  mockpay_probe=$(probe_ok "http://mockpay:8090/v1/ping")
  control_probe=$(probe_ok "http://prometheus:9090/-/healthy")
  [[ "$mockpay_probe" == 1 && "$control_probe" == 1 ]] && break
  sleep 3
done
[[ "$mockpay_probe" == 1 && "$control_probe" == 1 ]] ||
  fail "after 60s probe_success is mockpay=${mockpay_probe:-none} lab-control=${control_probe:-none}, want 1 and 1 (see demo/prometheus/prometheus.yml)"
echo "Probes OK: mockpay and lab-control probes succeed"
echo "SMOKE OK"
