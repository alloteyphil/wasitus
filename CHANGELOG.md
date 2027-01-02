# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses
[Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.4.0] - 2027-01-02

Verdicts without SigNoz: wasitus can read error logs from Grafana Loki. It also
prints a report as one Slack message.

### Added
- Grafana Loki 3 as a source of errors, `sources.loki`
  ([ADR-0024](docs/adr/0024-loki-errors.md)). It gives account, rate-limit,
  expiry, dependency and code verdicts from logs. It is read-only, needs no
  SigNoz, and cannot be configured together with it. Add Prometheus too if you
  can: Loki has no request counts. Tested with Loki 3.7.11 on one machine, not
  with Grafana Cloud or a very large Loki.
- `sources.loki.peer_field` names the log field that holds the host or provider
  a failed call went to. Without it, or the host in the message, a provider's
  outage is often `UNKNOWN`.
- `--format slack` for `timeline` and `replay`: the verdict, its reasons, the
  timeline and the main error groups as one message of at most 4,000
  characters. wasitus prints it and never posts it
  ([ADR-0025](docs/adr/0025-slack-output.md)). Not yet tried in a real Slack
  workspace.

### Changed
- When nothing compared the traffic (no traffic source, it failed, or it had no
  data), a change is blamed only for errors that are new since it. Otherwise the
  verdict is `UNKNOWN`, because a traffic surge makes older errors grow too
  ([ADR-0026](docs/adr/0026-older-errors-without-traffic.md)). This can also
  change a verdict with SigNoz, when its traffic cannot be read or is empty.
- The evidence says so when no traffic source is configured and a surge was
  therefore not checked.
- Verdicts from logs alone claim less: at most medium confidence, and no change
  is blamed when too many of the errors could be a provider's (ADR-0024).

### Known limits
- Without request counts, a traffic surge that causes a new kind of error just
  after a harmless deploy is still blamed on the deploy, at medium.
- With Loki, a provider's outage that is logged only as a status (`HTTP 503`,
  `502 Bad Gateway`) counts as our own error when neither the message nor
  `peer_field` names the host, or when the status is in a form wasitus does not
  read. A deploy just before it can be blamed, at medium. With the host named,
  the verdict is `UNKNOWN` (ADR-0024).
- From logs alone, some failures of our own are `UNKNOWN` too, such as a service
  that logs only "Service Unavailable" after a bad deploy (ADR-0024).
- v0.3.1 and older cannot read an evidence bundle recorded from Loki.

## [0.3.1] - 2026-12-23

Corrections from a review of the whole codebase: some verdicts could blame the
wrong change, and some evidence was lost or shown wrongly. A few verdicts
differ from v0.3.0; the entries below say why.

### Changed
- GitHub deployments count from the start of their rollout (the first
  `in_progress` status) instead of from when they were created, so one that
  waited for an approval is no longer missed or scored as old. One created up to
  24 hours before the lookback is found if it started inside it
  ([ADR-0022](docs/adr/0022-evidence-that-must-not-mislead.md)).
- When the errors before the window cannot be read and traffic surged at a
  steady error rate, a verdict that would blame a change is `UNKNOWN`: a surge
  and a bad change cannot be told apart then (ADR-0022). The part read before
  the failure no longer confirms a surge either, so some `EXTERNAL / traffic`
  verdicts become `UNKNOWN` or name the failing provider or account instead.
- "payment required" in an error counts as a provider's account failure only
  when the failed call went to a third party, or next to stronger evidence of
  one. Our own services send that text with a 402 too
  ([ADR-0010](docs/adr/0010-corroborate-relayed-errors.md)).

### Fixed
- A GitHub deployment still waiting for an approval could be blamed, although it
  never went out.
- With `--to` in the future, an alert that was still firing was shown as
  resolved, and a provider's probe that was still failing as recovered.
- When `--timeout` passed between collection and analysis, the run ended with no
  verdict, no warning and exit code `0`. It now says so and exits `3`, and so
  does a replay of its bundle.
- Alerts and errors already read from SigNoz were lost when a later request for
  the same data failed.
- SigNoz logs with no severity number were read only when their severity text
  was `ERROR`. The upper-case, lower-case and capitalised forms of error, fatal
  and critical now count.
- A certificate host with a space around it, or an IPv6 address in brackets
  without a port, passed the config check but could never be checked.
- A build from `go install ...@version` reported `0.0.0-dev`, in
  `wasitus version` and in the bundles it wrote. It now reports the version
  that was installed.

