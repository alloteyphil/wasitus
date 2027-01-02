# Architecture

## 1. Overview

```
            wasitus timeline --from A --to B
                          │
     ┌────────────────────┼────────────────────┐
     ▼                    ▼                    ▼
┌──────────┐        ┌──────────┐        ┌──────────────┐
│ SigNoz   │        │ GitHub   │        │ Changes file │   1. COLLECT
│ alerts,  │        │ PRs,     │        │ (manual      │      one collector per
│ errors,  │        │ deploys, │        │  notes)      │      source, read-only
│ traffic  │        │ releases │        │              │
└────┬─────┘        └────┬─────┘        └──────┬───────┘
     └───────────────────┼─────────────────────┘
                         ▼
               ┌───────────────────┐
               │ 2. NORMALISE      │  everything becomes an Event (UTC)
               └─────────┬─────────┘
                         ▼
               ┌───────────────────┐
               │ 3. FINGERPRINT    │  group errors, classify each group:
               │                   │  code / dependency / account / limit /
               │                   │  expiry / traffic
               └─────────┬─────────┘
                         ▼
               ┌───────────────────┐
               │ 4. CORRELATE      │  score changes that precede symptoms
               └─────────┬─────────┘
                         ▼
               ┌───────────────────┐
               │ 5. VERDICT        │  our side / external / unknown
               │                   │  + confidence + evidence
               └─────────┬─────────┘
                         ▼
               ┌───────────────────┐
               │ 6. REDACT+RENDER  │  table / Markdown / JSON / Slack
               └───────────────────┘
```

Each stage is a pure function of the previous stage's output, except collection.
That keeps stages 2–6 easy to unit-test with no network.

## 2. Event model

Every source is converted into one shape.

```go
type Kind string

const (
    KindChange   Kind = "change"   // something we did: deploy, config, infra
    KindExternal Kind = "external" // something outside us: provider incident, billing notice
    KindSymptom  Kind = "symptom"  // something went wrong: alert, spike, error group
)

type Event struct {
    ID       string            // stable, source-specific (for de-duplication)
    Time     time.Time         // always UTC
    End      *time.Time        // for events with duration (alert fired -> resolved)
    Kind     Kind
    Source   string            // "signoz", "github", "changes-file"
    Service  string            // canonical service name after mapping
    Title    string
    Severity Severity          // info | warning | critical
    Link     string            // deep link back to the source
    Attrs    map[string]string // source-specific detail, used by later stages
}
```

**Service mapping.** Repo names and telemetry service names rarely match
(`org/wallet-api` vs `wallet-service`). The config maps them, and every event is
given its canonical service name during normalisation. Unmapped events keep their
raw name and are flagged in the output.

## 3. Collectors

```go
type Window struct{ From, To time.Time }

type Collector interface {
    Name() string
    // Collect returns events in [w.From - lookback, w.To].
    // Implementations must be read-only and must respect ctx cancellation.
    Collect(ctx context.Context, w Window) ([]event.Event, error)
}
```

- Collectors run concurrently; one failing collector degrades the result (shown as
  a warning) instead of failing the run.
- A **lookback** (default 60 min) before `--from` is always collected, because the
  cause usually comes before the first symptom.

v0.1 collectors:

| Collector | Emits | Notes |
|---|---|---|
| `signoz/alerts` | symptom | alert fired/resolved history |
| `signoz/errors` | symptom (+ samples for fingerprinting) | error spans and error logs, grouped |
| `signoz/traffic` | symptom | request-rate and error-rate buckets for spike detection |
| `github` | change | merged PRs, deployments, releases |
| `changesfile` | change / external | YAML file of manual notes ("02:30 restarted Redis") |

Added since: `prometheus` (alerts, traffic;
[ADR-0012](adr/0012-prometheus-source.md)) and `loki` (error logs: samples for
fingerprinting and one symptom per service;
[ADR-0024](adr/0024-loki-errors.md)). One run reads errors from SigNoz or Loki,
never both, and traffic from Prometheus when it is configured, otherwise SigNoz.
With Loki alone there is no traffic: the evidence says that a surge was not
checked, and a change is blamed only for errors that are new since it
([ADR-0026](adr/0026-older-errors-without-traffic.md)).

**Later backends** (Datadog, …) implement the same
`Collector` interface and declare which of `alerts` / `errors` / `traffic` they
provide. See [ADR-0008](adr/0008-multi-backend-observability.md) and
[PLAN §5b](PLAN.md).

## 4. Fingerprinting

Input: error samples (from spans and logs) with fields such as HTTP status, server
address (who we were calling), whether the span was outbound (client span), and
exception type/message.

Output: error groups, each with a **cause class**, its share of total errors, and
the evidence.

