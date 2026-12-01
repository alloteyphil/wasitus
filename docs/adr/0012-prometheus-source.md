# ADR-0012: How wasitus reads Prometheus

Date: 1 Dec 2026 · Status: accepted

## Context

v0.2 makes wasitus usable without SigNoz (ADR-0008). Prometheus is the widest
free footprint for request rates and alerts, and many hosted backends speak
its HTTP API (Thanos, Grafana Mimir and Grafana Cloud, VictoriaMetrics). Five
questions need an answer before any code.

**1. Where alert history comes from.** `docs/PLAN.md` says "Prometheus +
Alertmanager", but Alertmanager's API (`GET /api/v2/alerts`) returns only the
alerts active right now: nothing about an alert that fired and resolved during
last night's incident. Prometheus itself keeps that history. Every alerting
rule writes a built-in series, `ALERTS{alertname, alertstate, ...labels}`,
with `alertstate` `pending` or `firing` for each evaluation it is active.

**2. Which series are traffic.** There is no single metric name. OpenTelemetry
HTTP metrics arrive as `http_server_request_duration_seconds_count` with
`http_response_status_code`; many apps instead expose
`http_requests_total{code}` or a framework's own name. The label that names the
service also varies (`job` from scraping or from Prometheus's OTLP receiver,
`service_name` when resource attributes are promoted, `app`, ...).

**3. How a counter becomes a bucket.** wasitus's traffic analysis wants requests
and errors per service per 5-minute bucket, with a missing bucket meaning "no
data" (internal/traffic). Prometheus counters are cumulative and reset on
restart.

**4. What Prometheus cannot give.** Error *messages*. Prometheus can say that
5xx responses rose, not that the provider said `AccountSuspended`. The verdict's
class rules (account, limit, expiry, dependency, code) need messages, so a
Prometheus-only setup cannot reach them.

**5. Today's verdict cannot tell "no error source" from "error source failed".**
Both leave the window's error samples empty with `Missing.Errors` set, which
returns `UNKNOWN` ("error samples could not be read"). For a setup that never
had an error source, that message is wrong, and it also blocks the one verdict
Prometheus can support: a traffic surge (S6).

## Decision

### Config

```yaml
sources:
  prometheus:
    url: http://localhost:9090          # any Prometheus HTTP API
    bearer_token_env: PROM_TOKEN        # optional
    basic_auth:                         # optional (Grafana Cloud, Mimir)
      username: "123456"
      password_env: PROM_PASSWORD
    service_label: job                  # default: job
    requests: >-                        # default shown (OpenTelemetry HTTP metrics)
      sum by (job) (increase(http_server_request_duration_seconds_count[$bucket]))
    errors: >-
      sum by (job) (increase(http_server_request_duration_seconds_count{http_response_status_code=~"5.."}[$bucket]))
    alerts: true                        # read ALERTS; default true
```

- `requests` and `errors` are PromQL that must return one series per service
  (labelled `service_label`) holding the count in one bucket. `$bucket` is
  replaced with the bucket width (`5m`). Config validation rejects an
  expression without `$bucket`, and both or neither may be overridden: a custom
  `requests` with the default `errors` would usually count different things.
- Secrets only from environment variables (ADR-0003). Only the query
  endpoints are called, so a read-only token is enough.

### Traffic

- One `POST /api/v1/query_range` per expression for the window and one for the
  baseline, step = bucket width. Prometheus allows 11,000 points per series; a
  7-day baseline at 5 minutes is about 2,020, so no chunking (unlike SigNoz,
  ADR-0007).
- `increase(x[5m])` at time *t* counts (*t* − 5m, *t*], so a point at *t* becomes
  the bucket that **starts** at *t* − 5m. Getting this wrong would shift every
  bucket by one and blur the time-of-day baseline.
- `increase` extrapolates, so values are fractional; round to the nearest whole
  request. Counter resets are handled by `increase`. A timestamp with no point
  is a missing bucket, not zero, matching internal/traffic. An errors series
  with no point where requests has one counts as 0 errors (no 5xx happened).
- A series without `service_label`, or with an empty one, is skipped with a
  warning naming the expression.

### Alerts

- `query_range` over the window plus lookback, step 1 minute, for
  `ALERTS{alertstate="firing"}`. Each run of consecutive points is one alert
  instance: fired at its first point, resolved one step after its last (or
  still firing at the window end). Instances are told apart by their label
  set, as SigNoz's are by fingerprint.
- Service from `service_label` on the alert if present, severity from a
  `severity` label (critical, warning, info; otherwise warning).
- Timing is bounded by the rule's evaluation interval and the 1-minute step,
  as with SigNoz's alert timing (about 1 to 3 minutes after onset).
- Alertmanager is not used: it has no history.

### Capabilities and precedence

| Capability | Prometheus | SigNoz |
|---|---|---|
| alerts (timeline) | yes | yes |
| traffic (surge check) | yes | yes |
| errors (samples to classify) | **no** | yes |

- Alerts from every configured source go into the timeline.
- Traffic comes from exactly one source: Prometheus when configured, otherwise
  SigNoz. Mixing request counts from two backends would compare different
  things.
- Errors come from SigNoz only, until v0.3 adds Loki or OTLP.

### Verdict without an error source

- `verdict.Input` gains `NoErrorSource bool`: no configured source can return
  error samples. This is different from `Missing.Errors` (a source failed),
  which keeps its current meaning.
- With `NoErrorSource`:
  - The traffic surge rule may still decide, on traffic alone. The error-mix
    check is skipped because there are no classes to compare; the error-rate
    check (5xx share from the `errors` expression, at most 2 points above
    baseline) still applies. Confidence is capped at **medium**, and the
    evidence says the mix of errors could not be checked.
  - Every other case is `UNKNOWN`, with evidence saying no error source is
    configured, Prometheus counts errors but does not say what they were, and
    which sources would let wasitus classify them. Change candidates are
    still listed.
- Not in v0.2: blaming a change from a 5xx rise alone. Without messages,
  wasitus cannot tell our bug from a provider failure that our code reports
  as 5xx, which is the question it exists to answer.

### Code shape

1. Refactor first, no behaviour change: the analysis takes small interfaces
   (a traffic source, an error source) instead of `*signoz.Collector`, and the
   bucket type moves from `internal/collector/signoz` to `internal/collector`
   so both backends return it.
2. `internal/collector/prometheus`: client, traffic, alerts. Recorded API
   responses replayed through `httptest`; a fuzz test for the response decoder;
   no new dependency (standard library HTTP and JSON).
3. Lab: Prometheus (a pinned 3.x release at least two weeks old) with its OTLP
   receiver, fed by the lab services' existing OpenTelemetry metrics, and the
   lab's alert rules ported to Prometheus rules. The smoke test checks a
   series and an `ALERTS` sample arrive.
4. Scenarios: S6 (traffic) and one alert-driven timeline through Prometheus in
   CI, from recorded fixtures.

## Consequences

- wasitus works for Prometheus-only teams, with an honest ceiling: surges and
  alert timelines, `UNKNOWN` for the rest, and the evidence says why.
- Users with other metric names set two PromQL expressions; the defaults cover
  OpenTelemetry HTTP metrics. A wrong expression shows up as warnings (no
  series or no service label), not a silent empty result.
- `docs/PLAN.md` changes "Prometheus + Alertmanager" to Prometheus (`ALERTS`
  series); Alertmanager is not needed.
- The verdict input gains a flag, and the S6 rule gains a path without the
  error-mix check. Both are covered by scenario tests before release.
- Status becomes "accepted" when the first Prometheus PR merges.