## [0.3.0] - 2026-12-23

A published scorecard (OpenTelemetry Demo faults and reconstructed public
postmortems), evidence bundles that replay offline, and stricter rules about
which evidence may decide a verdict.

### Added
- Evidence bundles ([ADR-0017](docs/adr/0017-evidence-bundles.md)):
  `wasitus timeline --bundle FILE` also writes what the analysis read and the
  verdict it gave to one JSON file, so the verdict can be checked later without
  the original sources. Email addresses, phone and card numbers, tokens and other
  secrets with a known shape are redacted, also with `--no-redact`, but a bundle
  is not anonymous: people's names in titles and error messages, the names of
  services, hosts, credentials and the like, and traffic volumes stay, and your
  `rules_file` is stored as written with nothing redacted (wasitus warns on
  stderr when a bundle contains it). Read a bundle before you share it.
- `wasitus replay FILE` renders the timeline and verdict from a bundle,
  offline and with no config file. It says so when this build's verdict differs
  from the recorded one, and exits `3` when the original run had collection
  failures.
- Public postmortem scorecard bench (`bench/postmortems/`): evidence bundles
  built by hand and modelled on the causes of 20 public postmortems (invented
  data, not their real telemetry), with sealed labels, scored offline with
  `wasitus replay` ([ADR-0020](docs/adr/0020-postmortem-fixtures.md)).
  Three of the cases are ambiguous
  ([ADR-0021](docs/adr/0021-ambiguous-postmortem-cases.md)). The
  [v0.3 scorecard](docs/SCORECARD.md) combines them with the OpenTelemetry
  Demo bench.
- `sources.github.environments` and `sources.github.branches`, both optional:
  the deployment environments that are production, and the branches whose
  merges reach it besides the default one. Set them if you release from
  another branch or your environments have unusual names
  ([ADR-0022](docs/adr/0022-evidence-that-must-not-mislead.md)).

### Changed
- GitHub changes known not to have reached production are no longer blamed
  ([ADR-0022](docs/adr/0022-evidence-that-must-not-mislead.md)).
  Deployments that are queued or in an environment such as staging, and
  merges into other branches, stay on the timeline but are not candidates.
  A failed production deployment may have gone live before it failed, so it is
  named in the evidence but never blamed. For `code` and `AccessDenied` errors,
  if it scores at least 0.6 and no other change scores higher, the verdict is
  `UNKNOWN`; if another change does, that one is blamed, at most at medium. A
  provider's failure is still `EXTERNAL`.
- Our own errors are less often taken for a provider's. Plain words such as
  "token has expired" and "too many requests" need a third party or
  corroboration. A provider's error code in the exception type now counts, but
  names our own code may share (`ExpiredTokenException`,
  `AccessDeniedException`) only bare or in an AWS SDK's package.
- A host whose first label is one of our services counts as ours only if the
  name is private, such as `wallet-service.payments` or `*.svc.cluster.local`.
  If your services have a public domain (`wallet-service.example.com`), add it
  to `internal_hosts`.
- With more errors than wasitus may read, confidence is at most medium and the
  evidence says so. The part read now covers the whole window.
- A repository under `services` that `sources.github.repos` does not list gives
  a warning, and repository names there ignore letter case. A config that lists
  one repository twice, in different letter case and with different services,
  is now rejected: keep one of the two.
- Go toolchain 1.27.5 (stdlib fixes for GO-2026-7052, GO-2026-7051,
  GO-2026-7049, GO-2026-7038 reported by `govulncheck`). Demo lab:
  `golang.org/x/net` v0.64.0 (GO-2026-7051); `demo/Dockerfile` build
  image matches (`golang:1.27.5-alpine`).
- Traffic surges are found on systems with short history, and a lone
  downstream spike is no longer taken for one
  ([ADR-0019](docs/adr/0019-traffic-baseline-and-surge-share.md)). SigNoz
  traffic buckets in which no service had any data are left out instead of
  read as zero requests, so a fresh system falls back to its recent
  baseline; an error class blocks a surge only if it rose above its
  pre-window rate; and the services that spiked must carry at least half of
  the window's added requests. A window with no traffic data now warns.
- An error group sets the incident start at its first burst (5 errors within
  5 minutes), not at its first error
  ([ADR-0018](docs/adr/0018-group-burst-start.md)). In bench pass 2 a
  background timeout every 10 minutes started incidents before their flag
  flip, so the flip was dropped. A change that is a candidate only because
  of this is capped at medium, and the evidence says how many groups had no
  burst before the start used.

