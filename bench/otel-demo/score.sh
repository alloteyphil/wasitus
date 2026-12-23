#!/usr/bin/env bash
# Scores wasitus on the runs run.sh recorded (out/runs.tsv) against
# expected.yaml, and writes out/scorecard.md plus each run's JSON report.
#
# Each run is analysed the way an on-call engineer would start: from 15
# minutes before the flag went on to 5 minutes after it went off. This rule
# was fixed before any run; do not tune it to the results.
#
# Two configs over the same windows:
#   with-changes  the run's own flag flips are in the change log (none for a
#                 run labelled EXTERNAL); changed after pass 1, which used
#                 every flip of the bench (results/pass1)
#   no-changes    nobody logged the flips
#
# Needs SIGNOZ_API_KEY (set -a && source demo/.env && set +a) and a built
# wasitus (go build -o wasitus ./cmd/wasitus), or WASITUS=path.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$here/../.." && pwd)
out="$here/out"
wasitus=${WASITUS:-$repo/wasitus}
: "${SIGNOZ_API_KEY:?load demo/.env first: set -a && source demo/.env && set +a}"
[[ -x "$wasitus" ]] || { echo "build wasitus first: go build -o wasitus ./cmd/wasitus" >&2; exit 1; }
[[ -s "$out/runs.tsv" ]] || { echo "no runs yet: run.sh flags" >&2; exit 1; }

expected=$(ruby -ryaml -rjson -e 'puts JSON.dump(YAML.load_file(ARGV[0]))' "$here/expected.yaml")

# The no-changes config is the same config without the change log. Each
# run's with-changes config reads only that run's own flips (see run_changes).
grep -v '^ *changes_file:' "$here/wasitus.yaml" >"$out/wasitus.no-changes.yaml"

# shift_time TIME MINUTES: TIME (UTC, ISO 8601) moved by MINUTES. Ruby, not
# date(1), so it runs the same on macOS and Linux.
shift_time() { ruby -rtime -e 'puts((Time.iso8601(ARGV[0]) + Integer(ARGV[1]) * 60).utc.iso8601)' "$1" "$2"; }

# run_changes ID FLAG SIDE ON OFF: writes out/changes.ID.yaml with only this
# run's own flag flips: this flag, flipped within a minute of this attempt's
# on and off times (each flag runs more than once, and a stopped attempt
# leaves flips of its own). wasitus's 60-minute lookback would otherwise
# also hold earlier runs' flips (in pass 1 the window even started on the
# previous run's "off" flip), so the with-changes score would measure blame
# for an earlier experiment.
# A run labelled EXTERNAL gets an empty log: from outside, nothing in the
# shop changed, and the flip is only how the bench causes it.
run_changes() {
  ruby -ryaml -rtime -e '
    id, flag, side, on, off, src, dst = ARGV
    from, to = Time.iso8601(on) - 60, Time.iso8601(off) + 60
    all = YAML.load_file(src) || []
    own = side == "EXTERNAL" ? [] : all.select { |c|
      c["title"].to_s.start_with?("flagd: set #{flag} to ") && (from..to).cover?(Time.iso8601(c["time"].to_s))
    }
    File.write(dst, "# Flag flips of run #{id} only, from changes.yaml (score.sh).\n" + (own.empty? ? "[]\n" : own.to_yaml.sub(/\A---\n/, "")))
  ' "$1" "$2" "$3" "$4" "$5" "$out/changes.yaml" "$out/changes.$1.yaml"
  sed "s#changes_file: out/changes.yaml#changes_file: changes.$1.yaml#" "$here/wasitus.yaml" >"$out/wasitus.with-changes.$1.yaml"
}

# ch QUERY: a read-only query to the lab's ClickHouse, as demo/scripts/smoke.sh.
ch() { docker exec signoz-telemetrystore-clickhouse-0-0 clickhouse-client -q "$1"; }

