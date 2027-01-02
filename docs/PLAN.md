# Project plan

Owner: `alloteyphil` (personal project, personal GitHub)
Started: 26 Nov 2026
Target: v0.1 public release by end of January 2027

## 1. Why this project exists

**The problem.** During an incident, engineers open SigNoz, GitHub, the cloud
console and Slack in separate tabs and line up timestamps in their heads to answer
three questions: what broke, when, and *was it us?* Teams often blame the last
deploy by default, even when the cause was outside them: a provider outage, an
unpaid cloud bill, a rate limit, an expired certificate.

**The goal for the tool.** Given a time window, produce a single timeline and an
evidence-backed verdict on which side the cause sits.

**The goal for me.** A portfolio project that shows senior-level engineering:

- a real problem with a clear, narrow scope
- deliberate design, with written decisions (ADRs) and honest limitations
- production habits: tests, CI, releases, security and privacy by default
- a demo anyone can reproduce in about 10 minutes
- a write-up that explains the reasoning, not just the code

## 2. Ground rules

1. **No employer data, systems, credentials or time.** All development and testing
   uses the local demo lab (fake company, fake data). See
   [ADR-0002](adr/0002-own-data-only.md).
2. **Read-only and local.** The tool never writes to the systems it reads and never
   sends data anywhere. See [ADR-0003](adr/0003-read-only-local-first.md).
3. **Rules decide, AI only summarises.** See
   [ADR-0004](adr/0004-deterministic-verdict.md).
4. **Every verdict is tested.** Each staged scenario in [SCENARIOS.md](SCENARIOS.md)
   has a synthetic fixture (shaped like the lab, including cascades) and an
   expected verdict that CI checks.
5. **Scope discipline.** Anything not in the current milestone goes to the backlog.

## 3. Scope

### v0.1 (in scope)
- Command-line tool, single binary (Go)
- Sources: SigNoz (alerts, error traces, error logs, request rate), GitHub (merged
  PRs, deployments, releases), a local "changes file" for manual notes
- Error fingerprinting into causes: code, dependency, account/billing, rate limit,
  expiry, traffic
- Correlation and verdict with confidence and evidence
- Output: terminal table, Markdown report, JSON
- Redaction of known patterns (phone numbers, emails, card numbers) in output, on by
  default
- Demo lab: small multi-service app + fake payment provider + local SigNoz, with
  scripts that stage each scenario

### Not in v0.1 (versioned in §5b / section 7)
Other observability backends (Prometheus, Loki/OTLP, Datadog), status-page feeds,
synthetic dependency probes, certificate-expiry scanning, AWS Health / CloudTrail,
AI summary, Slack output, MCP server, web UI.

## 4. Milestones

Time is in weekends (roughly 8–10 focused hours each). Estimates, not promises.

### M0: Foundations (started 26 Nov)
- [x] Create GitHub repo `alloteyphil/wasitus` (private until there is something
      to show; switch to public by M2), push the skeleton
- [x] CI: formatting, `go mod tidy`, `go vet`, `golangci-lint`, `go test -race`
- [x] `Event` model and `Window` type with unit tests
- [x] Config loading (YAML + secrets from environment variables) with validation
- [x] CLI skeleton: `wasitus version`, `wasitus timeline --from --to --config`
- [x] Changes-file collector (moved up from M2: it is local, needs no network, and
      makes the first slice real instead of fake)
- [x] Conventional commits, CHANGELOG.md, GitHub milestones M0–M5
- [x] CI green on the first pull request
- [x] CI/CD (added 26 Nov, to learn GitHub Actions; see docs/CI_CD.md): tests on
      Linux, macOS and Windows, workflow lint, release dry run on every PR,
      release workflow on `v*` tags (moved up from M5), Dependabot

**Done when:** CI is green and `wasitus timeline` runs end-to-end against the
example changes file.

### M1: The demo lab (weekend 2)
- [x] `demo/` Docker Compose: SigNoz + 3 small Go services (storefront, orders,
      wallet) instrumented with OpenTelemetry; `make lab-up` finishes SigNoz's
      first-run setup, and `make lab-smoke` (also in CI) proves traces arrive
- [x] `mockpay`: a fake external payment provider with switchable failure modes
      (healthy, outage, slow, suspended, rate-limited, expired cert); in Docker,
      wallet-service calls it over HTTPS so the expired cert really bites
