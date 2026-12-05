#!/usr/bin/env bash
# OpenTelemetry Demo bench (docs/PLAN.md §5c): runs wasitus against incidents
# that someone else's code causes. See README.md.
#
#   bench/otel-demo/run.sh up       start lab SigNoz + the demo, send its telemetry to SigNoz
#   bench/otel-demo/run.sh flags    wait for a baseline, then turn each flag in expected.yaml on and off,
#                                   REPEATS times each (default 2) in an order shuffled with SEED
#   bench/otel-demo/run.sh reset    turn every flag off
#   bench/otel-demo/run.sh down     stop the demo (the lab keeps running; make lab-down stops it)
#
# OTEL_DEMO_DIR: a clone of github.com/open-telemetry/opentelemetry-demo at
# tag 3.1.0. Timing (minutes): BASELINE_MIN (default 60), ON_MIN (10), GAP_MIN (20).
# GAP_MIN is longer than score.sh's 15-minute lead, so a run's window starts
# 5 minutes after the previous run's "off" flip, not on it (pass 1 used 15).
# Writes out/plan.tsv (the shuffled order and its seed), out/changes.yaml
# (every flag flip, like a flag audit log), out/runs.tsv (id, flag, on, off)
# and out/starts.tsv (container starts); score.sh reads them.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$here/../.." && pwd)
demo=${OTEL_DEMO_DIR:?set OTEL_DEMO_DIR to a clone of opentelemetry-demo at tag 3.1.0}
flags_file="$demo/src/flagd/demo.flagd.json"
out="$here/out"
baseline_min=${BASELINE_MIN:-60}
on_min=${ON_MIN:-10}
gap_min=${GAP_MIN:-20}

# The demo's .env says DEMO_VERSION=latest even at a release tag; pin the
# images to the release expected.yaml was written for.
export DEMO_VERSION=3.1.0
# The demo's frontend proxy moves off 8080, which the lab's SigNoz uses.
export ENVOY_PORT=8070
export OTEL_COLLECTOR_CONFIG_EXTRAS="$here/otelcol-config-extras.yml"
export BENCH_LOCUSTFILE="$here/locustfile_bench.py"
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
  # A flag with a targeting rule ignores defaultVariant for the requests the
  # rule matches. productCatalogFailure ships as {"if": [product_id ==
  # OLJCESPC7Z, "off", "off"]}, so in pass 1 setting only defaultVariant left
  # it off. For an "if" rule, the matched branch takes the variant too.
  jq --arg f "$1" --arg v "$2" '.flags[$f].defaultVariant = $v
    | if (.flags[$f].targeting.if | type) == "array" and (.flags[$f].targeting.if | length) == 3
      then .flags[$f].targeting.if[1] = $v else . end' "$flags_file" >"$tmp" ||
    { rm -f "$tmp"; return 1; }
  cat "$tmp" >"$flags_file" || { rm -f "$tmp"; return 1; }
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
    # The plan: every run in expected.yaml REPEATS times (default 2), in an
    # order shuffled with SEED, so one noisy window does not decide a score.
    # Written once and kept, so a resumed bench follows the same order. A run
    # is named ID.rN (its Nth repeat).
    if [[ ! -s "$out/plan.tsv" ]]; then
      seed=${SEED:-$RANDOM}
      expected_json | ruby -rjson -e '
        reps, seed = Integer(ARGV[0]), Integer(ARGV[1])
        runs = JSON.parse($stdin.read)["runs"]
        # In rounds (every run once, then every run again), each round
        # shuffled, and a round never starts with the run the last one ended
        # with, so a flag never follows itself: its recovery tail would sit
        # in its own next window.
        rng, plan = Random.new(seed), []
        (1..reps).each do |n|
          round = runs.shuffle(random: rng)
          round.rotate!(1) if runs.size > 1 && plan.any? && round.first["id"] == plan.last[0]["id"]
          plan.concat(round.map { |r| [r, n] })
        end
        puts "# seed #{seed}, #{reps} repeats"
        plan.each { |r, n| puts ["#{r["id"]}.r#{n}", r["flag"], r["variant"], r["owner"]].join("\t") }
      ' "${REPEATS:-2}" "$seed" >"$out/plan.tsv"
      echo "$(now) plan written: $(($(wc -l <"$out/plan.tsv") - 1)) runs, seed $seed"
    fi
    # Every container start while the bench runs, as Docker reports it
    # (Docker itself keeps only each container's last start). score.sh marks
    # a run "mixed" when a demo container started inside its window. Starts
    # while run.sh flags is not running are not recorded.
    docker events --filter type=container --filter event=start \
      --format '{{.Time}}{{"\t"}}{{.Actor.Attributes.name}}' >>"$out/starts.tsv" &
    events_pid=$!
    trap 'kill "$events_pid" 2>/dev/null || true' EXIT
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
      # Stopped while the flag is on: turn it off and log that, so flagd and
      # the change log agree. The run gets no runs.tsv row and repeats on
      # resume; score.sh reads only the flips inside the scored attempt.
      # Installed before the flag turns on, and EXIT too, so a signal or a
      # set -e failure between here and "off" cannot leave the flag on.
      stop_run() {
        trap - INT TERM HUP EXIT
        set_flag "$flag" off || true
        record_change "$owner" "flagd: set $flag to off (bench stopped)" || true
        echo "$(now) $id: stopped, flag off" >&2
        kill "$events_pid" 2>/dev/null || true
      }
      trap 'stop_run; exit 130' INT TERM HUP
      trap 'stop_run' EXIT
      set_flag "$flag" "$variant"
      on=$(now)
      record_change "$owner" "flagd: set $flag to $variant"
      # In the background and waited for, so a signal runs the trap at once
      # instead of after the sleep.
      sleep $((on_min * 60)) &
      wait $!
      set_flag "$flag" off
      off=$(now)
      record_change "$owner" "flagd: set $flag to off"
      trap - INT TERM HUP
      trap 'kill "$events_pid" 2>/dev/null || true' EXIT
      printf '%s\t%s\t%s\t%s\n' "$id" "$flag" "$on" "$off" >>"$out/runs.tsv"
      echo "$(now) $id: off; quiet for ${gap_min}m"
      sleep $((gap_min * 60))
    done < <(grep -v '^#' "$out/plan.tsv")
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
