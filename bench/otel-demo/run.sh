#!/usr/bin/env bash
# OpenTelemetry Demo bench (docs/PLAN.md §5c): runs wasitus against incidents
# that someone else's code causes. See README.md.
#
#   bench/otel-demo/run.sh up       start lab SigNoz + the demo, send its telemetry to SigNoz
#   bench/otel-demo/run.sh flags    wait for a baseline, then turn each flag in expected.yaml on and off
#   bench/otel-demo/run.sh reset    turn every flag off
#   bench/otel-demo/run.sh down     stop the demo (the lab keeps running; make lab-down stops it)
#
# OTEL_DEMO_DIR: a clone of github.com/open-telemetry/opentelemetry-demo at
# tag 3.1.0. Timing (minutes): BASELINE_MIN (default 60), ON_MIN (10), GAP_MIN (15).
# Writes out/changes.yaml (every flag flip, like a flag audit log) and
# out/runs.tsv (id, flag on, flag off); score.sh reads both.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$here/../.." && pwd)
demo=${OTEL_DEMO_DIR:?set OTEL_DEMO_DIR to a clone of opentelemetry-demo at tag 3.1.0}
flags_file="$demo/src/flagd/demo.flagd.json"
out="$here/out"
baseline_min=${BASELINE_MIN:-60}
on_min=${ON_MIN:-10}
gap_min=${GAP_MIN:-15}

# The demo's .env says DEMO_VERSION=latest even at a release tag; pin the
# images to the release expected.yaml was written for.
export DEMO_VERSION=3.1.0
# The demo's frontend proxy moves off 8080, which the lab's SigNoz uses.
export ENVOY_PORT=8070
export OTEL_COLLECTOR_CONFIG_EXTRAS="$here/otelcol-config-extras.yml"
demo_compose=(docker compose --project-directory "$demo" -f "$demo/compose.yaml"
  -f "$demo/compose.extras.yaml" -f "$here/compose.bench.yaml")

now() { date -u +%Y-%m-%dT%H:%M:%SZ; }
# expected.yaml as JSON, for jq (Ruby ships a YAML parser; no yq needed).
expected_json() { ruby -ryaml -rjson -e "puts JSON.dump(YAML.load_file(ARGV[0]))" "$here/expected.yaml"; }

# set_flag NAME VARIANT: flagd watches the file. Written in place (not
# replaced) so the bind mount keeps seeing the same file. A flag or variant
# the file does not define is refused, so a typo cannot add a broken flag.
set_flag() {
  local tmp
  jq -e --arg f "$1" --arg v "$2" '.flags[$f].variants | has($v)' "$flags_file" >/dev/null 2>&1 ||
    { echo "set_flag: $flags_file has no flag $1 with variant $2" >&2; return 1; }
  tmp=$(mktemp)
  jq --arg f "$1" --arg v "$2" '.flags[$f].defaultVariant = $v' "$flags_file" >"$tmp"
  cat "$tmp" >"$flags_file"
  rm -f "$tmp"
}

record_change() { # record_change SERVICE TITLE
  printf -- '- time: "%s"\n  kind: change\n  service: %s\n  title: "%s"\n' "$(now)" "$1" "$2" >>"$out/changes.yaml"
}

case "${1:-}" in
  up)
    git -C "$demo" describe --tags --exact-match 2>/dev/null | grep -qx 3.1.0 ||
      { echo "$demo is not at tag 3.1.0" >&2; exit 1; }
    (cd "$repo" && EXTRA_ALERT_RULES="$here/alerts/otel-demo-error-rate.json" make lab-up)
    # Only SigNoz is needed: the lab's own services would add their traffic
    # and incidents to the same SigNoz.
    docker compose -f "$repo/demo/compose.yaml" stop trafficgen storefront orders-service wallet-service mockpay prometheus
    "${demo_compose[@]}" up -d --force-recreate --remove-orphans --wait --wait-timeout 600
    echo "Demo is up: shop http://localhost:$ENVOY_PORT  SigNoz http://localhost:8080"
    ;;
  flags)
    mkdir -p "$out"
    [[ -f "$out/changes.yaml" ]] || echo "# Feature-flag flips during the bench, written by run.sh." >"$out/changes.yaml"
    [[ -f "$out/runs.tsv" ]] || printf 'id\tflag\ton\toff\n' >"$out/runs.tsv"
    echo "$(now) waiting ${baseline_min}m (baseline, or quiet time owed when resuming)"
    sleep $((baseline_min * 60))
    while IFS=$'\t' read -r id flag variant owner; do
      # Resume: a run already in runs.tsv is done. To resume after a stop,
      # turn every flag off (run.sh reset) and set BASELINE_MIN to the quiet
      # time still owed after the last run.
      if cut -f1 "$out/runs.tsv" | grep -Fxq "$id"; then
        echo "$(now) $id: done already, skipped"
        continue
      fi
      echo "$(now) $id: $flag -> $variant for ${on_min}m"
      set_flag "$flag" "$variant"
      on=$(now)
      record_change "$owner" "flagd: set $flag to $variant"
      # Stopped while the flag is on: turn it off and log that, so flagd and
      # the change log agree. The run gets no runs.tsv row and repeats on
      # resume; score.sh then sees both attempts' flips for it.
      trap 'set_flag "$flag" off; record_change "$owner" "flagd: set $flag to off (bench stopped)"; echo "$(now) $id: stopped, flag off" >&2; exit 130' INT TERM HUP
      # In the background and waited for, so a signal runs the trap at once
      # instead of after the sleep.
      sleep $((on_min * 60)) &
      wait $!
      set_flag "$flag" off
      off=$(now)
      record_change "$owner" "flagd: set $flag to off"
      trap - INT TERM HUP
      printf '%s\t%s\t%s\t%s\n' "$id" "$flag" "$on" "$off" >>"$out/runs.tsv"
      echo "$(now) $id: off; quiet for ${gap_min}m"
      sleep $((gap_min * 60))
    done < <(expected_json | jq -r '.runs[] | [.id, .flag, .variant, .owner] | @tsv')
    echo "$(now) all flags done: bench/otel-demo/score.sh"
    ;;
  reset)
    # Only flags that have an "off" variant; the others are left as they are.
    for f in $(jq -r '.flags | to_entries[] | select(.value.variants | has("off")) | .key' "$flags_file"); do
      set_flag "$f" off
    done
    ;;
  down)
    "${demo_compose[@]}" down
    ;;
  *)
    sed -n '2,14p' "$0" >&2
    exit 2
    ;;
esac