### Fixed
- The changes file dropped a change as a duplicate when the same one was listed
  for two services.
- A service with no full traffic baseline had all its requests counted as
  added, which could hide a surge on another service.
- A SigNoz page over the size limit made the read fail; it is now split.
- One slow request to SigNoz, Prometheus or GitHub was treated as the end of the
  run.
- GitHub deployments already read were lost when a later request failed.
- Punctuation after a URL in an error message was read as part of the host.
- Security: table and Markdown output could print some control characters from
  sources: characters that change text direction, which can make an error message
  read differently than it is, and escape sequences in the rule ID of a SigNoz
  alert with no name. Table and Markdown output, and the warnings, failures and
  notes on stderr, now show them as visible escapes such as `\x1b`. JSON output
  keeps the text as it was.
- Security: a card number right after a phone number could be only partly
  redacted: `+14155550100 4111 1111 1111 1111` left twelve card digits visible.
- Security: a phone number with a bracketed area code was not redacted when a
  date or another number came right after it, as in `(024) 123 4567 2026-12-22`.
- When the credentials of every traffic source were rejected, the verdict did
  not say that traffic was unread, and with only Prometheus configured there was
  no verdict at all. Now it is `UNKNOWN` and says why.

## [0.2.0] - 2026-12-04

Prometheus as a source, status pages, expiry checks and dependency probes:
wasitus can now reach an `EXTERNAL` verdict without SigNoz.

### Added
- `probes`: synthetic dependency probes. Probe history (`probe_success` from
  `blackbox_exporter`, read through `sources.prometheus`) puts provider
  failure runs on the timeline and in every verdict's evidence. With no error
  source, errors rising as one provider's probe started failing give
  `EXTERNAL / dependency`, medium with a healthy comparison probe, a change
  source configured and no change to any service in the hour before the
  rise, else low. The rise must last two buckets, and the probe must still
  be failing when it comes; probes of several
  providers that started failing together
  decide nothing and cap a dependency verdict at low. Optional live probes
  (`live: true`) add a note about now
  ([ADR-0015](docs/adr/0015-dependency-probes.md)).
- `expiry` checks for listed certificates (TLS handshake, not verified),
  domains (RDAP via rdap.org) and credential end dates. Findings in the
  window, or still expired now, are listed in the evidence; with no error
  source, errors up and something expired now in a window that reaches now,
  the verdict is `EXTERNAL / expiry` at low confidence
  ([ADR-0014](docs/adr/0014-expiry-checks.md)). The demo lab checks mockpay's
  HTTPS certificate (port 8443, now published on localhost).
- Demo lab: Prometheus v3.16.0 receives the services' HTTP metrics over OTLP
  and runs the lab's two alert rules, with `demo/wasitus.lab-prometheus.yaml`
  to try wasitus without SigNoz; `make lab-smoke` checks it too.
- Demo lab: mockpay serves a Statuspage-format status page that declares
  `outage`, `slow` and `badcert` incidents (never a suspended account or a
  rate limit); both lab configs read it. Through Prometheus only, a staged
  outage (S2) now gives `EXTERNAL / dependency` at low confidence from the
  status page alone (medium with the lab's probes, below).
- `sources.status_pages`: providers' Atlassian Statuspage incidents appear on
  the timeline and in the verdict's evidence (marked when they match the
  failing dependency). They never overrule the errors; only with no error
  source can a major incident give `EXTERNAL / dependency`, at low
  confidence ([ADR-0013](docs/adr/0013-status-pages.md)).
- Error groups record the hosts their failed calls went to (`peers` in JSON).
- `sources.prometheus`: read traffic and alert history from any server with
  the Prometheus HTTP API (Prometheus, Thanos, Mimir, Grafana Cloud,
  VictoriaMetrics). Alerts come from the `ALERTS` series; traffic from two
  PromQL queries (defaults for OpenTelemetry HTTP metrics). Bearer or basic
  auth from environment variables
  ([ADR-0012](docs/adr/0012-prometheus-source.md)).
- With no error source configured (Prometheus only), the verdict can still
  call a traffic surge, at most medium confidence, and otherwise says
  `UNKNOWN` because the errors cannot be classified, instead of claiming the
  error samples "could not be read".
- Demo lab: a `blackbox_exporter` (v0.29.1) probes mockpay's new
  `GET /v1/ping` and a healthy comparison, and
  `demo/wasitus.lab-prometheus.yaml` lists both probes. Staged provider
  outage (S2) read through Prometheus only now gives
  `EXTERNAL / dependency`, medium.

