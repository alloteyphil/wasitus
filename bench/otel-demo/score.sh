#!/usr/bin/env bash
# Scores wasitus on the runs run.sh recorded (out/runs.tsv) against
# expected.yaml, and writes out/scorecard.md plus each run's JSON report.
#
# Each run is analysed the way an on-call engineer would start: from 15
# minutes before the flag went on to 5 minutes after it went off. This rule
# was fixed before any run; do not tune it to the results.
#
# Two configs over the same windows:
#   with-changes  the flag flips are in the change log (out/changes.yaml)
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

# The no-changes config is the same config without the change log.
grep -v '^ *changes_file:' "$here/wasitus.yaml" >"$out/wasitus.no-changes.yaml"
cp "$here/wasitus.yaml" "$out/wasitus.with-changes.yaml"
sed -i '' 's#changes_file: out/changes.yaml#changes_file: changes.yaml#' "$out/wasitus.with-changes.yaml"

shift_time() { date -u -j -v"$2" -f %Y-%m-%dT%H:%M:%SZ "$1" +%Y-%m-%dT%H:%M:%SZ; }

score() { # score ACCEPT_JSON SIDE CAUSE -> correct | abstained | wrong-side | wrong-cause
  jq -rn --argjson acc "$1" --arg side "$2" --arg cause "$3" '
    if $side == "UNKNOWN" or $side == "" then "abstained"
    elif ($acc | index($side)) or ($acc | index($side + "/" + $cause)) then "correct"
    elif ($acc | map(split("/")[0]) | index($side)) then "wrong-cause"
    else "wrong-side" end'
}

{
  echo "# OpenTelemetry Demo bench: scorecard"
  echo
  echo "$("$wasitus" version 2>/dev/null | head -1) (built from commit $(git -C "$repo" rev-parse --short HEAD)), OpenTelemetry Demo 3.1.0, scored $(date -u +%Y-%m-%dT%H:%MZ)."
  echo "Window per run: flag on − 15 min to flag off + 5 min."
  echo
  echo "| run | expected | config | verdict | score |"
  echo "|---|---|---|---|---|"
} >"$out/scorecard.md"

tail -n +2 "$out/runs.tsv" | while IFS=$'\t' read -r id flag on off; do
  accept=$(jq -c --arg id "$id" '.runs[] | select(.id == $id) | .accept' <<<"$expected")
  from=$(shift_time "$on" -15M)
  to=$(shift_time "$off" +5M)
  for cfg in with-changes no-changes; do
    report="$out/$id.$cfg.json"
    if ! "$wasitus" timeline --config "$out/wasitus.$cfg.yaml" --from "$from" --to "$to" \
      --format json >"$report" 2>"$out/$id.$cfg.stderr"; then
      echo "| $id | $(jq -r 'join(", ")' <<<"$accept") | $cfg | wasitus failed (see $id.$cfg.stderr) | error |" >>"$out/scorecard.md"
      continue
    fi
    side=$(jq -r '.verdict.side // ""' "$report")
    cause=$(jq -r '.verdict.cause // ""' "$report")
    conf=$(jq -r '.verdict.confidence // ""' "$report")
    result=$(score "$accept" "$side" "$cause")
    echo "| $id | $(jq -r 'join(", ")' <<<"$accept") | $cfg | $side${cause:+/$cause} ($conf) | $result |" >>"$out/scorecard.md"
  done
done

cat "$out/scorecard.md"
