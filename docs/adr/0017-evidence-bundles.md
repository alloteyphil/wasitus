# ADR-0017: Evidence bundles

Date: 4 Dec 2026 · Status: accepted (4 Dec 2026, #78, after three review
rounds; implementation in progress)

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

Facts about the code that decide the design:

- The verdict's inputs come from two phases. `collector.Run` returns the
  window's events (alerts, changes, status-page incidents, expiries,
  probes). Then `analyzeIncident` queries again through two interfaces:
  `ErrorSource.ErrorSamples` (the window, then the lookback for the
  baseline) and `TrafficSource.TrafficBuckets` (the window, then
  `BaselineDays` of history). Probe histories and expiry findings are read
  from their collectors after `Run`.
- What is *missing* matters as much as what was read (#33). It is not in the
  data: `verdict.Missing` comes from which collectors failed (by name), the
  error source's state comes from `errors.Is` on an auth error, and whether
  analysis runs at all depends on a source being configured and the run not
  timing out (`runTimeline`).
- The set of internal hosts is built from `cfg.Services` values,
  `internal_hosts`, and the services seen in events, samples and traffic
  (`collectInternalHosts`). A service named only in `services:` is internal
  only through the config.
- Thresholds (`traffic.DefaultConfig`, the verdict's constants such as
  `minOngoingLookback` and `windowNowSlack`) are code, not config.
- Redaction (`internal/redact`) removes known personal data and secrets from text
  at render time; fingerprinting runs on the raw messages. It keeps, on
  purpose: IP addresses and ports, IDs that glue digits to letters, URLs
  without credentials, `user@host` logins, trace and span IDs, and person
  names. It does not touch service names, host names, change titles or
  authors.

## Decision

### 1. A bundle records the analysis inputs and the run's state

A bundle holds what the analysis stages read, at the interface boundary,
plus every fact the run used to decide what was missing:

| Part | From |
|---|---|
| Events | `collector.Run` (after its window filter), reduced as in decision 4 |
| Error samples per query window, with warnings and whether the query failed | each `ErrorSamples` call |
| Traffic buckets per (window, step), with warnings and whether the query failed | each `TrafficBuckets` call |
| Probe histories | `probe.Collector.Histories()` |
| Expiry findings | `expiry.Collector.Findings()` |
| Run state | `analysis_ran` (false when no source was configured or the run timed out); `errors_source` and `traffic_source`: `none`, `failed` or `ok`; the collection `Missing` flags (changes, status pages, expiry, probes); whether a change source was configured |
| Internal hosts | the final list `collectInternalHosts` returned, so replay does not need `services:` or `internal_hosts` |
| Rules | the user rules file's content, if any |
| Run facts | window, lookback, `now`, wasitus version and commit, the verdict it produced |

The run state is recorded as facts, not rebuilt from failure text on
replay: redacted text cannot say which collector failed or whether an
error was an auth failure.

Thresholds are not stored. Replay uses the binary's own, which is what
makes a bundle useful as a regression fixture (decision 5).

Replay wraps the recorded answers in the same interfaces (`ErrorSource`,
`TrafficSource`, and small interfaces for probes and expiries) and runs the
same `analyzeIncident` with the recorded run state. A query the bundle does
not hold returns an error, so it reaches the verdict as **missing**, never
as "nothing found" (the rule from #33).

### 2. Written by the run that made the verdict

`wasitus timeline ... --bundle FILE` writes the bundle next to the normal
output, from the same run. A separate `wasitus bundle` command that queried
again could read different data than the verdict the responder saw (late
ingestion, retention, a moving `--to now`), so it would not record *that*
verdict. `timeline` is the only command that makes a verdict.

- Writing the bundle never changes the rendered output.
- With no analysis (`analysis_ran: false`), the bundle is still written, with
  the events and the run state; replay shows the timeline without a verdict,
  as the live run did.
- Exit codes: if the file cannot be written, wasitus says so on stderr after
  the output and exits 1 (`exitError`: the bundle asked for was not
  produced). That wins over 3 (`exitPartial`, some collectors failed); the
  collector failures are still printed.

`wasitus replay FILE [--format table|markdown|json]` renders the timeline
and verdict from a bundle, with no network access and no config file. Its
output is not identical to the live run's: events lack the links and
attributes the bundle dropped (decision 4), and free text is redacted even
where the live run used `--no-redact`. The verdict is what must match.

### 3. Always redacted, and checked at write time

Every free-text field from outside goes through `redact.New()` before it is
written: sample messages, exception types, kept sample attribute values,
event titles, the free-text event attributes (an alert's `rule_name`, a
status-page incident's name), warnings and failure text. `--no-redact` does
not apply to bundles; there is no flag to write raw text.

Redaction removes known patterns only, so people's names and other details in
these fields stay (`internal/redact`): a bundle is not anonymous, and its
header note says so.

The user rules file is not redacted at all: replay needs it exactly as the run
used it, so it is stored as written. The header says so (`rules_file: true`),
and wasitus warns on stderr when it writes such a bundle.

Structural values are stored **as they are**, because the analysis uses
them as keys or enums and redaction can corrupt them:

- Event IDs (the replay check compares by them). A changes-file ID is a
  12-hex-digit hash of time and title and reveals nothing; a GitHub ID names
  the repository (decision 4).
- The structural event attributes the analysis reads: alert `state`,
  `rule_id`, `fingerprint`, `alert_type` and `value`; change `change_type`;
  status-page `relevant`, `hosts`, `provider` and `impact`. SigNoz alert
  fingerprints are decimal uint64s, and about 5% of them pass the Luhn check
  and would become `[card]`; `alertsFiringAt` keys alerts on (source,
  `rule_name`, `fingerprint`), so two series of one rule would merge and the
  incident start (ADR-0016) would move.

The list of structural attributes lives in one place in the code, next to
a test that fails when the analysis reads an event attribute the list
does not name. A redacted `rule_name` can still merge two rules whose names
differ only in a redacted part; the write-time replay below catches that.

Redaction could change a verdict. Fingerprints are built from raw messages,
and a key-name redaction in `Map` (`token_expiry_days: 3` → `[token]`) can
break a rule that matches an attribute exactly. So writing a bundle also
**replays it at once**, from the redacted copy, and compares with the live
verdict: side, cause, confidence, and the blamed change **by event ID** (its
title differs once redacted). The bundle records `replay_matches: true` or
`false` with the replayed verdict; on `false` wasitus warns on stderr.

The bundle is still written on a mismatch: it is still the best record of
the incident, and a mismatch is itself a finding about redaction. The
fixtures test (decision 6) fails on `replay_matches: false` unless the
bundle's `want` file says the mismatch is expected and why.

### 4. Less raw detail than the run saw, and the rest listed

To keep a bundle shareable within what the verdict needs:

- **Sample attributes:** only the keys the rules read are kept
  (`RuleSet.AttrKeys()`, from each rule's `attr_equals`, the one place sample
  attributes are read). The built-in rules read none, so without a user
  rules file a bundle keeps no sample attributes. The HTTP status, server
  address, exception type and outbound flag are sample fields, not
  attributes, and are kept.
- **Events:** `Link` (deep links, PR URLs) is dropped; it is for humans
  following the live output, not for the verdict. Event attributes nothing
  reads (a GitHub change's number or commit SHA, for example) are dropped;
  the rest are stored as decision 3 says.
- **Kept, because the verdict depends on them:** service names, hosts and
  IPs in messages, provider names, probe targets, expiry subjects, change
  titles and IDs (a GitHub change ID names the repository), and traffic
  volumes (business data). Change authors are not a verdict input, so they
  are dropped with the other unread attributes.

The bundle's header lists what it contains of each kind: services, hosts,
IP addresses, repositories, providers, probe targets and expiry
subjects, and says that traffic volumes are included. Whoever shares a
bundle sees what they share. A consistent renaming (pseudonymization,
applied to the internal-host list too so the verdict is unchanged) is left
for later; see Open questions.

### 5. A versioned JSON file

One JSON document with `"bundle_version": 1`. Replay refuses an unknown
major version with a clear message. A bundle written by one wasitus version
and replayed by another may give a different verdict, because thresholds
and rules are the binary's own; that is the point of a regression fixture,
so `replay` prints the recorded verdict next to the replayed one when they
differ.

### 6. Bundles become tests

`cmd/wasitus` gains a test that replays every bundle under
`testdata/bundles/` and checks the verdict against a `want` file next to
it (side, cause, confidence; blamed change ID when there is one), and
fails on `replay_matches: false` unless the `want` file expects it. The lab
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
  The run state that `runTimeline` works out today (`Missing`, source
  states, the analysis gate) becomes one value that both live runs and
  replay pass in.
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
- **Refuse to write on a replay mismatch.** Loses the incident's only record
  over what may be a cosmetic difference. Rejected; the mismatch is recorded
  and the fixtures test enforces it (decision 3).

## Open questions

- **Pseudonymization.** Rename services, hosts and repositories
  consistently in the bundle and its internal-host list, for public fixtures
  from other teams. Wait for a team that needs it.
- **Size limits.** Decide after measuring S1–S8 and the bench windows.
- **Bench use.** `bench/otel-demo/score.sh` could write a bundle per run, so
  later wasitus versions re-score old runs without the lab. Likely, after
  the first implementation.