### Changed
- The incident start no longer comes from errors that were already happening
  before the window ([ADR-0016](docs/adr/0016-incident-start-ongoing-errors.md)).
  Only fired alerts set a start among symptom events; an error group that
  kept failing through the lookback sets one only where it more than doubled.
  The start is never earlier than before. A change that becomes a candidate
  only because the start moved later is blamed at most at medium, and the
  evidence says how the start was set. Re-scored on the same OpenTelemetry
  Demo bench data, pass 1 went from 0 to 2 correct of 12, with none wrong.
  To tell ongoing errors apart, the lookback's error samples are now fetched
  whenever the window has errors and the lookback is at least 30 minutes, not
  only on a traffic spike: one more query per run. If it fails, the start
  skips the ongoing test, the run warns, and it exits partial (code 3).
- When SigNoz and Prometheus are both configured, traffic comes from
  Prometheus and error samples from SigNoz.
- When SigNoz rejects the API key, the verdict is now `UNKNOWN` (error samples
  could not be read) instead of being left out.

### Fixed
- When no change was a candidate, the evidence said "no changes recorded in
  the lookback window" even if changes made after the incident's first
  symptom had been left out by rule. It now adds the first symptom's time
  and how many changes after it are not considered as a cause. The verdict
  itself is unchanged. Found by the OpenTelemetry Demo bench, where
  constant background errors put the first symptom before each flag flip.
- Python errors that name their host as `host='...'` with no URL (urllib3
  under requests: `HTTPConnectionPool(host='agent', port=8080): Max retries
  exceeded`) now count that host as the failed call's peer. Before, a
  client call's failure to reach one of `internal_hosts` was read as a third
  party's, so the OpenTelemetry Demo bench got `EXTERNAL / dependency`, high,
  for two failures in the shop's own code. Host names holding a colon (other
  than IPv6), white space or control characters are no longer accepted.
- The traffic check rounded the window's end down to 5 minutes, so with
  `--to now` up to the last 5 minutes were invisible to it: an incident that
  began in the current bucket looked like normal traffic. The running bucket
  is now included, with its expected count scaled by the part that has
  elapsed, so it neither hides errors nor dilutes a surge. Only a bucket
  still running when wasitus runs is scaled: a past window ending partway
  through a bucket was called a traffic surge at high confidence.
- A traffic surge on one service no longer hides a rising error rate on
  another: the surge needs a steady error rate on every service with a
  baseline and enough traffic (10 requests per bucket), so a deploy that
  broke another service is no longer cleared as "not blamed".
- With no error source, a missing traffic baseline no longer counts as a 0%
  error rate (which let a status page or an expired certificate decide on
  any error rate of 5% or more), errors rising on any service with enough
  traffic count (one failure on a near-idle service does not), and an
  expired domain no longer decides the verdict (ADR-0014 allows only
  certificates and credentials).
- A provider incident that began before the window (plus lookback) and was
  still open, or resolved inside it, was dropped from the timeline, so the
  status-page rules never saw a long outage. Incidents are kept when they
  overlap the window, and the timeline and evidence show their date.
  Scheduled maintenance that has not started is skipped, and started
  maintenance without a real start time runs from `scheduled_for`; a
  `resolved_at` before the start no longer leaves an incident open for ever.
- Prometheus: an alert firing across a query chunk boundary (windows longer
  than about 6.9 days) was split into a false RESOLVED and FIRED pair.
- High confidence needed enough errors in total, not of the class that
  decided: adding 1 stray code error to 9 dependency errors raised
  `EXTERNAL / dependency` from medium to high. Both the high-confidence
  floor and the minimum of errors needed to decide now count the dominant
  class only.

## [0.1.2] - 2026-12-01

### Added
- Traffic surges are detected without days of history: when there is no daily
  baseline yet, the window is compared with the 2 hours before it (needing at
  least 1 hour of data), at medium confidence at most. S6 now works on a lab
  started an hour earlier instead of after 3 days
  ([ADR-0011](docs/adr/0011-recent-traffic-baseline.md)).
- `exception_type_prefix` rule condition: the exception type starts with the
  text, ignoring case.
- `needs_corroboration` rule flag: the rule's samples keep its class only when
  a stronger sample in the same window has the same class
  ([ADR-0010](docs/adr/0010-corroborate-relayed-errors.md)).

### Changed
- Releases now update the Homebrew formula automatically, so
  `brew upgrade wasitus` sees a new version as soon as it is published
  (previously the formula was edited by hand).

