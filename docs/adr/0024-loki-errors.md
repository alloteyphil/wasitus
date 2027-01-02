# ADR-0024: Reading errors from Grafana Loki

Date: 24 Dec 2026 · Status: accepted

## Context

Without SigNoz, wasitus can call a traffic surge or a declared provider outage,
and little else: Prometheus counts errors but does not say what they were
(ADR-0012). v0.4 adds a second source for the `errors` capability (ADR-0008).
`docs/PLAN.md` leaves it open whether that is Loki, OTLP or both.

**OTLP cannot be asked about the past.** It is a protocol for sending telemetry,
with no query. To use it, wasitus would have to run all the time as a receiver
and store what arrives, which is a different tool. Loki stores logs, answers
queries about last night, and accepts OTLP logs itself.

**Logs do not carry everything spans do.** A client span says "we called this
host and it failed". A log record has a severity, a message and whatever fields
the team added. wasitus uses the client span to tell a provider's failure from
ours, so this had to be measured before choosing a design.

### What logs alone do to the verdicts

Existing bundles were replayed with every span removed and the logs kept (build
`c69e346`, 24 Dec 2026; S6, pm07 and pm12 hold no error samples).

| Case | With spans | Logs only |
|---|---|---|
| S1 our deploy | `OUR_SIDE / change`, high | the same |
| S2 provider outage | `EXTERNAL / dependency`, medium | **`UNKNOWN`** |
| S2 plus S7's harmless deploy | `EXTERNAL / dependency`, medium | **`OUR_SIDE / change`, high: the wrong side** |
| S3, S4, S5, S7 | `EXTERNAL`, medium | the same side and cause, but **high** |
| S6 traffic, S8 unknown | `EXTERNAL / traffic`, high; `UNKNOWN` | the same |
| 20 postmortem bundles | 20 decided | 18 the same, 2 `UNKNOWN` (pm17, pm19), 0 wrong side |

Two problems, neither of them about Loki's API:

1. **A provider outage can be blamed on us.** S2's logs say `mockpay rejected
   the charge: HTTP 503 ServiceUnavailable`, with no host. Our own code can say
   that too, so the rule needs corroboration (ADR-0010), and the client span
   that gave it is gone. All 40 errors become `code`, and any recent deploy is
   then blamed with high confidence.
2. **Less evidence gives more confidence.** Failed spans between our own
   services count as `code` and hold the provider's share at 78% in S2 to S5
   and S7. Without them it is 100%, and medium becomes high.

## Decision

Add Loki as an error source. Do not build an OTLP receiver. Logs from Loki get
their own limits in the verdict, because they prove less than spans.

### Config

```yaml
sources:
  loki:
    url: http://localhost:3100
    tenant: team-a                   # optional, sent as X-Scope-OrgID
    bearer_token_env: LOKI_TOKEN     # optional; or basic_auth, as for Prometheus
    service_label: service_name      # default
    query: >-                        # default shown
      {service_name=~".+"} | detected_level=~"error|critical|fatal"
    peer_field: peer_service         # optional, no default; see below