- [x] Traffic generator (runs in the lab at 2 checkouts/s; rate changeable)
- [x] `demo/scenarios/run.sh` (`make scenario ID=S1..S8`, `make scenario-reset`)
      to stage and reset each scenario
- [x] Alert rules in SigNoz for error rate and latency (`demo/signoz/alerts/`,
      created by `make lab-up`)

**Done when:** `make lab-up && make scenario ID=S2` produces a visible incident in
the local SigNoz.

### M2: The timeline (weekend 3)
- [x] Spike: confirm which SigNoz API endpoints give alert history and query
      traces/logs (record findings in an ADR): docs/adr/0007-signoz-api.md
- [x] Collectors: SigNoz alerts, GitHub (PRs, deployments, releases)
- [x] Record/replay test harness: API responses saved to `testdata/`, replayed
      through `httptest` servers in CI
- [x] Merge, sort, de-duplicate; terminal table output

**Done when:** running against the lab shows the deploy and the alert in one
timeline, and the collector tests run offline.

### M3: Error fingerprinting (weekends 4–5)
- [x] SigNoz collector for error spans and logs (status, HTTP code, server address,
      exception type and message)
- [x] Rules engine: data-driven rules file (built-in defaults, user-overridable
      via `rules_file`)
- [x] Classify errors into causes, with share-of-errors per cause
- [x] Spike detection: 5-minute buckets compared with a 7-day baseline
- [x] Redaction of known patterns (emails, phone and card numbers, tokens)

**Done when:** each lab scenario's errors land in the expected cause class.

### M4: Correlation and verdict (weekend 6)
- [x] Candidate-cause scoring for changes (time proximity, same service, change type)
- [x] Verdict engine combining change candidates and fingerprint evidence
- [x] `UNKNOWN` when evidence is weak; confidence levels
- [x] Markdown and JSON output; golden-file tests
- [x] Scenario test suite: all scenarios in SCENARIOS.md pass from synthetic fixtures

**Done when:** 8/8 scenarios produce the expected verdict in CI.