| Class | Typical signals |
|---|---|
| `code` | exceptions raised in our services, 500s on inbound (server) spans |
| `dependency` | outbound (client) spans failing: timeouts, connection refused, 502/503/504 from a third party |
| `account` | `AccessDenied`, `AccountSuspended`, `SubscriptionRequired`, `OptInRequired`, HTTP 402 from a third party |
| `limit` | HTTP 429 from a third party, `ThrottlingException`, quota exceeded |
| `expiry` | TLS/certificate errors, expired token/key errors |
| `traffic` | request rate far above baseline while error types stay unchanged |

Rules are **data, not code**: a built-in rules file ships with the binary, and users
add their own (for their providers' error formats) in their config. That is also how
company-specific knowledge stays out of this public repo.

```yaml
# rules.yaml (shape)
- id: aws-account-suspended
  class: account
  match:
    any:
      - message_contains: "AccountSuspended"
      - message_contains: "OptInRequired"
      - {outbound: true, third_party: true, http_status: 402}
```

Some evidence is weak on its own: a bare 402 or 429, or `ServiceUnavailable`
with no address, may be a provider's error relayed by our services or our own
service's answer. Rules for it set `needs_corroboration: true`, and their samples
keep the class only when a stronger sample in the same window has the same class
(for example the client span where the provider itself answered 402); otherwise
they count as `code` ([ADR-0010](adr/0010-corroborate-relayed-errors.md)).
Plain words our own code also says ("token has expired", "too many requests")
work the same way, unless the failed call went to a third party
([ADR-0022](adr/0022-evidence-that-must-not-mislead.md)).

## 5. Correlation

For each symptom group, every change in the lookback window gets a score in [0, 1]:

```
score = 0.5 * time_proximity      # exp(-Δt / 15min): 5 min before ≈ 0.72, 60 min ≈ 0.02
      + 0.3 * same_service        # 1 if the change touched the failing service
      + 0.2 * change_weight       # prod deploy 1.0, config 0.8, infra 0.8, docs/test 0.1
```

Weights are config, documented, and covered by tests. They are deliberately simple
so a reader can check any result by hand.

These guards keep the wrong change from being blamed:

- Only changes made at or before the incident's earliest symptom are candidates.
  A rollback or hotfix made mid-incident cannot have caused it, even if it came
  just before a later, cascaded symptom in another service.
- A change that never reached production is not a candidate: a deployment to
  staging, one that has not started, or a merge into a branch other than the
  default one. It stays on the timeline, and the evidence counts those made
  within the lookback, at or before the first symptom (ADR-0022).
- A production deployment that failed may or may not have reached production. It
  is never blamed, but every verdict names one made within the lookback, at or
  before the first symptom. For `code` and `AccessDenied` errors, when it scores
  at least 0.6 and at least as high as the best other change, no change is
  blamed (ADR-0022).
- A service counts as failing (and gets its own symptom) only if it has at least
  10% of the window's errors, or an alert fired for it. One stray error must not
  pull in an unrelated change to that service. Resolved and no-data alerts and
  the per-service error summaries never set the incident start (ADR-0016).
- Errors that were already happening through the lookback (the same service
  and message, at least 2 in every 10 minutes, no alert firing) do not set
  the start unless they more than double; they leave the 10% total, and a
  service then needs at least 5 new errors. The start never moves earlier than
  it was without this rule, and a change that is a candidate only because the
  start moved later is blamed at medium at most (ADR-0016).
- An error group starts at its first burst (5 of its errors within 5
  minutes), not at its first error, so isolated errors (a background timeout
  every 10 minutes, a one-off blip, a stray error before the fault) never
  start the incident, however long the window. The start is computed both
  ways and the burst start is used only when it is later, so neither the
  start nor any service's target moves earlier than with first errors
  (ADR-0018).

A traffic spike on a service counts only if its baseline is at least 10 requests
per 5-minute bucket, so a near-idle service going from 0 to 6 requests is not a
"6x surge".

A traffic bucket with no data is no data, not zero requests. SigNoz fills
gaps with zeros, so its collector leaves out each bucket in which no
service had a request or an error; a service quiet while others had spans
keeps its real 0. Prometheus fills no gaps, so its all-zero buckets are
kept. Without the zeros, a freshly started system's empty days fall back to
the 2 hours before the window instead of a baseline of 0. A window with no
traffic data at all gives a warning, not a quiet result (ADR-0019).

## 6. Verdict

The verdict combines two kinds of evidence:

1. **Fingerprint evidence**: what share of errors falls in each cause class.
2. **Change evidence**: the best change candidate's score.

| Situation | Verdict |
|---|---|
| ≥ 60% of errors are `code` and a change scores ≥ 0.6 | `OUR_SIDE / change` |
| ≥ 60% of errors are `dependency` / `account` / `limit` / `expiry` | `EXTERNAL / <class>`, even if a deploy happened |
| ≥ 60% are `account`, mostly `AccessDenied`, and a change scores ≥ 0.6 | `OUR_SIDE / change`, medium: denials usually follow our own permissions change. Without such a change: `EXTERNAL / account`, at most medium |
| no error source (Prometheus only), 5xx rate up ≥ 5 points, a listed certificate or credential expired right now, window reaches now | `EXTERNAL / expiry`, low (ADR-0014; checked before the status-page rule) |
| no error source (Prometheus only), 5xx rate up ≥ 5 points, one provider's probe started failing between 5 minutes before the first rise bucket (the first of two rising buckets in a row) and its end, and was still failing in it (not a probe already failing before, or right after a gap) | `EXTERNAL / dependency`, medium with a healthy comparison probe, a change source configured and no change to any service in the hour before the rise bucket's end, else low (ADR-0015; after expiry, before the status-page rule) |
| no error source (Prometheus only), 5xx rate up ≥ 5 points, provider declared a major incident | `EXTERNAL / dependency`, low (ADR-0013) |
| any verdict, probes of two or more providers that started failing around the first symptom or rise, in the same 5 minutes | probes decide nothing; `EXTERNAL / dependency` from error samples is capped at low ("check our outbound network", ADR-0015) |
| any verdict, a probe failure run from 5 minutes before the first symptom to the window's end | unchanged; the run is listed in the evidence, marked when it matches the failing dependency (ADR-0015) |
| any verdict, a provider incident overlaps the first symptom | unchanged; the incident is listed in the evidence (ADR-0013) |
| traffic far above baseline, no error class rose above its pre-window rate while gaining more than 15 points of the mix, error rate up by at most 2 points, and the services that spiked carry at least half of the window's added requests | `EXTERNAL / traffic` (ADR-0019) |
| no class dominates, or evidence conflicts | `UNKNOWN` + the top candidates |
| `code` or `AccessDenied` errors, and a failed production deployment scores ≥ 0.6 and at least as high as any other change | `UNKNOWN`; if another change scores higher, that one is blamed, at most `medium` (ADR-0022) |
| more errors before the window than the source may read | the part read is used; when traffic spiked or was not compared, at most `medium`, and the evidence says so (ADR-0022) |
| the errors before the window could not be read, traffic surged at a steady error rate, and a change would be blamed | `UNKNOWN`: a surge and a bad change cannot be told apart (ADR-0022) |
| nothing compared the traffic (no source, it failed, or it had no data), and the errors of a kind not logged before the change are fewer than 3 or under 60%, or that is not known | `UNKNOWN` instead of blaming a change (ADR-0026) |
| more errors in the window than the source may read | decided from the part read, at most `medium`, and the evidence says so (ADR-0022) |
| the error source returns only logs, and the `code` errors no longer reach 60% once those that could be a provider's are left out (they name no host and say, for example, `ServiceUnavailable` or "timed out", or name a third party and only a 5xx, or say "Service Unavailable") | `UNKNOWN` instead of blaming a change (ADR-0024) |
| the error source returns only logs, any verdict from error classes | at most `medium`: no client span shows who was called (ADR-0024) |
| the window's error samples could not be read (query failed or timed out) | `UNKNOWN`, low confidence; partial counts are shown, not decided on |

Confidence (`high` / `medium` / `low`) comes from how dominant the class is and how
much data supports it. Every verdict lists the evidence lines that produced it.

A source that fails is never read as "nothing found". If traffic, the
pre-window error mix, or a change source (GitHub, changes file) could not be
read, the verdict still uses what was read, but its evidence names each gap
(for example "a change source could not be read, so recent changes may be
missing" instead of "no changes recorded") and confidence is capped at
`medium`. A source whose credentials are rejected counts as failed, not as
absent: when no traffic backend is usable the verdict says traffic could not
be read, and a Prometheus-only setup still gets an `UNKNOWN` verdict that says
so rather than none.

The thresholds above are starting points; the scenario suite (SCENARIOS.md) is what
tunes them.

## 7. Redaction and output

- Before rendering, free-text fields pass through a redactor (phone numbers, emails,
  card-like numbers, tokens; not names). On by default; `--no-redact` to disable locally.
- Renderers: `table` (default, terminal), `markdown` (post-incident review), `json`
  (for other tools), `slack` (one message of at most 4,000 characters, printed and
  never posted; [ADR-0025](adr/0025-slack-output.md)). Renderers are tested with
  golden files.
- Exit codes: `0` verdict produced, `1` error, `2` bad command line, `3` ran
  but some collectors failed.
- Evidence bundles (`timeline --bundle`, ADR-0017): the error and traffic
  sources are wrapped to record every answer the analysis reads; with the
  events, probe histories, expiry findings, run state and final internal-host
  list they make one JSON file (`internal/bundle`). It is redacted with the
  same redactor before writing, except structural values (IDs, alert
  fingerprints and states, hosts, names) and the user's rules file, and replayed at once through
  `analyzeIncident` to record whether the verdict survived redaction.
  `wasitus replay FILE` decodes a bundle and runs the same `replayBundle`
  path, then renders it; `cmd/wasitus/testdata/bundles` holds bundles that
  `TestBundleFixtures` replays against a `want` verdict each. Public
  postmortem reconstructions for the v0.3 scorecard live under
  `bench/postmortems/` and are scored with `score.sh` (ADR-0020); they are
  not CI gold fixtures.

## 8. Configuration

```yaml
# wasitus.yaml
timezone: Africa/Accra          # display only; storage is UTC
lookback: 60m

sources:
  signoz:
    url: http://localhost:8080
    api_key_env: SIGNOZ_API_KEY # secrets only ever come from env vars
  prometheus:                    # optional; traffic + ALERTS (ADR-0012)
    url: http://localhost:9090
    service_label: job
  status_pages:                  # optional; declared incidents (ADR-0013)
    - provider: githubstatus
      url: https://www.githubstatus.com
      hosts: [api.github.com]
  github:
    token_env: GITHUB_TOKEN     # read-only, fine-grained token
    repos: [alloteyphil/wasitus]
    environments: [production]  # optional; default: all without a non-production name
    branches: [release]         # optional; besides each default branch (ADR-0022)
  changes_file: ./changes.yaml

services:                        # repo -> telemetry service name
  alloteyphil/wasitus: orders-service

rules_file: ./rules.local.yaml   # optional extra fingerprint rules
internal_hosts: [billing-db, .corp.example]  # optional: more of our own hosts
expiry:                          # optional; checked now (ADR-0014)
  certificates: [api.mockpay.example]
  domains: [mockpay.example]     # RDAP via rdap.org
  credentials: [{name: mockpay API key, expires: 2026-12-05}]
probes:                          # optional; blackbox_exporter history (ADR-0015)
  probe_label: instance          # default
  range: 2m                      # default; at least twice the scrape interval
  targets:
    - provider: mockpay
      target: https://api.mockpay.example/v1/ping
      live: true                 # also probe once now (a note only)
```

## 9. Code layout

```
wasitus/
├── cmd/wasitus/          # main: flags, wiring, exit codes
├── internal/
│   ├── config/           # load + validate YAML, resolve env secrets
│   ├── event/            # Event, Kind, Severity, Window
│   ├── collector/        # Collector interface + runner (concurrency, lookback)
│   │   ├── signoz/
│   │   ├── prometheus/
│   │   ├── probe/        # probe history (via prometheus) and live probes
│   │   ├── statuspage/
│   │   ├── expiry/
│   │   ├── github/
│   │   └── changesfile/
│   ├── fingerprint/      # rules engine + built-in rules
│   ├── traffic/          # 5-minute traffic spike and error-mix analysis
│   ├── correlate/        # change scoring
│   ├── verdict/          # verdict engine
│   ├── redact/           # redaction of known patterns
│   ├── bundle/           # evidence bundles (ADR-0017): format, redaction, replay sources
│   ├── render/           # table, markdown, json, slack
│   └── golden/           # golden-file test helper
├── demo/                 # the lab: compose file, services, mockpay, scenarios
├── testdata/             # synthetic scenario fixtures (S1-S8)
└── docs/                 # plan, architecture, scenarios, ADRs
```

`internal/` keeps the API private until it is worth stabilising. Packages depend
"downwards" only: `cmd -> verdict -> correlate/fingerprint/traffic -> event`.
Collectors depend on `event` only, except `probe`, which reads its history
through the `prometheus` client.

## 10. Testing strategy

| Layer | Approach |
|---|---|
| Fingerprint, traffic, correlate, verdict | table-driven unit tests |
| Collectors | httptest fixtures shaped like SigNoz/GitHub API responses |
| Renderers | golden files (`UPDATE_GOLDEN=1 go test ./...` to refresh) |
| End to end | scenario suite: synthetic lab-shaped incident in, expected verdict out (CI) |
| Live | `make lab-smoke` and `make scenario ID=S2` against the running lab |

## 11. Security and privacy

- Read-only tokens only; documented minimum scopes.
- Secrets come only from environment variables, never from files or flags, and are
  never logged or rendered.
- No telemetry or phone-home. Nothing leaves the machine except the read calls to
  the configured sources, and the checks the user listed (expiry checks, live
  probes: one GET with no credentials to each listed URL).
- Redaction on by default (section 7).