```

- `query` must be a log query, not a metric query. The default relies on Loki
  3's level detection (`discover_log_levels`, on by default), which reads the
  OTLP severity, a level field or the line itself. It can miss one: an `ERROR`
  wrapped in terminal colours gets no level. Where that happens, detection is
  off, or a narrower stream selector is needed, the user sets `query`.
- Configuring both `signoz` and `loki` is a config error in v0.4. Reading the
  same failure from both would count it twice.
- Secrets come only from environment variables (ADR-0003).

### Reading

- Only `GET /loki/api/v1/query_range` is called, with `direction=forward`. Loki
  has no login or read-only role of its own; where a gateway or Grafana Cloud
  adds one, a token that can only read logs is enough.
- **Paging.** Loki's default maximum is 5,000 entries per request, and a higher
  `limit` is a 400 error. wasitus asks for 5,000 and, when a page is full,
  splits the time range as it does for SigNoz (ADR-0007), with the same cap of
  50 requests and then `ErrTruncated` (ADR-0022). `start` is inclusive and
  `end` is exclusive, so the halves do not overlap and nothing has to be
  de-duplicated. If the server allows fewer entries, wasitus retries once with
  1,000 and otherwise reports Loki's message, which names the limit.
- **Fields.** Loki returns OTLP attributes as labels with dots turned into
  underscores (`exception.type` is `exception_type`). A line that is a JSON
  object is parsed by wasitus, so users do not need `| json`. Any other line is
  the message as it stands.
- **Message.** The line (or `msg` / `message` from JSON), followed by the first
  of `exception_message`, `error`, `error_message`, `err` and `err_message` that
  it does not already contain. The last two are how loggers such as pino write
  an error object.
- **Timeline.** One symptom per service with its first and last error, as for
  SigNoz's error spans.

### Who was called: `peer_field`

`peer_field` names the log field that holds the host or provider a failed call
went to. When the message names no host, that value is used for the
`third_party` condition. It is **not** treated as a client span:

- The HTTP status in a log is often the one we answered with, not the
  provider's. In a dry run where the provider rejected our bad request with a
  400 and we answered 502, treating the log as an outbound call turned
  wallet-service's 10 errors into a provider failure. As a `third_party` hint
  only, they stayed `code`.
- There is no default. `server.address` in particular is our own address on an
  inbound request, so guessing would blame providers for our failures.

With the field set on wallet-service's logs, S2 gives `EXTERNAL / dependency`
with and without the harmless deploy.

### Verdict rules when there are no client spans

`verdict.Input` gains `NoClientSpans bool`, true when the error source returns
only logs. Bundles record it as an optional field; older bundles read as false.
With it:

1. **Do not blame a change on errors that could be a provider's.** Those are the
   `code` errors that nothing corroborated (`fallback-uncorroborated`), and
   those that name no host and would match a provider rule if the host were
   known to be a third party (`context deadline exceeded`). When the other
   `code` errors alone no longer hold the 60% dominance share, a verdict that
   would blame a change is `UNKNOWN`. The evidence says to log the host that was
   called, or to set `peer_field`.
2. **A verdict from error classes is at most medium, on either side.** Dropping
   spans makes the leading class look purer whichever side it is on. Traffic
   surges do not depend on error samples and keep their own rules.

The first draft of this ADR was weaker in three ways, and tests for step 1 below
showed each to be unsafe:

- counting only uncorroborated errors: a timeout with no host still blamed the
  deploy, with high confidence;
- abstaining only when half of the `code` errors were unclear: some mixes that
  are `UNKNOWN` with spans blamed a change without them;
- capping only `EXTERNAL`: with 60% to 75% of the errors ours, a medium
  `OUR_SIDE` became high without its spans.

Verdicts with SigNoz do not change. With both rules, on the replays above:

- S2 plus the deploy is `UNKNOWN`, also when its errors are timeouts;
- S1, pm13, pm15 and pm18 keep `OUR_SIDE / change`, at medium instead of high,
  and pm16 keeps `EXTERNAL / limit`, at medium instead of high;
- pm20 becomes `UNKNOWN`. It is one of the ambiguous cases, and all 18 of its
  log errors are uncorroborated.

## How it gets built

One pull request each, in this order:

1. The two verdict rules and `NoClientSpans`, with logs-only versions of S1–S8,
   S2 plus a deploy, and an invariant test: reading the same errors from logs
   never raises confidence and never moves a verdict to the other side.
2. `internal/collector/loki`: client, paging, decoding, `peer_field`. Tests
   replay responses recorded from a real Loki 3.7.11 through `httptest`, with a
   fuzz test for the decoder. No new dependency.
3. Config, wiring, README and the example config. S2 and S3 run from Loki
   fixtures in CI, which is v0.4's exit criterion.

An optional Loki in the lab comes later (ADR-0008, point 4).

## Checked against a real server

On 24 Dec 2026 the collector ran against Loki 3.7.11 on one machine, fed by the
lab's services over OTLP:

- The logs arrive with `service_name`, `detected_level`, `exception_type`,
  `exception_message` and `trace_id` as named above, and in the same number as
  in the services' own output.
- `start` is inclusive and `end` exclusive. A limit of 5,001 is a 400 that names
  the limit, and so is a range longer than 30 days and 1 hour. A server with
  tenants answers `401 no org id` when none is sent.
- 5,341 errors were read in 5 requests, with none missing or repeated.
- The default query took 0.2 s over 1.3 million lines (0.3 GB).
- With `peer_field: payment.provider`, 30 of 33 recorded S2 logs are classed
  `dependency`; without it, all 33 are `code`. (The other 3 name mockpay by a
  loopback address, which counts as ours.)

Not checked: Grafana Cloud's limits and login, and a large Loki, where a query
that selects every stream can cost much more than here. Loki 4.0 is still a
release candidate, so it is not a target yet.

## Alternatives considered

- **OTLP receiver.** Rejected above. Reading files written by the OpenTelemetry
  Collector's file exporter would work without a server, but few teams keep
  them. It can be added later as another error source.
- **Loki and Tempo together.** Tempo would bring the client spans back and
  remove most of the limits here. It is a second API and a second thing to
  configure, and many Loki users have no traces. It is the natural next step if
  logs-only verdicts abstain too often.
- **Drop the corroboration rule for logs.** S2 would work without `peer_field`,
  but our own overload would be blamed on a provider, which ADR-0010 fixed.
- **Say nothing special about logs.** This ships the wrong-side verdict in the
  table.

## Consequences

- Teams with Prometheus and Loki can get account, limit, expiry and dependency
  verdicts without SigNoz.
- A provider that fails with only generic words needs `peer_field` or a host in
  the message. Without either, the answer is `UNKNOWN`, and it says why.
- **Known limit: a bare status with no host still counts as ours.** `HTTP 503`
  or `502 Bad Gateway`, with no host and no `peer_field`, does not say whose it is, so a recent
  deploy can still be blamed for a provider's outage, at medium. Treating every
  bare status as unclear would also hide our own failures, which often log
  nothing else. (Until the amendment below, this also held when the log named
  the provider.)
- **Known limit: Loki alone cannot see a surge.** It is the first error source
  with no traffic. Ten times the requests with ten times the usual errors, just
  after a harmless deploy, is `EXTERNAL / traffic` with Prometheus and `UNKNOWN`
  without it: a change is not blamed for errors that were there before it
  ([ADR-0026](0026-older-errors-without-traffic.md)). The evidence says that no
  surge was checked, and the README says to add Prometheus.
- Some correct verdicts are lost or weaker with logs only (the list above).
  Abstaining is the cheaper mistake (`docs/PLAN.md` §5c).
- Service names must match between Loki and Prometheus for a surge and its
  errors to line up. Prometheus's `job` can hold `namespace/name` where Loki's
  `service_name` holds only the name; the README says so.
- The measurements use synthetic scenarios and reconstructed postmortems, whose
  logs were written for this project. Real logs are less tidy, so expect more
  `UNKNOWN` than the table shows.

## Amendment, 2 Jan 2027: a 5xx that names a provider

The review of the v0.4.0 release found that a provider's outage could be blamed
on a deploy also when the log named the provider. Two more kinds of `code` error
now count as errors that could be a provider's (verdict rule 1 above):

1. **A 5xx in a message that names a third party**, in the message or through
   `peer_field`, with no words a rule knows.
2. **"Service Unavailable" with a space**, unless it names one of our own hosts.
   It is HTTP's own text for a 503, and only `ServiceUnavailable` was known.

Only a status in the message counts, and the last one decides, as for hosts: in
`HTTP 503 Service Unavailable: charge rejected: HTTP 400` the provider rejected
what we sent, so it stays ours.

| Logged just after a harmless deploy | Before | Now |
|---|---|---|
| `HTTP 503` or `502 Bad Gateway`, with a host or `peer_field` | `OUR_SIDE / change` | `UNKNOWN` |
| `503 Service Unavailable`, with or without a host | `OUR_SIDE / change` | `UNKNOWN` |
| `HTTP 503` or `502 Bad Gateway`, no host | `OUR_SIDE / change` | the same: the known limit |

Classes do not change, so verdicts with SigNoz do not either.

**Rejected: make "Service Unavailable" a `dependency` rule**, as
`ServiceUnavailable` is. That would give `EXTERNAL` when the host is named. But
our own services write the same words. In the review, 60 of our own
`503 Service Unavailable` after a bad deploy, next to one timeout of a provider,
became `EXTERNAL / dependency` at high, also with SigNoz.

The costs and limits:

- When our own deploy makes calls to a provider fail with a 5xx, or our own
  service says only "Service Unavailable", logs alone now give `UNKNOWN`.
- A status is found only in the forms `messageStatus` lists. In any other form,
  the error still counts as ours.
- The inner call is not always written last: `HTTP 503; answered HTTP 400` reads
  our 400 as the provider's, so it counts as ours.