### M5: Ship v0.1 (done 27 Nov 2026)
- [x] Tag v0.1.0 (the release pipeline already exists from M0) + Homebrew tap
      ([release](https://github.com/alloteyphil/wasitus/releases/tag/v0.1.0),
      [homebrew-wasitus](https://github.com/alloteyphil/homebrew-wasitus))
- [x] README with demo GIF and 10-minute quickstart against the lab
- [x] Design write-up / blog post: "Was it us? Telling our failures from someone
      else's" ([docs/writeups/was-it-us.md](writeups/was-it-us.md))
- [x] Add the project to the portfolio site (`../portfolio`)
- [x] Share draft: SigNoz/OTel community blurb
      ([docs/devlog/2026-11-27-v0.1-ship.md](devlog/2026-11-27-v0.1-ship.md))
      — posting is manual

**Done when:** a stranger can install it, run the lab, and reproduce a verdict
without asking me anything. Met for v0.1.0.

## 5. Timeline at a glance

| Weekend | Dates (approx.) | Milestone |
|---|---|---|
| 1 | 28–29 Nov | M0 Foundations |
| 2 | 5–6 Dec | M1 Demo lab |
| 3 | 12–13 Dec | M2 Timeline |
| 4–5 | 19 Dec – 10 Jan | M3 Fingerprinting (holiday slack built in) |
| 6 | 17 Jan | M4 Verdict |
| 7 | 24–31 Jan → **done early 27 Nov** | M5 Ship v0.1 |

## 5b. Version vision (after v0.1) — accessibility via more backends

v0.1 proved the thesis for a **narrow niche**: OTel/SigNoz + GitHub, deterministic
"our change vs external" verdicts, honest `UNKNOWN`. Most developers never touch
SigNoz. The lever for reach is **more observability backends** that still feed
the same `Event` → fingerprint → verdict pipeline
([ADR-0008](adr/0008-multi-backend-observability.md)).

Backends ship by **capability** (`alerts` / `errors` / `traffic`), not as
all-or-nothing SigNoz clones. One major backend path per minor version; fixtures
and synthetic scenarios before live demos.

```mermaid
flowchart LR
  subgraph collect [Collectors read-only]
    SigNoz[SigNoz v0.1]
    Prom[Prometheus v0.2]
    Loki[Loki_or_OTLP v0.4]
    DD[Datadog v0.5]
  end
  subgraph core [Unchanged core]
    Ev[Event model]
    Fp[Fingerprint]
    Ver[Verdict]
  end
  SigNoz --> Ev
  Prom --> Ev
  Loki --> Ev
  DD --> Ev
  Ev --> Fp --> Ver
```

| Version | Goal | Observability / evidence | Exit criteria |
|---|---|---|---|
| **v0.1** (shipped) | Prove the thesis | SigNoz (alerts+errors+traffic) + GitHub + changes file | Stranger installs and reproduces a verdict |
| **v0.2** | Reach Prometheus shops + cheap externals | **Prometheus** (traffic + alert history from the `ALERTS` series; [ADR-0012](adr/0012-prometheus-source.md)); status-page JSON; cert/domain/token expiry checks; synthetic dependency probes | Non-SigNoz config documented; ≥1 traffic/alert scenario + ≥2 EXTERNAL scenarios green in CI |
| **v0.3** (scored Dec 2026) | Prove it on incidents we did not stage | No new backend. Score verdicts against incidents whose cause was settled without wasitus (see §5c) | Published scorecard: ≥20 scored incidents from at least two of the §5c sources; wrong-side rate and UNKNOWN rate reported; every wrong-side verdict has a write-up and a regression fixture |
| **v0.4** (done Jan 2027) | Fingerprints without SigNoz | **Grafana Loki** and/or **OTLP/HTTP** error logs/spans (errors capability); Slack Markdown output | S2/S3-style EXTERNAL class from non-SigNoz errors in CI |
| **v0.5** | Commercial / cloud reach | **Datadog** collector (subset OK); AWS Health + CloudTrail | Datadog quickstart; S7-style red herring still passes with cloud noise |
| **v1.0** | Agent- and team-ready | Optional third backend (e.g. New Relic or Elastic) only if demanded; opt-in AI summary (cannot change verdict); MCP server | All prior scenario contracts still pass; summary cites evidence only |

**Why this order.** Prometheus is the widest free footprint for rates and alerts.
Logs/traces (Loki/OTLP) unlock account/limit/expiry classes without SigNoz.
Datadog unlocks companies that will never run a local SigNoz. Status pages and
expiry checks in v0.2 help every backend equally and are small PRs. v0.3
comes before more backends: after v0.2, every verdict rule has only been shown
to work on incidents we staged ourselves, and its thresholds (5 points of error
rise, 10 requests per bucket, the 15-minute status-page allowance) are guesses.
More sources feeding unmeasured rules would add reach, not trust.

Hard rules that survive every version: read-only collectors, own-data lab, no
employer data, verdicts stay deterministic, AI never decides.

## 5c. v0.3: testing verdicts on real incidents

The scenario suite proves the rules do what we designed; it cannot prove the
design is right, because we wrote the incidents and the rules together. v0.3
measures wasitus on incidents whose cause was settled by someone else.

**Result (Dec 2026):** 28 scored incidents from sources 2 and 3 (23 distinct:
five demo faults were scored twice), 0 wrong-side, 3 `UNKNOWN`
([SCORECARD.md](SCORECARD.md), with its limits). Still open: source 1 (shadow
mode on a real team's incidents), and whether high verdicts are right more
often than medium ones.

### Sources, strongest first

1. **Shadow mode on a real team's incidents.** During an open incident, before
   the cause is known, someone runs wasitus read-only against that team's own
   telemetry and records the verdict. It is compared with the cause the team
   settles on in its review. Nobody knows the answer when wasitus runs, so it
   cannot be fitted to it. The team is never the maintainer's employer: no
   employer incidents, telemetry or verdicts, even as counts (rule 1 above,
   ADR-0002). For any other team, this needs the team's explicit
   approval, uses a read-only key, and keeps configuration, verdicts and
   incident details in that team's private records. Only counts may be
   published ("12 incidents: 9 correct side, 2 UNKNOWN, 1 wrong side"), and only
   with that team's permission.
2. **The OpenTelemetry Demo with its fault flags.** A shop of about 15 services
   built by other people, with feature flags that inject real failures
   (payment service failure, cart failure, catalog errors, queue problems, a
   traffic flood). It sends to SigNoz or Prometheus. It removes the "we built
   the lab for the tool" bias. Almost every fault is our-side, so it mainly
   measures false EXTERNAL verdicts.
3. **Public postmortems, reconstructed.** Published incident reports turned
   into fixtures: deploy times, alerts, quoted errors, provider status-page
   incidents, and the published cause as the label. They cover EXTERNAL causes
   that are hard to stage (expired certificates, suspended accounts, rate
   limits). To limit bias, the fixtures are written by someone (or an agent)
   who is not told the published cause. They are frozen before any tuning,
   and a held-out set is never used to tune thresholds.

Replaying public status-page outages through mockpay is the weakest option and
is used only for gaps the three above leave.

### Scorecard (published in `docs/`)

- **Wrong-side rate:** OUR_SIDE when the cause was external, or the reverse.
  This is the error that matters most; the target is close to zero.
- **UNKNOWN rate:** how often wasitus declines to decide. It is acceptable,
  but it measures usefulness.
- **Confidence calibration:** high verdicts must be right more often than
  medium ones, and medium more often than low. If not, the confidence levels
  are changed or removed.
- **Cause accuracy:** among correct-side verdicts, whether the class
  (dependency, account, limit, expiry, traffic, change) was right.
- **Ambiguous cases** are reported as a separate group, not forced into
  right or wrong. Example: a provider rate-limited us after our own retry
  loop flooded it: it failed externally, but our code caused it.

### Rules for changing the verdict after scoring

- A threshold changes only with the scorecard result that motivates it, and
  the change is re-scored on the held-out set.
- Every wrong-side verdict becomes a synthetic regression fixture, written
  without employer data, before the rule that caused it changes.
- Rule changes keep the existing scenario contracts (S1–S8) passing.

### Ideas waiting for scorecard evidence

Noted while setting up the OpenTelemetry Demo bench (`bench/otel-demo/`).
Each one waits for scorecard results that show it is needed, by the rules
above.

- **Restarts as evidence.** A crash loop or a restart of one of our services
  points to our side. wasitus cannot see restarts today. In the demo's
  baseline hour, product-catalog and checkout restarted on their own.
- **Feature-flag changes as a change source.** A flag flip counts only when
  someone writes it in the change log. Reading flagd or OpenFeature change
  history would make "what changed" automatic. Without a change, code errors
  give UNKNOWN by design (ARCHITECTURE §6), so this decides how many of the
  demo's incidents wasitus can explain.
- **More external causes.** In the demo, only the traffic flood comes from
  outside. External causes must come from the reconstructed postmortems.
- **Incident start under constant errors (evidence: bench pass 1).** A change
  made after the incident's first symptom is dropped, so a rollback is never
  blamed. When some errors never stop (a missing service, a noisy client),
  the first symptom is the window's start, and a change that started the
  real incident is dropped too. In pass 1, every run gave the same verdict
  with and without its flag flip. Decided in
  [ADR-0016](adr/0016-incident-start-ongoing-errors.md) (accepted after a
  dry run on pass 1, where it kept 2 of the 6 flips instead of none; start
  only, verdicts not yet re-scored): error
  groups that were already happening through the lookback no longer set
  the start (the error-rate rise is kept for later). Next: invariant tests,
  the code, then a re-score of pass 1. Its evidence
  text was wrong as well: a change dropped this way
  was reported as "no changes recorded in the lookback window" (bench
  payment-failure), though the change log held it. Fixed first, as it
  needed no ADR: the evidence now names the first symptom and the changes
  after it that are not considered as a cause.

## 6. How I'll work (senior habits, visible in the repo)

- **Small PRs, even solo.** One feature per branch, PR description explains why.
  The history becomes part of the portfolio.
- **Decisions written down.** Any choice with trade-offs gets an ADR in `docs/adr/`.
- **Tests first for the logic.** Fingerprinting and verdict rules are table-driven
  tests; renderers use golden files; collectors use httptest fixtures shaped like
  the APIs.
- **Definition of done** for each task: tests, docs updated, CHANGELOG entry, CI
  green.
- **Weekly note** in `docs/devlog/` (5 lines: what shipped, what I learned, what's
  next). This feeds the blog post later.

## 7. Backlog (mapped to versions)

| Item | Target | Why it matters |
|---|---|---|
| Prometheus collector (`alerts` via `ALERTS`, `traffic`; Alertmanager has no history) | v0.2 | Largest OSS footprint beyond SigNoz |
| Status-page feeds (Statuspage-style JSON) | v0.2 | Cheap external evidence for every backend |
| Certificate, domain and token expiry checks | v0.2 | Common EXTERNAL cause; backend-agnostic |
| Synthetic dependency probes | v0.2 | Provider outages with no status page |
| Real-incident scorecard (shadow mode, OpenTelemetry Demo, public postmortems; §5c) | v0.3 | Shows whether verdicts are right outside our own lab |
| Grafana Loki errors collector (done; no OTLP receiver, [ADR-0024](adr/0024-loki-errors.md)) | v0.4 | Fingerprinting without SigNoz |
| Slack output (done; [ADR-0025](adr/0025-slack-output.md)) | v0.4 | Teams live there during incidents |
| Datadog collector | v0.5 | Commercial reach |
| AWS Health + CloudTrail collectors | v0.5 | Cloud outages and config changes |
| New Relic / Elastic (if demand) | v1.0 | Extra backend only when justified |
| AI-written incident summary (opt-in) | v1.0 | Post-incident draft; cites evidence only |
| MCP server mode | v1.0 | Agents call `wasitus` during investigations |

### Next up (decided 2 Dec 2026)

In this order. Each item is its own pull request.

1. **Finish v0.2: the lab's prober, then release v0.2.0.** Probes are merged
   (PR #61) but shown only in tests, not in the live lab. A release should
   not lead with an unproven feature. *Done 4 Dec 2026: the lab's prober
   (PR #75; S2 through Prometheus gives `EXTERNAL / dependency`, medium),
   then v0.2.0.* Item 2 is done too (PRs #69, #72).
2. **Invariant tests for `verdict.Decide`** (below). Two reviews in a row
   (PRs #58 and #61) found rules that blamed a provider wrongly or claimed too
   much confidence, after they were called safe. Scoring on such rules would
   measure the bugs, not the design, so these come before the scorecard is
   taken seriously.
3. **OpenTelemetry Demo bench, second pass.** `score.sh` marks a run as mixed
   when a demo container restarted inside its window; `compose.bench.yaml`
   raises the memory limits that cause the restarts; each flag runs twice,
   in a shuffled order (`bench/otel-demo/README.md`). Done 5 Dec 2026:
   with changes logged 4 correct, 0 wrong, 7 abstained; results in
   `bench/otel-demo/results/pass2/`.
4. **golangci-lint installed locally**, so `make check` runs lint as CI
   does. Done 4 Dec 2026 (v2.15.0, the CI pin).

Early in v0.3: **evidence bundles** (below), the safe way to run shadow mode
and to turn postmortems into fixtures. *Done Dec 2026 (ADR-0017, PRs #78 to
#81).*

Later, after the first scorecard: everything else below.

### Improvement ideas (review of 2 Dec 2026)

Each idea comes from something seen while building v0.2 or setting up the
OpenTelemetry Demo bench. Ideas that change verdicts wait for scorecard
evidence (§5c); the rest can go in any version.

**Trust in the verdict**

- **Invariant tests for `verdict.Decide`.** Two bug hunts (PRs #58 and #61)
  found new verdict rules giving the wrong side or too much confidence, each
  time after the author called them conservative. A property test can check
  the claims directly: adding unrelated noise never turns `UNKNOWN` into a
  confident side; a recorded change never raises an `EXTERNAL` verdict's
  confidence; removing a source never raises confidence. Every new rule then
  has to pass them.
- **"What would decide this".** An `UNKNOWN` verdict could name the missing
  evidence that would settle it: "log the flag flip or deploy", "no comparison
  probe". The data is already in `Missing` and the evidence lines.

**Setup and first run**

- **`wasitus doctor`.** Checks each configured source before an incident:
  the key works, the query returns data, the changes file parses, and probes
  have history. Today a wrong key or empty source shows up only in the
  middle of an incident.
- **Unknown-hosts report.** List the outbound hosts seen as third parties, so
  the team can add its own to `internal_hosts`. In the bench, the demo's
  `agent` sends no telemetry and had to be listed by hand. Even then its
  failed calls counted as a third party's, because wasitus could not read
  the host in Python's errors (fixed in #63); such a report would have shown
  `agent` among the third parties at once.
- **Shorter times.** `--from 16:35` is refused; "today at HH:MM in the config
  time zone" is what people type during an incident.

**Reading the output**

- **Mark lookback events.** Events from the lookback (before `--from`) are
  listed on the same timeline without a marker. In the bench, a 16:22
  startup burst showed in a window that began at 16:35.
- **Restarts and flag changes as evidence.** See §5c.

**Engineering**

- **Install golangci-lint locally.** `make check` skips lint when it is
  missing, so a lint failure first showed in CI (PR #56).
- **macOS CI job cancellations.** Nothing hangs: in the 33 runs to 2 Dec
  the macOS tests passed in 30–50 s every time they ran. Six cancellations
  were runs replaced by a newer push (`cancel-in-progress`). One (PR #62,
  run 46923791796) ran zero steps: GitHub found no macOS runner within
  15 minutes and marked the job abandoned, so `ci ok` failed. PR #63's
  job was abandoned the same way twice that evening, during a GitHub
  Actions incident (githubstatus.com, from 16:26 UTC), and passed on the
  third run. A rerun fixes it, and `scripts/pr-green.sh` already refuses a
  missing check.
  Revisit only if it gets frequent: then run macOS on `main` and release
  tags only, rather than letting `ci ok` ignore abandoned jobs (that would
  hide a Mac-only bug). **Done 3 Dec 2026:** it got frequent (the macOS job
  queued 5–10 minutes on most pull requests and was abandoned again on #68),
  so pull requests now test on Linux and Windows only, and macOS runs on
  `main`, the Monday run and before every release (docs/CI_CD.md, "Why pull
  requests skip macOS").

**Bigger ideas** (each needs an ADR before work starts)

- **Evidence bundles (`wasitus bundle`).** One file, known patterns redacted,
  with everything a verdict used; replaying it gives the same verdict. It can
  be attached to a postmortem, kept by a team in shadow mode (only the score is
  shared), and turned into a regression fixture without sharing the full raw
  data (names and the rules file stay as written). Done in v0.3
  ([ADR-0017](adr/0017-evidence-bundles.md)).
- **Readiness score ("would we even know?").** On a quiet day, wasitus reports
  what it could tell for each dependency if it failed: "payment provider
  outage: EXTERNAL, medium (status page + probe)", "email provider: UNKNOWN,
  no probe, no status page, errors do not name the host". The gaps can be closed
  before an incident.
- **Provider support ticket.** For an `EXTERNAL` verdict, a ready-to-send
  message: times, request IDs, redacted error samples, the error-rate change.
  A template, so the verdict stays deterministic.
- **"What would change my mind".** Each verdict also lists the strongest
  evidence against it and what is missing.
- **Live verdict (`wasitus watch`).** Re-runs every minute and reports only when
  the verdict changes. The scorecard can then measure time to the right
  side, and whether the verdict flips.
- **Who acts, as well as whose fault.** A suspended account is the provider's
  doing but our fix; a rate limit hit because of our own retry loop is the
  reverse.
- **Provider rule packs.** One YAML file per provider (error signatures,
  status page, hosts), including regional providers that global tools
  ignore. Contributors need no Go.
- **A public incident benchmark.** The bench runs and reconstructed
  postmortems, published with a scoring script so other tools can be scored
  too.
- **"Is it just us?" across teams.** Opt-in, anonymous signals from many
  teams' wasitus form a status page for providers that publish none. This
  breaks local-first (ADR-0003) and raises privacy questions, so it is the
  most speculative idea.

## 8. Risks

| Risk | Mitigation |
|---|---|
| Scope creep (it's a tempting problem) | Milestone exit criteria; backlog for everything else |
| SigNoz APIs change or are under-documented | Spike in M2; isolate behind the collector interface |
| Lab is heavy on RAM (SigNoz + services) | Keep lab services tiny; document minimum resources |
| Verdict looks smart on staged data only | Publish the scoring rules openly; include tricky scenarios (S7, S8); v0.3 scores verdicts on incidents we did not stage (§5c) |
| Motivation dips mid-project | M2 already gives a working, demoable timeline |
| Employer IP questions | No employer data/time/systems (ADR-0002); optional conversation later |

## 9. Portfolio outcomes (fill in only when true)

CV bullet draft, to complete after v0.1:

> Designed and built **wasitus**, an open-source incident analysis CLI (Go) that
> combines OpenTelemetry/SigNoz signals with change history to tell
> self-inflicted outages apart from external ones; [N]/[N] staged incident types
> classified correctly; [stars / users / talks].