### Fixed
- .NET exception types such as `System.Runtime.InteropServices.COMException`
  were read as Go runtime panics and so always counted as our own code, even
  when the message said the provider timed out or suspended the account. The
  panic rule now matches only types that start with `runtime.` or `*runtime.`.
- Our own service answering 429 (say our own rate limiter), 402, or
  `HTTP 503 ServiceUnavailable` was blamed on a provider: `EXTERNAL / limit`,
  `account` or `dependency`. A bare status, or the word with no provider
  address, now counts as external only when the same window also has a call
  where a third party itself failed that way; otherwise it is our own code.
- `AccessDenied` right after we changed our own permissions (an IAM policy, a
  role, a rotated key) gave `EXTERNAL / account` with high confidence and the
  change "not blamed". When most account errors are `AccessDenied` and a
  recent change scores high enough, the verdict is now `OUR_SIDE / change`
  (medium); with no such change it stays `EXTERNAL / account` but at most
  medium, and says the denial may be ours.

## [0.1.1] - 2026-12-01

### Added
- `internal_hosts` config: extra hosts (or `.domain`s) of our own systems.

### Fixed
- A failed or timed-out source no longer produces a confident verdict as if
  nothing had been found. Example: during a 10x traffic surge with every error
  query failing, wasitus said `EXTERNAL / traffic` (high) with "no new error
  classes appeared". Missing error samples now give `UNKNOWN`; missing
  traffic, baseline errors, or change sources are named in the evidence and
  cap confidence at medium.
- A retry storm after a bad deploy (traffic up, error rate from 0.1% to 16%,
  same error mix) was called `EXTERNAL / traffic`; a pure surge now also needs
  the error rate to stay within 2 points of baseline.
- A near-idle service (0 to 6 requests) no longer counts as a traffic surge;
  a spike needs at least 10 expected requests per bucket.
- A rollback made mid-incident, or a change to a service with only a stray
  error, could be blamed instead of the real deploy. Changes after the
  earliest symptom are no longer candidates, and a service needs at least 10%
  of the window's errors (or an alert) to count as failing.
- Calls between our own services outside docker-compose were read as third
  party, so our own failure came out `EXTERNAL / dependency`. Hosts whose
  first DNS label is a service name (Kubernetes names) and private, loopback
  and link-local IPs now count as ours.
- A third party's 400 / 401 / 422 (it rejected what we sent) now counts as
  code, not dependency. "not yet valid" alone ("coupon not yet valid") no
  longer counts as certificate expiry.
- Markdown reports escape titles, signatures, evidence and warnings, so a PR
  title cannot add images, links, HTML or emphasis to a pasted report (and
  `<n>` placeholders are no longer swallowed as HTML tags). Only http(s)
  links become links.
- Config and changes files with a second YAML document (after `---`) are
  rejected instead of silently dropping it.
- Changes-file titles and services lose control characters (terminal escape
  sequences), and `link:` must be an http(s) URL.
- `config.Parse` now has a fuzz test, as CLAUDE.md requires for parsers.

### Security
- Long messages were cut before redaction, leaving fragments it could not
  recognise ("alice.smith@exampl...", "4111 1111..."). They are now cut at a
  word boundary, dropping trailing number groups.
- Redaction now covers `key => 'value'`, `pwd` / `passphrase` /
  `private_key` keys, PEM private keys, Slack / Stripe / Google keys, Slack
  webhook paths, credentials in URL query strings, bracketed phone numbers
  and MSISDNs without `+` (`00...`, African `2xx` country codes).
- Event IDs and rule IDs are redacted in every output format.
- `sources.signoz.url` may no longer contain `user:password@` (the error
  never echoes it), and alert links never carry URL credentials.

## [0.1.0] - 2026-11-27

### Changed
- Scenario docs and fixtures: stop calling `testdata/scenarios/*` "recorded";
  they are synthetic lab-shaped inputs. External scenarios (S2–S5, S7) now
  include multi-service cascade spans and error logs so offline class share
  matches live dilution (~78% dominant class with wrapper `HTTP 502`
  ClassCode samples). CLAUDE.md: authoring agents must not merge their own PRs.

### Added
- `wasitus timeline --from --to --config --timeout`: prints a timeline table for
  an incident window, including a configurable lookback before `--from`.
- `wasitus version`.
- Event model (change / external / symptom), time window, and time parsing
  (`now`, `-2h`, RFC 3339, `YYYY-MM-DD HH:MM` in the config timezone).