# signal KIND SERVICE ON OFF -> "yes DETAIL", "no DETAIL" or "unchecked
# DETAIL" (nothing to compare with; reported as a failed check): did the
# flag's own symptom show while it was on, compared with the 15 minutes before?
# Fixed before pass 2's first run; do not tune it to the results.
#   errors   SERVICE's error spans: at least 10 while on, at twice the rate before
#   latency  SERVICE's Server p95: at least 20 spans on and before, p95 twice the p95 before
#   traffic  SERVICE's Server spans: at least 100 while on, a rate 1.5 times the rate before
signal() {
  local kind=$1 svc=$2 on=$3 off=$4 lead on_s lead_s sql
  lead=$(shift_time "$on" -15)
  on_s="timestamp >= parseDateTime64BestEffort('$on', 9) AND timestamp < parseDateTime64BestEffort('$off', 9)"
  lead_s="timestamp >= parseDateTime64BestEffort('$lead', 9) AND timestamp < parseDateTime64BestEffort('$on', 9)"
  local base="FROM signoz_traces.distributed_signoz_index_v3 WHERE resource_string_service\$\$name = '$svc'
    AND timestamp >= parseDateTime64BestEffort('$lead', 9) AND timestamp < parseDateTime64BestEffort('$off', 9)"
  local mins="greatest(dateDiff('second', parseDateTimeBestEffort('$on'), parseDateTimeBestEffort('$off')) / 60, 1)"
  case $kind in
    errors) sql="SELECT if(a >= 10 AND a / $mins >= 2 * b / 15, 'yes', 'no'), concat(toString(a), ' errors while on, ', toString(b), ' in the 15 min before')
      FROM (SELECT countIf(has_error AND $on_s) AS a, countIf(has_error AND $lead_s) AS b $base)" ;;
    latency) sql="SELECT if(nb < 20, 'unchecked', if(n >= 20 AND a >= 2 * b, 'yes', 'no')), concat('Server p95 ', toString(round(a / 1e6)), ' ms while on, ', toString(round(b / 1e6)), ' ms before (', toString(nb), ' spans)')
      FROM (SELECT quantileIf(0.95)(duration_nano, $on_s) AS a, quantileIf(0.95)(duration_nano, $lead_s) AS b, countIf($on_s) AS n, countIf($lead_s) AS nb $base AND kind_string = 'Server')" ;;
    traffic) sql="SELECT if(b = 0, 'unchecked', if(a >= 100 AND a / $mins >= 1.5 * b / 15, 'yes', 'no')), concat(toString(round(a / $mins)), ' Server spans/min while on, ', toString(round(b / 15)), ' before')
      FROM (SELECT countIf($on_s) AS a, countIf($lead_s) AS b $base AND kind_string = 'Server')" ;;
    *) echo "unchecked: no signal kind '$kind' in expected.yaml"; return ;;
  esac
  ch "$sql" | tr '\t' ' '
}

# started_in FROM TO: the demo containers run.sh saw start inside the window
# (out/starts.tsv), comma-separated; the lab's own (signoz-*, wasitus-lab-*)
# are left out. Empty when none, or when nothing was recorded.
started_in() {
  [[ -s "$out/starts.tsv" ]] || return 0
  ruby -rtime -e '
    from, to = Time.iso8601(ARGV[0]).to_i, Time.iso8601(ARGV[1]).to_i
    names = File.readlines(ARGV[2]).map { |l| l.chomp.split("\t") }.select { |t, n|
      t.to_i.between?(from, to) && n !~ /\A(signoz-|wasitus-lab-)/ }.map { |_, n| n }.uniq
    puts names.join(", ")
  ' "$1" "$2" "$out/starts.tsv"
}

score() { # score ACCEPT_JSON SIDE CAUSE -> correct | abstained | wrong-side | wrong-cause
  jq -rn --argjson acc "$1" --arg side "$2" --arg cause "$3" '
    if $side == "UNKNOWN" or $side == "" then "abstained"
    elif ($acc | index($side)) or ($acc | index($side + "/" + $cause)) then "correct"
    elif ($acc | map(split("/")[0]) | index($side)) then "wrong-cause"
    else "wrong-side" end'
}

# blames_flag REPORT FLAG: a verdict that blames a change must blame this
# run's flag turning on; its "off" flip ends the fault, it does not cause it.
# The JSON output names the blamed change only in its evidence text, in the
# one line that starts "correlated change: " (verdict formatChangeEvidence).
blames_flag() {
  jq -e --arg f "correlated change: flagd: set $2 to " --arg off "correlated change: flagd: set $2 to off" \
    'any(.verdict.evidence[]?; startswith($f) and (startswith($off) | not))' "$1" >/dev/null
}

