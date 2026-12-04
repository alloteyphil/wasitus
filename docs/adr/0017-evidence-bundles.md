# ADR-0017: Evidence bundles

Date: 4 Dec 2026 · Status: proposed

## Context

A verdict today exists only as the output of one run against live sources.
Nobody can check it later: SigNoz retention ends, a GitHub token changes,
and the same command a week later reads different data. v0.3 needs three
things that all depend on keeping what a verdict used (PLAN §5c):

1. **Shadow mode.** A team runs wasitus during real incidents and later
   labels what the cause was. Only the score is shared; when a verdict is
   wrong, the evidence has to be there to find out why, without copying raw
   telemetry out of the team.
2. **Postmortem fixtures.** A wrong verdict from a real incident should
   become a regression test, as the scenarios (S1–S8) are for the lab.
3. **Postmortems.** A responder attaches what wasitus saw to the write-up.

PLAN §7 names this `wasitus bundle`: one redacted file with everything a
verdict used; replaying it gives the same verdict.

Two facts about the code decide most of the design:

- The verdict's inputs come from two phases. `collector.Run` returns the
  window's events (alerts, changes, status-page incidents, expiries,
  probes). Then `analyzeIncident` queries again through two interfaces:
  `ErrorSource.ErrorSamples` (the window, then the lookback for the
  baseline) and `TrafficSource.TrafficBuckets` (the window, then
  `BaselineDays` of history). Probe histories and expiry findings are read
  from their collectors after `Run`.
- Redaction (`internal/redact`) removes personal data and secrets from text
  at render time. Fingerprinting runs on the raw messages. It does not touch
  service names, host names, change titles or authors.

## Decision

### 1. A bundle records the analysis inputs, not the HTTP traffic

A bundle holds what the analysis stages read, at the interface boundary:

| Part | From |
|---|---|
| Events | `collector.Run` (after its window filter) |
| Error samples per query window, with warnings and error | each `ErrorSamples` call |
| Traffic buckets per (window, step), with warnings and error | each `TrafficBuckets` call |
| Probe histories | `probe.Collector.Histories()` |
| Expiry findings | `expiry.Collector.Findings()` |
| Collection failures, by source | `collector.Run` failures (redacted text) |
| Analysis config | lookback, time zone, `internal_hosts`, traffic settings, the user rules file's content, which source kinds are configured |
| Run facts | window, `now`, wasitus version and commit, the verdict it produced |

No URLs, API keys, tokens or other source settings are stored: replay
needs none of them.

Replay wraps the recorded answers in the same interfaces
(`ErrorSource`, `TrafficSource`, and small interfaces for probes and
expiries) and runs the same `analyzeIncident`. A query the bundle does not
hold returns an error, so it reaches the verdict as **missing**, never as
"nothing found" (the rule from #33).

### 2. Written by the run that made the verdict

`wasitus timeline ... --bundle FILE` writes the bundle next to the normal
output, from the same run. A separate `wasitus bundle` command that queried
again could read different data than the verdict the responder saw (late
ingestion, retention, a moving `--to now`), so it would not record *that*
verdict. Writing the bundle never changes the rendered output. If the file
cannot be written, wasitus says so on stderr after the output and exits 1
(`exitError`): the bundle that was asked for was not produced.

`wasitus replay FILE [--format table|markdown|json]` renders the timeline
and verdict from a bundle, with no network access and no config file.

### 3. Always redacted, and checked at write time

Every text field from outside (sample messages, exception types, attribute
values, event titles and attributes, warnings, failure text) goes through
`redact.New()` before it is written. `--no-redact` does not apply to
bundles; there is no flag to write raw text.

Redaction could change a verdict: fingerprints are built from raw messages,
and a redacted number or token can split or merge groups. So writing a
bundle also **replays it at once**, from the redacted copy, and compares the
result with the live verdict (side, cause, confidence, blamed change). The
bundle records `replay_matches: true` or `false` with the replayed verdict;
on `false` wasitus warns on stderr. The bundle is still written: it is
still the best record of the incident, and a mismatch is itself a finding
about redaction (it goes to the scorecard notes, not silently away).

### 4. What redaction does not remove is listed, not hidden

Service names, host names, provider names, change titles and change authors
stay, because the verdict depends on them (`internal_hosts`, same-service
correlation, blamed change). The bundle's header lists every service, host
and author it contains, so whoever shares it sees what they share. A
consistent renaming (pseudonymization, applied to the config's
`internal_hosts` too so the verdict is unchanged) is left for later; see
Open questions.

### 5. A versioned JSON file

One JSON document with `"bundle_version": 1`. Replay refuses an unknown
major version with a clear message. A bundle written by one wasitus version
and replayed by another may give a different verdict; that is the point of
a regression fixture, so `replay` prints the recorded verdict next to the
replayed one when they differ.

### 6. Bundles become tests

`cmd/wasitus` gains a test that replays every bundle under
`testdata/bundles/` and checks the verdict against a `want` file next to
it (side, cause, confidence; blamed change when there is one). The lab
scenarios S1–S8 get a bundle each, recorded from the live lab, so the
first fixtures prove the format before any real incident uses it. Only
bundles made from our own lab or the OpenTelemetry Demo go in this repo
(ADR-0002).

## Consequences

- Shadow mode becomes possible without sharing telemetry: a team keeps its
  bundles, shares the score, and can send one bundle when a verdict is
  wrong.
- The analysis gets a second caller (replay), which forces a clean seam
  between collection and analysis. `analysisSources` holds concrete
  `*probe.Collector` and `*expiry.Collector` today; they become interfaces.
- Collectors' own parsing is not exercised by replay. Their record-and-replay
  `httptest` tests stay the way to test that.
- Bundles can be large: a busy window has thousands of samples, and the
  traffic baseline holds `BaselineDays` of buckets per service. The first
  implementation measures the S1–S8 bundles and records the sizes; gzip or
  sample thinning only if needed, and thinning only if replay still matches.
- Redaction now has to be safe for analysis input, not only for display.
  `replay_matches: false` is the signal when it is not.

## Alternatives considered

- **Record HTTP responses** (as the collectors' tests do). Replays the whole
  pipeline including parsing, but the payloads are backend-specific,
  carry credentials and hostnames in URLs and headers, and cannot be
  redacted without breaking the parser. Rejected for bundles.
- **Store only `verdict.Input`.** Smallest file, but replay would test only
  `Decide`, not fingerprinting, the incident start (ADR-0016) or change
  correlation, where most past bugs were. Rejected.
- **Store raw text, encrypt the file.** Keeps verdicts exact, but a bundle
  is meant to be shared and kept; an encrypted file with raw personal data
  is still a file with raw personal data. Rejected.
- **A separate `wasitus bundle` command.** See decision 2. Rejected.

## Open questions

- **Pseudonymization.** Rename services, hosts and authors consistently in
  the bundle and its config, for public fixtures from other teams. Wait for
  a team that needs it.
- **Size limits.** Decide after measuring S1–S8 and the bench windows.
- **Bench use.** `bench/otel-demo/score.sh` could write a bundle per run, so
  later wasitus versions re-score old runs without the lab. Likely, after
  the first implementation.
