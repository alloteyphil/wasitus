# Staged incident scenarios

These are the test contract for the verdict engine. Each scenario can be staged in
the demo lab. CI does **not** replay captured lab API dumps: it replays
**synthetic** fixtures in `testdata/scenarios/<id>/scenario.json` (hand-authored
batches of spans, logs, alerts, and traffic shaped like the lab, including
multi-service error cascades). A release ships only if every scenario produces
its expected verdict.

## The lab

```
traffic-gen ─► storefront ─► orders-service ─► wallet-service ─► mockpay (EXTERNAL)
                                                                 fake payment provider,
                                                                 failure mode switchable
all services ──► OpenTelemetry ──► SigNoz (local)
"deploys"     ──► GitHub deployment records on a personal repo + changes file
```

`mockpay` failure modes: `healthy`, `outage` (503 / timeouts), `slow` (p99 > 5s),
`suspended` (402 `AccountSuspended`), `ratelimit` (429 after N calls/min),
`badcert` (serves an expired TLS certificate).

## Scenarios

| ID | Name | How it is staged | Expected verdict |
|---|---|---|---|
| S1 | Bad deploy | Deploy an orders-service version that faults every 5th order (~20%) | `OUR_SIDE / change` → that deploy |
| S2 | Provider outage | `mockpay` → `outage` | `EXTERNAL / dependency` → mockpay |
| S3 | Suspended account | `mockpay` → `suspended` | `EXTERNAL / account` |
| S4 | Rate limited | `mockpay` → `ratelimit`, traffic x3 | `EXTERNAL / limit` |
| S5 | Expired certificate | `mockpay` → `badcert` | `EXTERNAL / expiry` |
| S6 | Traffic surge | traffic x10, no faults | `EXTERNAL / traffic` |
| S7 | Red herring | Harmless deploy at T-5 min, then `mockpay` → `suspended` at T | `EXTERNAL / account` (must **not** blame the deploy) |
| S8 | Unclear | Small mixed errors across services, no change, no dominant class | `UNKNOWN` with top candidates |

### Through Prometheus only (no error messages, ADR-0012 and ADR-0013)

With `demo/wasitus.lab-prometheus.yaml` wasitus sees request counts, alerts
and mockpay's status page, but not what the errors said:

| ID | Expected verdict | Why |
|---|---|---|
| S2 | `EXTERNAL / dependency`, **medium** (low without probes, or after a recent deploy) | errors rose while mockpay's probe failed and the comparison stayed healthy; mockpay also declared a major outage |
| S6 | `EXTERNAL / traffic`, at most medium | requests 10x with a steady error rate |
| S5 | `EXTERNAL / expiry`, **low**, when `--to` reaches now | errors rose and the expiry check reads mockpay's certificate as expired now (ADR-0014); for a past window, `UNKNOWN` |
| S1, S3, S4, S7 | `UNKNOWN` | errors rose, but no declared incident and no messages to classify; mockpay never declares a suspended account or a rate limit |

With dependency probes (ADR-0015: a `blackbox_exporter` probing mockpay, plus a
healthy comparison probe, listed under `probes`), S2 on Prometheus reaches
`EXTERNAL / dependency` at **medium**: errors rose while mockpay's probe was
failing and the comparison stayed healthy. It stays **low** when a deploy (for
example from an earlier S1 or S7 run) came just before or during the rise, by design.
The lab runs this prober (`blackbox-exporter` in `demo/compose.yaml`, scraped
as described in `demo/prometheus/prometheus.yml`), and
`demo/wasitus.lab-prometheus.yaml` lists both probes. mockpay's probe fails
only in `outage` and `slow`. So S1 should show that a healthy probe adds
nothing, and S5 should stay `EXTERNAL / expiry`, because the probe is plain
HTTP (both hold by construction; neither has been run live with probes yet).

### Through logs only (no client spans, ADR-0024)

An error source that has only logs, such as Grafana Loki, cannot show which host
a failed call went to. `TestLogsOnlyScenarios` replays the scenario bundles with
every span removed:

| ID | Expected verdict | Why |
|---|---|---|
| S1 | `OUR_SIDE / change`, medium | the panic is in the logs; medium is the most logs can give |
| S2, also with S7's harmless deploy | `UNKNOWN` | the logs say `ServiceUnavailable` or "deadline exceeded" but not who was called, so the deploy must **not** be blamed |
| S3, S4, S5, S7 | the same side and cause, medium | the provider's own words are in the logs |
| S6, S8 | unchanged | they do not depend on error samples |

`TestScenariosFromLoki` runs S2 and S3 through the CLI from logs recorded from a
real Loki. S3 is `EXTERNAL / account`, medium. S2 is `EXTERNAL / dependency`,
medium, when `peer_field` names the log field that holds the provider, and
otherwise `UNKNOWN`. A harmless deploy just before changes neither.

Loki has no traffic, so S6 also needs Prometheus. With Loki alone, a surge of the
usual errors just after a harmless deploy is `UNKNOWN`: the deploy must **not**
be blamed for errors that were there before it (ADR-0026). A deploy that brings a
new error is still `OUR_SIDE / change`, medium (`TestSurgeFromLoki`).

### Status page and history notes

mockpay's status page (`/status/api/v2/incidents.json`) opens an incident for
`outage` (major), `slow` (minor) and `badcert` (major), and resolves it when
the mode changes. In the SigNoz runs it only adds an evidence line; it never
changes those verdicts.

S7 and S8 are the important ones. S7 proves the tool does not just blame the most
recent deploy. S8 proves it admits when it does not know.

S6 needs history. The traffic baseline prefers data at the same time of day on
at least 3 of the previous 7 days. Without that, it falls back to the 2 hours
just before the incident, if at least 1 hour of that has data
([ADR-0011](adr/0011-recent-traffic-baseline.md)). So on a fresh lab, let the
traffic generator run for an hour before `make scenario ID=S6`: the verdict is
`EXTERNAL / traffic` at **medium** confidence, with evidence saying the
baseline was the previous 2 hours. Staged sooner, it is `UNKNOWN` ("too little
history"). A lab that has run for 3+ days, or the offline fixture, uses the
daily baseline and can reach high confidence.

## Running and staging scenarios

Run the offline synthetic scenario suite (as CI does):

```
go test ./... -run TestScenario
go test ./... -run Scenario/S3
```

Stage a live incident in the local demo lab and run `wasitus` against it (this is
the source of truth for realism; keep the synthetic fixtures honest when live
behaviour changes):

```
make lab-up
make scenario ID=S3                  # stages the fault, waits, and resets
set -a && source demo/.env && set +a
go run ./cmd/wasitus timeline --config demo/wasitus.lab.yaml --from -15m --to now
```
