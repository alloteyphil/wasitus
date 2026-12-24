#!/usr/bin/env bash
# Usage: scripts/macos-passed.sh COMMIT_SHA
#
# Exits 0 only when CI already passed the macOS tests for exactly this commit
# on main. release.yml uses it to skip a second macOS run (ADR-0023).
#
# Only ci.yml runs on main count (a push or the weekly run), never a pull
# request's. While main's macOS job is queued or running, it waits for the
# result: a tag is often pushed seconds after the merge. Everything else exits
# 1 (failed, cancelled, no run, no answer from GitHub, waited too long), and
# the release then runs the macOS tests itself.
#
# Needs gh (logged in). MAX_WAIT and POLL (seconds) are for trying it locally.
set -euo pipefail

sha="${1:?usage: scripts/macos-passed.sh COMMIT_SHA}"
if ! [[ "$sha" =~ ^[0-9a-f]{40}$ ]]; then
  echo "COMMIT_SHA must be a full 40-character commit, got '$sha'"
  exit 1
fi
api="repos/${GITHUB_REPOSITORY:-alloteyphil/wasitus}/actions"
job="test (macos-latest)" # the `test` job of ci.yml, on macOS
max_wait="${MAX_WAIT:-1200}"
poll="${POLL:-30}"

# Prints passed, waiting, none (no run on main), or not-passed. Fails when
# GitHub does not answer.
macos_state() {
  local runs id run_status result state=none
  runs=$(gh api "$api/workflows/ci.yml/runs?branch=main&head_sha=$sha&per_page=100" \
    --jq '.workflow_runs[] | select(.event == "push" or .event == "schedule") | "\(.id) \(.status)"') || return 1
  while read -r id run_status; do
    [[ -n "$id" ]] || continue
    result=$(gh api "$api/runs/$id/jobs?filter=latest&per_page=100" \
      --jq "[.jobs[] | select(.name == \"$job\")][0] | if . == null then \"missing\" elif .status != \"completed\" then \"waiting\" else .conclusion end") || return 1
    if [[ "$result" == success ]]; then
      echo passed
      return
    fi
    if [[ "$result" == waiting || ("$result" == missing && "$run_status" != completed) ]]; then
      state=waiting
    elif [[ "$state" == none ]]; then
      state=not-passed
    fi
  done <<<"$runs"
  echo "$state"
}

deadline=$((SECONDS + max_wait))
misses=0
while true; do
  state=$(macos_state) || state=no-answer
  echo "macOS tests on main for ${sha:0:7}: $state"
  case "$state" in
    passed) exit 0 ;;
    not-passed) exit 1 ;;
    waiting) misses=0 ;;
    none | no-answer)
      # The run may not be listed yet, or GitHub had a hiccup: give up only
      # after four of these in a row.
      misses=$((misses + 1))
      if ((misses >= 4)); then exit 1; fi
      ;;
  esac
  if ((SECONDS + poll > deadline)); then
    echo "Gave up waiting after ${max_wait}s."
    exit 1
  fi
  sleep "$poll"
done