# built_from BINARY: the commit the binary was built from (Go build info),
# "+dirty" when the working tree had changes; "unknown" when not recorded.
built_from() {
  go version -m "$1" 2>/dev/null | awk '
    $2 ~ /^vcs.revision=/ { rev = substr($2, 14, 7) }
    $2 == "vcs.modified=true" { dirty = "+dirty" }
    END { print (rev == "" ? "unknown" : rev dirty) }'
}

{
  echo "# OpenTelemetry Demo bench: scorecard"
  echo
  echo "$("$wasitus" version 2>/dev/null | head -1) (built from commit $(built_from "$wasitus")), OpenTelemetry Demo 3.1.0, scored $(date -u +%Y-%m-%dT%H:%MZ)."
  echo "Window per run: flag on − 15 min to flag off + 5 min."
  echo
  echo "Signal: the flag's own symptom (expected.yaml, signal); a run without it is not scored."
  echo "Mixed: a demo container started inside the window (run.sh flags records starts)."
  echo
  echo "| run | expected | config | signal | verdict | score |"
  echo "|---|---|---|---|---|---|"
} >"$out/scorecard.md"

tail -n +2 "$out/runs.tsv" | while IFS=$'\t' read -r id flag on off; do
  base=${id%.r[0-9]*} # ID.rN is the Nth repeat of ID (run.sh plan)
  accept=$(jq -c --arg id "$base" '.runs[] | select(.id == $id) | .accept' <<<"$expected")
  side_expected=$(jq -r --arg id "$base" '.runs[] | select(.id == $id) | .side' <<<"$expected")
  if [[ -z "$accept" ]]; then
    echo "| $id | ? | - | - | not in expected.yaml | error |" >>"$out/scorecard.md"
    continue
  fi
  run_changes "$id" "$flag" "$side_expected" "$on" "$off"
  from=$(shift_time "$on" -15)
  to=$(shift_time "$off" 5)
  # || true: a check that prints nothing makes read fail, and set -e would end
  # the script; the empty result is reported as "check failed" below.
  read -r has_signal signal_detail < <(signal \
    "$(jq -r --arg id "$base" '.runs[] | select(.id == $id) | .signal.kind' <<<"$expected")" \
    "$(jq -r --arg id "$base" '.runs[] | select(.id == $id) | .signal.service' <<<"$expected")" "$on" "$off" </dev/null) || true
  started=$(started_in "$from" "$to" </dev/null)
  sig="$has_signal: $signal_detail"
  if [[ $has_signal != yes ]]; then
    # "no" is a finding; anything else means the check itself failed.
    result="no signal"
    [[ $has_signal == no ]] || { sig="check failed: ${sig}"; result=error; }
    # A restart often explains a missing symptom, so show it here too.
    [[ -n $started ]] && result="$result, mixed ($started started)"
    echo "| $id | $(jq -r 'join(", ")' <<<"$accept") | both | $sig | not run | $result |" >>"$out/scorecard.md"
    continue
  fi
  for cfg in with-changes no-changes; do
    report="$out/$id.$cfg.json"
    config="$out/wasitus.$cfg.yaml"
    [[ $cfg == with-changes ]] && config="$out/wasitus.with-changes.$id.yaml"
    # </dev/null: the loop's stdin is runs.tsv, which wasitus must not read.
    if ! "$wasitus" timeline --config "$config" --from "$from" --to "$to" \
      --format json >"$report" 2>"$out/$id.$cfg.stderr" </dev/null; then
      echo "| $id | $(jq -r 'join(", ")' <<<"$accept") | $cfg | $sig | wasitus failed (see $id.$cfg.stderr) | error |" >>"$out/scorecard.md"
      continue
    fi
    side=$(jq -r '.verdict.side // ""' "$report")
    cause=$(jq -r '.verdict.cause // ""' "$report")
    conf=$(jq -r '.verdict.confidence // ""' "$report")
    result=$(score "$accept" "$side" "$cause")
    if [[ $result == correct && $cause == change ]] && ! blames_flag "$report" "$flag"; then
      result=wrong-change
    fi
    [[ -n $started ]] && result="$result, mixed ($started started)"
    echo "| $id | $(jq -r 'join(", ")' <<<"$accept") | $cfg | $sig | $side${cause:+/$cause} ($conf) | $result |" >>"$out/scorecard.md"
  done
done

cat "$out/scorecard.md"
