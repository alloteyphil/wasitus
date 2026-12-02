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

# run_changes ID FLAG SIDE: writes out/changes.ID.yaml with only this run's
# own flag flips. A window would otherwise also hold the previous run's
# "off" flip (the window's 15-minute lead equals the gap between runs), so
# the with-changes score would measure blame for the previous experiment.
# A run labelled EXTERNAL gets an empty log: from outside, nothing in the
# shop changed, and the flip is only how the bench causes it.
run_changes() {
  ruby -ryaml -e '
    id, flag, side, src, dst = ARGV
    all = YAML.load_file(src) || []
    own = side == "EXTERNAL" ? [] : all.select { |c| c["title"].to_s.start_with?("flagd: set #{flag} to ") }
    File.write(dst, "# Flag flips of run #{id} only, from changes.yaml (score.sh).\n" + (own.empty? ? "[]\n" : own.to_yaml.sub(/\A---\n/, "")))
  ' "$1" "$2" "$3" "$out/changes.yaml" "$out/changes.$1.yaml"
  sed "s#changes_file: out/changes.yaml#changes_file: changes.$1.yaml#" "$here/wasitus.yaml" >"$out/wasitus.with-changes.$1.yaml"
}

score() { # score ACCEPT_JSON SIDE CAUSE -> correct | abstained | wrong-side | wrong-cause
  jq -rn --argjson acc "$1" --arg side "$2" --arg cause "$3" '
    if $side == "UNKNOWN" or $side == "" then "abstained"
    elif ($acc | index($side)) or ($acc | index($side + "/" + $cause)) then "correct"
    elif ($acc | map(split("/")[0]) | index($side)) then "wrong-cause"
    else "wrong-side" end'
}

# blames_flag REPORT FLAG: a verdict that blames a change must blame this
# run's flag flip. The JSON names the change only in its evidence text.
blames_flag() { jq -e --arg f "flagd: set $2 to " '[.verdict.evidence[]? | select(contains($f))] | length > 0' "$1" >/dev/null; }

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
  echo "| run | expected | config | verdict | score |"
  echo "|---|---|---|---|---|"
} >"$out/scorecard.md"

tail -n +2 "$out/runs.tsv" | while IFS=$'\t' read -r id flag on off; do
  accept=$(jq -c --arg id "$id" '.runs[] | select(.id == $id) | .accept' <<<"$expected")
  side_expected=$(jq -r --arg id "$id" '.runs[] | select(.id == $id) | .side' <<<"$expected")
  if [[ -z "$accept" ]]; then
    echo "| $id | ? | - | not in expected.yaml | error |" >>"$out/scorecard.md"
    continue
  fi
  run_changes "$id" "$flag" "$side_expected"
  from=$(shift_time "$on" -15)
  to=$(shift_time "$off" 5)
  for cfg in with-changes no-changes; do
    report="$out/$id.$cfg.json"
    config="$out/wasitus.$cfg.yaml"
    [[ $cfg == with-changes ]] && config="$out/wasitus.with-changes.$id.yaml"
    # </dev/null: the loop's stdin is runs.tsv, which wasitus must not read.
    if ! "$wasitus" timeline --config "$config" --from "$from" --to "$to" \
      --format json >"$report" 2>"$out/$id.$cfg.stderr" </dev/null; then
      echo "| $id | $(jq -r 'join(", ")' <<<"$accept") | $cfg | wasitus failed (see $id.$cfg.stderr) | error |" >>"$out/scorecard.md"
      continue
    fi
    side=$(jq -r '.verdict.side // ""' "$report")
    cause=$(jq -r '.verdict.cause // ""' "$report")
    conf=$(jq -r '.verdict.confidence // ""' "$report")
    result=$(score "$accept" "$side" "$cause")
    if [[ $result == correct && $cause == change ]] && ! blames_flag "$report" "$flag"; then
      result=wrong-change
    fi
    echo "| $id | $(jq -r 'join(", ")' <<<"$accept") | $cfg | $side${cause:+/$cause} ($conf) | $result |" >>"$out/scorecard.md"
  done
done

cat "$out/scorecard.md"
