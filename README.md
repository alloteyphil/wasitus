# wasitus

**Was it us?** When production breaks, `wasitus` builds the incident timeline from
your observability and change data, then tells you where the evidence points:

- **our side**: a deploy, a config change, an infrastructure change, or
- **outside our control**: a provider outage, a suspended or unpaid account, a rate
  limit, an expired certificate, or a traffic surge.

It is read-only, runs on your own machine, and sends your data nowhere.

> **Status: v0.4.0 shipped.** Install via Homebrew or
> [GitHub Releases](https://github.com/alloteyphil/wasitus/releases/tag/v0.4.0).
> `wasitus` collects signals from SigNoz (alerts, error spans/logs, request-rate
> traffic) and/or Prometheus (alert history, traffic), Grafana Loki (error logs),
> GitHub (merged PRs, deployments, releases), a local changes
> file, providers' status pages,
> certificate/domain/credential expiry checks and dependency probes, then
> fingerprints errors, checks for traffic spikes, correlates recent
> changes, and produces a deterministic verdict in table, Markdown, JSON or
> Slack format, with emails, phone and card numbers and tokens redacted by default. All
> 8/8 synthetic staged scenarios in
> [docs/SCENARIOS.md](docs/SCENARIOS.md) pass in CI, and the
> [v0.3 scorecard](docs/SCORECARD.md) reports its verdicts on OpenTelemetry
> Demo faults and reconstructed public postmortems, with its limits. Roadmap (more
> backends for reach, such as Datadog):
> [docs/PLAN.md](docs/PLAN.md) §5b · [ADR-0008](docs/adr/0008-multi-backend-observability.md).

## Install

**Go (1.22+):**

```
go install github.com/alloteyphil/wasitus/cmd/wasitus@v0.4.0
wasitus version
```

Or install the newest release with `@latest`.

**GitHub Release binaries** (macOS, Linux, Windows; amd64 and arm64): download
from [Releases](https://github.com/alloteyphil/wasitus/releases), verify
`checksums.txt`, unpack, and put `wasitus` on your `PATH`. On macOS, clear the
quarantine flag if Gatekeeper blocks the binary:

```
xattr -d com.apple.quarantine wasitus
```

**Homebrew:**

```
brew install alloteyphil/wasitus/wasitus
wasitus version
```

**From source:**

```
git clone https://github.com/alloteyphil/wasitus.git
cd wasitus
go build -o wasitus ./cmd/wasitus
./wasitus version   # prints 0.0.0-dev unless built with -ldflags -X main.version=...
```

## Try it

![Offline timeline demo](docs/assets/offline-timeline.gif)

### Offline (no Docker needed)

Run against the bundled example changes file:

```
go run ./cmd/wasitus timeline \
  --config examples/wasitus.example.yaml \
  --from "2026-11-14 03:00" --to "2026-11-14 04:00"
```

```
Window: 2026-11-14 03:00 -> 2026-11-14 04:00 Africa/Accra (plus 60m lookback)

TIME   KIND      SOURCE        SERVICE         EVENT
02:31  change    changes-file  orders-service  Merged PR #12: refactor order validation
02:47  change    changes-file  orders-service  Deployed orders-service v1.4.0 to the lab
03:05  external  changes-file  -               mockpay status page: degraded payments
03:20  change    changes-file  wallet-service  Restarted wallet-service
```

Run the offline scenario suite (all 8 staged incidents from
[docs/SCENARIOS.md](docs/SCENARIOS.md)):

```
go test -v ./cmd/wasitus -run TestScenario
```

### 10-minute quickstart against the demo lab

Requires Docker with about 6 GB of memory for containers (see
[demo/README.md](demo/README.md)):

```
make lab-up                                    # starts SigNoz, lab services, and mockpay
make scenario ID=S3 MINUTES=4                  # stages suspended payment account (402)
set -a && source demo/.env && set +a           # loads read-only SIGNOZ_API_KEY
go run ./cmd/wasitus timeline \
  --config demo/wasitus.lab.yaml \
  --from -15m --to now
make lab-down
```

Try `--format markdown` for a post-incident review, `--format slack` for a
message to your incident channel, or `--format json` for scripts.

### Flags, exit codes, and rules

Exit codes: `0` success, `1` error, `2` bad command line, `3` result produced
but some sources failed.

Output formats: `--format table` (default), `--format markdown` (for
post-incident reviews), `--format slack` (one short Slack message, below), and
`--format json` (for scripts and other tools). Table, Markdown and Slack output
show control characters from sources as visible
escapes (`\x1b`), so text from an API or a shared bundle cannot drive your
terminal. JSON keeps the text as it was, escaped only as JSON requires: read
it with a tool such as `jq` rather than printing it raw.
Email addresses, phone numbers, card numbers, and tokens and other secrets with
a known shape are redacted by default; pass `--no-redact` to disable redaction
locally. People's names and other personal details in free text are **not**
recognised, so they stay.

`--format slack` prints the verdict, its reasons, the timeline, the main error
groups and any warnings in Slack's message format, in at most 4,000 characters.
What does not fit is left out, and the message says how much. wasitus never posts
it: read it, then send it yourself, for example through an
[incoming webhook](https://docs.slack.dev/messaging/sending-messages-using-incoming-webhooks):

```
wasitus timeline --from -1h --format slack > message.txt
jq -Rs '{text: .}' message.txt |
  curl -H 'Content-type: application/json' --data @- "$SLACK_WEBHOOK_URL"
```

It is written for Slack's API. Pasted into Slack's message box, links and
escaped characters may show as raw text
([ADR-0025](docs/adr/0025-slack-output.md)).

`--bundle FILE` also writes an **evidence bundle**: what the run's analysis
read and the verdict it gave, as one JSON file, so the verdict can be checked
later without the original sources ([ADR-0017](docs/adr/0017-evidence-bundles.md)).
A bundle keeps only what the verdict needs, and the same patterns are redacted
in it, whatever `--no-redact` says. It is not anonymous. These stay:

- people's names and other details in change titles, alert names and error
  messages;
- the names of services, hosts, IP addresses, repositories, providers, probe
  targets, and the certificates, domains and credentials under `expiry` (the
  bundle's `header` lists these names). Names from your config and sources stay
  exactly as written, even if one contains an email address; only in probe
  targets and in text are known patterns redacted;
- traffic volumes;
- your `rules_file`, stored as written with **nothing** redacted (wasitus warns
  on stderr when a bundle contains it).

Read the whole bundle before you share it, not only its `header`.

Writing a bundle replays it at once; if redaction changed the verdict, wasitus
warns and the bundle records `replay_matches: false`. If the file cannot be
written, wasitus exits `1` after printing the timeline.

`wasitus replay [--format table|markdown|json|slack] FILE` renders the timeline and
verdict from a bundle, offline and with no config file. Times are shown in
UTC (a bundle does not record the timezone), events have no links, and text
stays redacted. When this build's verdict differs from the one the bundle
records (other rules or thresholds), or the bundle records
`replay_matches: false`, replay says so on stderr. The exit code is `3` when
the run that wrote the bundle had collection failures, as that run's was.

Built-in fingerprint rules cover common code, dependency, account/billing, rate
limit, and certificate/token expiry patterns. Set `rules_file` in your config
YAML to add extra rules for your own providers without modifying `wasitus`.

### SigNoz permissions

Give `wasitus` an API key for a SigNoz service account with the `signoz-viewer`
role, stored in the environment variable named by `sources.signoz.api_key_env`
(for example `SIGNOZ_API_KEY`). `wasitus` only makes read calls and never logs
in with a password. Note that in SigNoz v0.149.0 a viewer key can also run raw
ClickHouse SQL queries, so it can read all telemetry in that SigNoz instance
(see [ADR-0007](docs/adr/0007-signoz-api.md)).

### Prometheus instead of (or with) SigNoz

`sources.prometheus` reads any server with the Prometheus HTTP API: alert
history from the built-in `ALERTS` series and request/5xx counts per service.
The default queries read OpenTelemetry HTTP metrics grouped by `job`; set
`requests`, `errors` and `service_label` for other metric names (see
`examples/wasitus.example.yaml`). Prometheus counts errors but does not say what
they were, so on its own wasitus can call a traffic surge (at most medium
confidence) and otherwise answers `UNKNOWN` with that reason. With SigNoz or
Loki as well, traffic comes from Prometheus and error samples from the other
([ADR-0012](docs/adr/0012-prometheus-source.md)). Credentials come only from
environment variables (`bearer_token_env`, or `basic_auth.password_env`), and
only the read-only `query_range` endpoint is called.

### Grafana Loki

`sources.loki` reads error logs from Grafana Loki 3, so you can get account,
rate-limit, expiry, dependency and code verdicts without SigNoz
([ADR-0024](docs/adr/0024-loki-errors.md)):

```yaml
sources:
  loki:
    url: http://localhost:3100
    peer_field: peer.service       # your field for who a failed call went to
  prometheus:                      # request counts, which Loki does not have
    url: http://localhost:9090
```

- **Add Prometheus too.** Loki has no request counts, so without Prometheus
  wasitus cannot see a traffic surge. It then blames a change only for errors
  that are new since that change
  ([ADR-0026](docs/adr/0026-older-errors-without-traffic.md)): a deploy that
  makes an old error more common is `UNKNOWN`. A surge that brings a new kind of
  error can still be blamed on a deploy just before it. The evidence says that no
  surge was checked. Services must have the same name in both: Prometheus's `job`
  can be `namespace/name` where Loki's `service_name` is only `name`.
- **Log who you called.** A log line, unlike a trace, does not show which host a
  failed call went to. If your messages do not name it, set `peer_field` to the
  log field that holds the provider's host or name. Without either, an outage
  that reads only as "service unavailable" is `UNKNOWN`. With one, the code
  `ServiceUnavailable` is the provider's, but HTTP's own words "Service
  Unavailable" stay `UNKNOWN`, because your services write them too. Do not use
  `server.address`: on an inbound request that is your own address.
  An outage logged only as `HTTP 503` or `502 Bad Gateway` is worse: without the
  host it counts as your own error, and a deploy just before it can be blamed.
  With the host it is `UNKNOWN`, if wasitus can read the status: it knows the
  forms common HTTP clients write, such as `HTTP 503` and `status code: 503`.
- **Confidence is at most medium** for a verdict that rests on the errors,
  because logs prove less than traces. A surge that Prometheus shows can still be
  high.
- **The default query** takes every log whose level Loki detected as error,
  critical or fatal. Loki finds no level in a line whose `ERROR` is wrapped in
  terminal colours, and detection can be turned off. Set `query` in those cases,
  or to read fewer streams. It must be a log query, not a metric query. If your
  logs have no `service_name` label, set `service_label` and `query` together.
- **Access.** Only the read-only `query_range` endpoint is called. Loki has no
  login of its own. If a gateway in front of it asks for one, use a token that
  can only read logs (`bearer_token_env`, or `basic_auth` as for Prometheus). Set
  `tenant` if your Loki has several.
- **Your own `rules_file`:** Loki turns dots in field names into underscores, so
  write `exception_type` in a rule, not `exception.type`.

Configure `signoz` or `loki`, not both: the same failure would count twice. This
was tested with Loki 3.7.11 on one machine, not with Grafana Cloud or a very
large Loki.

### Provider status pages

`sources.status_pages` reads providers' Atlassian Statuspage pages
(`/api/v2/incidents.json`, public). Declared incidents appear on the timeline,
and an incident that overlaps the first symptom is listed in every verdict's
evidence, marked when it matches the failing dependency. It never overrules
what the errors say: our own bad deploy stays blamed even if a provider has an
incident at the same time. Only when there is no error source (Prometheus
only) can a major incident decide, as `EXTERNAL / dependency` at low
confidence ([ADR-0013](docs/adr/0013-status-pages.md)). Status pages never
show a suspended account or your own rate limit, so their silence proves
nothing.

### Expiry checks

The top-level `expiry` block lists certificates (`host` or `host:port`),
domains and credential end dates to check ([ADR-0014](docs/adr/0014-expiry-checks.md)).
Only listed items are checked. Certificates are read with a TLS handshake that
does not verify them, so an expired one can still be read, and no request is
sent. Domains are looked up over RDAP via `rdap.org`, which means **the domain
name is sent to that public service**; leave `domains` empty to avoid it.
Credentials are dates you write down, never the secret.

A check describes **now**. An item that expired inside the window, or is still
expired now, is listed in the evidence. It decides a verdict only with no
error source, errors up, and something expired right now in a window that
reaches now: `EXTERNAL / expiry` at low confidence. A certificate that is fine
today is never taken as evidence about a past incident.

### Dependency probes

The top-level `probes` block lists provider endpoints that a prober checks
([ADR-0015](docs/adr/0015-dependency-probes.md)):

```yaml
probes:
  probe_label: instance          # default: blackbox_exporter's target label
  range: 2m                      # default; whole minutes, at least twice the scrape interval
  targets:
    - provider: mockpay
      target: https://api.mockpay.example/v1/ping
      hosts: [api.mockpay.example]   # optional; default: the target URL's host
    - provider: outbound-check       # a comparison: an external host on the same outbound path
      target: https://www.example.com/
      live: true                     # optional: also probe once now
```

**Probe history needs a prober that ran during the incident.** wasitus reads
`probe_success` from `sources.prometheus`, as Prometheus's
[blackbox_exporter](https://github.com/prometheus/blackbox_exporter) records
it, at a 1-minute step. Each failure run (at least two failed probes) is an
event on the timeline and a line in the evidence; a single failed probe is
only a note. Missing samples are never read as healthy. Without
`blackbox_exporter` (or another exporter of `probe_success`) there is no
history, and wasitus cannot use probes to explain a past incident.

With no error source (Prometheus only), errors that rose just as one
provider's probe started failing (and was still failing as they rose) give
`EXTERNAL / dependency`: **medium** when another provider's probe stayed
healthy over the same time, a change source is configured, and no change to
any service was recorded in the hour before the rise, otherwise **low**. The
rise must last two 5-minute buckets, so one noisy bucket does not count. A
probe that was already failing long before the rise (a wrong URL, an
unrelated outage), or whose start is hidden by a gap in its history, is
listed but never blamed. When probes of several providers fail
together, the cause may be our own outbound network (NAT, DNS, firewall,
proxy), so probes decide nothing and the evidence says to check it. The
comparison probe only helps if it **uses the same outbound path** as your
services: a host inside your own network proves nothing about the way out.

`live: true` sends one `GET` to `live_url` (default: `target`) from the machine
running wasitus: no redirects, no credentials, no body read, 5-second timeout.
It **describes only now** and only from that machine, so it is shown as a note
when the window ends within 10 minutes of the run, and never changes the
verdict.

## Example verdict output

Real table output from `wasitus` on an S7-style red-herring incident: a deploy
went out right before the outage, yet 93% of errors are `AccountSuspended`
responses from `mockpay`, so `wasitus` points to `EXTERNAL / account` and
explains why the deploy was not blamed:

```
Window: 2026-11-14 03:00 -> 2026-11-14 04:00 UTC (plus 60m lookback)

TIME   KIND      SOURCE        SERVICE         EVENT
02:31  change    github        orders-service  Merged PR #12: refactor order validation
02:47  change    github        orders-service  Deploy orders-service v1.4.0
03:05  external  changes-file  -               mockpay status page: degraded payments
03:09  symptom   signoz        wallet-service  Alert FIRED: High 5xx rate

ERROR GROUPS
CLASS    SHARE  COUNT  SERVICE         SIGNATURE
account  93%    28     wallet-service  mockpay rejected the charge: HTTP <n> AccountSuspended
code     7%     2      -               unexpected nil | empty body

VERDICT: EXTERNAL / account   confidence: high
  - 93% of errors (28/30) classified as account
  - top error group in wallet-service: mockpay rejected the charge: HTTP <n> AccountSuspended (28 occurrences, rule account-suspended)
  - recent change "Deploy orders-service v1.4.0" (score 0.82) was not blamed because 93% of errors are account failures
```

## How it is different

Most incident tools *list* events. `wasitus` gives a **verdict with its evidence**,
and it answers `UNKNOWN` when the evidence is weak instead of guessing. The core
logic is deterministic rules, not an LLM, so every conclusion can be traced back to
the data. See [docs/PRIOR_ART.md](docs/PRIOR_ART.md).

## Documents

| Doc | What it covers |
|---|---|
| [docs/PLAN.md](docs/PLAN.md) | Goals, milestones, timeline, portfolio deliverables |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | How it works: pipeline, event model, verdict logic |
| [docs/SCENARIOS.md](docs/SCENARIOS.md) | Staged incidents and the verdict each must produce |
| [docs/writeups/was-it-us.md](docs/writeups/was-it-us.md) | Design write-up: was it us vs someone else |
| [docs/PRIOR_ART.md](docs/PRIOR_ART.md) | Existing tools and how this one differs |
| [docs/adr/](docs/adr/) | Architecture decision records (incl. multi-backend ADR-0008) |

## License

Apache-2.0