- YAML config with strict validation, secrets read only from environment
  variables, and paths relative to the config file.
- Collector runner: runs sources concurrently and survives a failing or
  panicking source (exit code 3 with warnings).
- Changes-file collector for manual notes.
- CI: formatting, `go mod tidy`, vet, golangci-lint, and tests on Linux, macOS
  and Windows (race detector on Linux and macOS), plus a coverage summary,
  workflow lint and a release dry run on every pull request.
- Release workflow: pushing a `v*` tag publishes a GitHub Release with binaries
  for macOS, Linux and Windows (amd64 and arm64) and checksums.
- Dependabot updates for GitHub Actions and Go modules.
- Demo lab: `mockpay`, a fake external payment provider whose failure mode
  (healthy, outage, slow, suspended, ratelimit) can be switched while it runs.
- Demo lab: `storefront`, `orders-service` and `wallet-service`, traced with
  OpenTelemetry end to end, with a staged code bug in orders-service for the
  bad-deploy scenario (S1).
- Demo lab with Docker: `make lab-up` starts a pinned SigNoz and the lab
  services and completes SigNoz's first-run setup; `make lab-smoke` checks
  that checkouts work and their traces reach SigNoz (also run in CI when the
  lab changes, and weekly).
- Demo lab: SigNoz alert rules for a service's error rate and for checkout
  latency, and a read-only SigNoz API key for wasitus (`SIGNOZ_API_KEY` in
  `demo/.env`), both created by `make lab-up`.
- ADR-0007 records how wasitus reads SigNoz v0.149.0: API key auth, the
  query and alert-history endpoints, their limits and units.
- Demo lab with Docker: steady customer traffic (trafficgen, 2 checkouts/s,
  rate changeable on :8091), and wallet-service now calls mockpay over HTTPS,
  trusting a lab CA mockpay shares through a volume, so mockpay's badcert
  mode stages an expired certificate (S5).
- Demo lab scenario runner (`demo/scenarios/run.sh`, `make scenario ID=S1..S8`,
  `make scenario-reset`) and ready-to-use lab config (`demo/wasitus.lab.yaml`).
- GitHub collector (`internal/collector/github`): merged PRs, deployments, and
  releases with `httptest` record/replay fixtures.
- SigNoz collector (`internal/collector/signoz`): read-only alert history,
  error spans and error logs, and 5-minute request/error traffic buckets with
  7-day baseline chunking (`SigNoz-Api-Key` header auth, verified against
  SigNoz v0.149.0).
- Error fingerprinting engine (`internal/fingerprint`): groups error samples
  and classifies them (`code`, `dependency`, `account`, `limit`, `expiry`)
  using built-in YAML rules plus optional user `rules_file` overrides.
- Traffic spike detection and error-mix stability check (`internal/traffic`):
  compares 5-minute incident buckets against a 7-day baseline to detect
  traffic surges without a new error type.
- Change correlation scorer (`internal/correlate`): ranks preceding changes by
  time proximity, service match, and change type.
- Deterministic verdict engine (`internal/verdict`): combines fingerprint,
  change, and traffic evidence into `OUR_SIDE / change`, `EXTERNAL / <class>`,
  or `UNKNOWN` with confidence levels and evidence lines.
- PII and secret redaction (`internal/redact`): redacts emails, phone numbers,
  card-like numbers, and secrets/tokens from rendered output and warnings by
  default (`--no-redact` to disable locally).
- Output formats (`internal/render`): `--format table` (default),
  `--format markdown`, and `--format json`, with golden-file tests.
- Full CLI verdict pipeline (`wasitus timeline`) and offline end-to-end
  scenario test suite (`testdata/scenarios/S1`–`S8`) verifying 8/8 staged
  incidents in CI.

[Unreleased]: https://github.com/alloteyphil/wasitus/compare/v0.4.0...HEAD
[0.4.0]: https://github.com/alloteyphil/wasitus/releases/tag/v0.4.0
[0.3.1]: https://github.com/alloteyphil/wasitus/releases/tag/v0.3.1
[0.3.0]: https://github.com/alloteyphil/wasitus/releases/tag/v0.3.0
[0.2.0]: https://github.com/alloteyphil/wasitus/releases/tag/v0.2.0
[0.1.2]: https://github.com/alloteyphil/wasitus/releases/tag/v0.1.2
[0.1.1]: https://github.com/alloteyphil/wasitus/releases/tag/v0.1.1
[0.1.0]: https://github.com/alloteyphil/wasitus/releases/tag/v0.1.0
