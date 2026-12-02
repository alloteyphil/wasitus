# Bench: the OpenTelemetry Demo

The scenario suite only proves wasitus on incidents we staged in our own lab.
This bench runs it against the
[OpenTelemetry Demo](https://github.com/open-telemetry/opentelemetry-demo)
(release 3.1.0): a shop of about 15 services written by other people, with
feature flags that make its own code fail. It is the first source of the
real-incident scorecard planned for v0.3.

No employer data is involved: everything runs on this machine (ADR-0002).

## What it measures

- `expected.yaml`: the right answer for each flag, written **before** any run
  from the flag's own description. Labels are never changed after a result.
- `wasitus.yaml`: the config the shop's team would write: their SigNoz, their
  feature-flag change log, and their own hosts.
- `score.sh` runs wasitus on each incident twice, with and without the flag
  flips in the change log, and scores every verdict as `correct`,
  `abstained` (UNKNOWN), `wrong-cause` (right side, wrong cause) or
  `wrong-side`.

Every flag in this first set is the shop's own fault except the homepage
flood, so it mostly tests that wasitus does **not** blame a provider for our
own failures. External causes come from other v0.3 sources (public
postmortems).

## Run it

Needs Docker with about 8 GB of memory, jq and Ruby (for reading YAML).

```sh
git clone --branch 3.1.0 --depth 1 https://github.com/open-telemetry/opentelemetry-demo.git ../opentelemetry-demo
export OTEL_DEMO_DIR=$PWD/../opentelemetry-demo

bench/otel-demo/run.sh up       # lab SigNoz + the demo (shop on http://localhost:8070)
bench/otel-demo/run.sh flags    # 60 min baseline, then each flag 10 min on, 15 min off (~3.5 h)
go build -o wasitus ./cmd/wasitus
set -a && source demo/.env && set +a
bench/otel-demo/score.sh        # writes out/scorecard.md
bench/otel-demo/run.sh down && make lab-down
```

`out/` is working output and is not committed. A finished pass is copied to
`results/pass<N>/` (without the empty `.stderr` files) and kept as scored.

`run.sh up` stops the lab's own services (storefront, mockpay, trafficgen,
Prometheus) so only the demo's traffic reaches SigNoz, and moves the demo's
front door from 8080 (SigNoz) to 8070. `run.sh reset` turns every flag off.

## First pass: results (2 Dec 2026)

Six flags, each 10 minutes on, scored at 20:04 UTC by wasitus built from
`main` at b771c7a. Kept in [`results/pass1/`](results/pass1/): the scorecard,
each verdict as JSON, the flag log and the configs used.

| run | expected | verdict (same with and without changes) | score |
|---|---|---|---|
| payment-failure | OUR_SIDE | UNKNOWN, low | abstained, mixed |
| payment-unreachable | OUR_SIDE | UNKNOWN, low | abstained |
| product-catalog-failure | OUR_SIDE | EXTERNAL / dependency, high | **wrong side** |
| ad-failure | OUR_SIDE | UNKNOWN, low | abstained, mixed |
| catalog-lock-contention | OUR_SIDE | UNKNOWN, low | abstained, mixed |
| homepage-flood | EXTERNAL / traffic | EXTERNAL / dependency, high | wrong cause |

**0 of 6 correct**; two wrong at high confidence. *Mixed* means a demo
service restarted on its own inside the run's window: payment-failure
(checkout 17:25, product-catalog 17:39), ad-failure (product-catalog 18:58),
catalog-lock-contention (checkout 19:16). Docker keeps only each container's
last start, so runs 2 and 3 were not checked for restarts.

Both findings come from one source of noise: the load generator calls the
demo's `agent`, which core mode does not run, about 110 failed calls per
window.

1. **Python errors hid the host (fixed in #63).** urllib3 writes
   `HTTPConnectionPool(host='agent', port=8080): Max retries exceeded`, with
   no URL. wasitus found no host, so although `agent` was in
   `internal_hosts`, these failed calls counted as a third party's and
   decided both wrong verdicts. With the fix, the same windows give
   `UNKNOWN`, low, all six, with 94–98% of errors read as code. The
   scorecard above is kept as scored.
2. **A flag flip during constant errors is never a candidate (open).** A
   change made after the incident's first symptom is dropped, so a
   responder's rollback is never blamed. With errors all the time, the
   "first symptom" is the start of the window, and every flag flip 15
   minutes later is dropped: with and without changes gave the same
   verdict in every run, and product-catalog-failure even named the
   previous run's flag. The start of an incident should probably be where
   errors rise, not the first error. This changes the verdict, so it needs
   a decision first ([docs/PLAN.md §5c](../../docs/PLAN.md)).

What went right: wasitus never blamed a provider for the shop's own
failures except through that one parsing bug.

### Notes from running it

- **The images must be pinned.** The demo's `.env` says `DEMO_VERSION=latest`
  even at the 3.1.0 tag, so newer images ran against the 3.1.0 compose files
  (the newest recommendation image failed its health check). `run.sh` pins
  `DEMO_VERSION=3.1.0`.
- **The baseline is noisy.** With no flag on, the error-rate alert fired and
  resolved on its own several times. flagd answers "Flag not found" all the
  time. product-catalog and checkout restarted on their own: product-catalog
  runs at about 86% of its 20 MiB limit, and its health check times out now
  and then (Docker did not report it as killed for memory). wasitus read the
  quiet hour (16:35–17:10 UTC) as `UNKNOWN`, low: 67% of errors were code
  and nothing had changed. That is the right answer: it did not blame a
  provider.
- **Restarts fall inside run windows.** In the first run (`paymentFailure`
  50%, 17:33–17:43 UTC), checkout restarted at 17:25, inside the window's
  lead, and product-catalog at 17:39, while the flag was on. Such runs
  are scored, but reported as **mixed**: their verdict rests on the flag
  and an unplanned failure together.
- **One config gap, fixed before the first flag.** The load generator also
  calls the demo's own AI agent (`agent`), which core mode does not start.
  It was missing from `internal_hosts`, so its errors counted as a third
  party. It was added at 17:15 UTC, before any flag ran (see the note in
  `wasitus.yaml`).

## Second pass: planned changes

The first pass runs as planned, noise included: real systems restart too.
A second pass then separates the noise from the flags:

1. **Fewer unplanned restarts.** `compose.bench.yaml` raises the memory
   limits of the services that restart on their own. The demo's limits suit a
   Kubernetes cluster, not an 8 GB Docker VM. The demo's own files stay
   unchanged.
2. **Restarts recorded automatically.** `score.sh` marks a run as mixed when a
   demo container restarted inside its window, instead of someone checking
   by hand.
3. **Each flag at least twice, in a shuffled order.** One run per flag lets a
   single noisy window decide the score. Two show whether a verdict
   repeats.
4. **Both passes are kept.** The difference between them shows what noise
   costs wasitus.

Changes to wasitus itself that these runs suggest are listed in
[docs/PLAN.md §5c](../../docs/PLAN.md). They wait for the scorecard.

`run.sh` must not be edited while `run.sh flags` is running: bash reads a
script as it runs, so an edit can break the loop.

## How the demo is connected

- `otelcol-config-extras.yml` is the demo collector's documented extension
  point: it also exports traces and logs to the lab's SigNoz and tags them
  `deployment.environment.name=otel-demo`.
- `compose.bench.yaml` joins the demo's collector to the lab's
  `signoz-network`.
- `alerts/otel-demo-error-rate.json` is the lab's error-rate rule for the
  demo's services, created by `demo/signoz/setup.sh` through
  `EXTRA_ALERT_RULES`.
