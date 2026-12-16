#!/usr/bin/env bash
# Scores wasitus replay on every postmortem bundle under train/ and heldout/
# against expected.yaml. Writes results/scorecard.md and results/<id>.json.
#
# Labels are sealed before bundles (ADR-0020). Do not edit expected.yaml or a
# bundle to improve a score after seeing this output.
#
# Needs a built wasitus (go build -o wasitus ./cmd/wasitus) or WASITUS=path,
# jq, ruby (to read expected.yaml) and python3 (to total the scorecard).
# Offline: no network, no config, no lab.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$here/../.." && pwd)
out="$here/results"
wasitus=${WASITUS:-$repo/wasitus}
[[ -x "$wasitus" ]] || { echo "build wasitus first: go build -o wasitus ./cmd/wasitus" >&2; exit 1; }
command -v jq >/dev/null || { echo "jq is required" >&2; exit 1; }
command -v ruby >/dev/null || { echo "ruby is required (to read expected.yaml)" >&2; exit 1; }

mkdir -p "$out"
expected=$(ruby -ryaml -rjson -e 'puts JSON.dump(YAML.load_file(ARGV[0]))' "$here/expected.yaml")

# built_from BINARY: commit the binary was built from, or "unknown".
built_from() {
  go version -m "$1" 2>/dev/null | awk '
    $2 ~ /^vcs.revision=/ { rev = substr($2, 14, 7) }
    $2 == "vcs.modified=true" { dirty = "+dirty" }
    END { print (rev == "" ? "unknown" : rev dirty) }'
}

# score ACCEPT_JSON SIDE CAUSE -> correct | abstained | wrong-side | wrong-cause
score() {
  jq -rn --argjson acc "$1" --arg side "$2" --arg cause "$3" '
    if $side == "UNKNOWN" or $side == "" then "abstained"
    elif ($acc | index($side)) or ($acc | index($side + "/" + $cause)) then "correct"
    elif ($acc | map(split("/")[0]) | index($side)) then "wrong-cause"
    else "wrong-side" end'
}

{
  echo "# Public postmortem bench: scorecard"
  echo
  echo "$("$wasitus" version 2>/dev/null | head -1) (built from commit $(built_from "$wasitus")), scored $(date -u +%Y-%m-%dT%H:%MZ)."
  echo "Each case: \`wasitus replay\` on \`train|heldout/<id>/bundle.json\` vs \`expected.yaml\` (ADR-0020)."
  echo
  echo "| id | set | expected | verdict | score |"
  echo "|---|---|---|---|---|"
} >"$out/scorecard.md"

shopt -s nullglob
for bundle in "$here"/train/*/bundle.json "$here"/heldout/*/bundle.json; do
  id=$(basename "$(dirname "$bundle")")
  set_name=$(basename "$(dirname "$(dirname "$bundle")")")
  accept=$(jq -c --arg id "$id" '.cases[] | select(.id == $id) | .accept' <<<"$expected")
  if [[ -z "$accept" || "$accept" == "null" ]]; then
    echo "| $id | $set_name | ? | not in expected.yaml | error |" >>"$out/scorecard.md"
    continue
  fi
  report="$out/$id.json"
  set +e
  "$wasitus" replay --format json "$bundle" >"$report" 2>"$out/$id.stderr" </dev/null
  rc=$?
  set -e
  # 0 = ok; 3 = partial (warnings). Both may still produce a verdict.
  if [[ $rc -ne 0 && $rc -ne 3 ]] || ! jq -e '.verdict.side' "$report" >/dev/null 2>&1; then
    echo "| $id | $set_name | $(jq -r 'join(", ")' <<<"$accept") | wasitus failed (exit $rc; see $id.stderr) | error |" >>"$out/scorecard.md"
    continue
  fi
  side=$(jq -r '.verdict.side // ""' "$report")
  cause=$(jq -r '.verdict.cause // ""' "$report")
  conf=$(jq -r '.verdict.confidence // ""' "$report")
  result=$(score "$accept" "$side" "$cause")
  echo "| $id | $set_name | $(jq -r 'join(", ")' <<<"$accept") | $side${cause:+/$cause}${conf:+ ($conf)} | $result |" >>"$out/scorecard.md"
done

# Summary counts (train and heldout, scored rows).
python3 - "$out/scorecard.md" <<'PY'
import sys
from collections import Counter
path = sys.argv[1]
text = open(path).read()
by_set = {"train": Counter(), "heldout": Counter()}
n_set = {"train": 0, "heldout": 0}
for line in text.splitlines():
    if not line.startswith("|") or line.startswith("|---") or line.startswith("| id"):
        continue
    parts = [p.strip() for p in line.strip("|").split("|")]
    if len(parts) < 5 or parts[1] not in by_set:
        continue
    score = parts[4].split(",")[0].strip()
    if score in ("correct", "abstained", "wrong-cause", "wrong-side", "error"):
        by_set[parts[1]][score] += 1
        n_set[parts[1]] += 1
with open(path, "a") as f:
    f.write("\n")
    for name in ("train", "heldout"):
        c, n = by_set[name], n_set[name]
        if n == 0 and name == "heldout":
            continue
        f.write(f"{name.capitalize()}: {n} scored — {c.get('correct', 0)} correct, {c.get('abstained', 0)} abstained, "
                f"{c.get('wrong-cause', 0)} wrong-cause, {c.get('wrong-side', 0)} wrong-side, {c.get('error', 0)} error.\n")
PY

cat "$out/scorecard.md"
