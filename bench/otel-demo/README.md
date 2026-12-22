# Bench: the OpenTelemetry Demo

The scenario suite only proves wasitus on incidents we staged in our own lab.
This bench runs it against the
[OpenTelemetry Demo](https://github.com/open-telemetry/opentelemetry-demo)
(release 3.1.0): a shop of about 15 services written by other people, with
feature flags that make its own code fail. It is the first source of the
[v0.3 real-incident scorecard](../../docs/SCORECARD.md).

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

Needs Docker with about 8 GB of memory for the runs and 12 GB for scoring
(SigNoz's ClickHouse runs out at 8 GB), jq and Ruby (for reading YAML).

```sh
git clone --branch 3.1.0 --depth 1 https://github.com/open-telemetry/opentelemetry-demo.git ../opentelemetry-demo
export OTEL_DEMO_DIR=$PWD/../opentelemetry-demo

bench/otel-demo/run.sh up       # lab SigNoz + the demo (shop on http://localhost:8070)
bench/otel-demo/run.sh flags    # 60 min baseline, then each flag twice: 10 min on, 20 min off (~7 h)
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

**Re-scored 3 Dec 2026** on the same data
([`results/pass1/rescore-adr0016/`](results/pass1/rescore-adr0016/)):
`main` at 484fbea has 0 correct and 0 wrong out of 12, and ADR-0016's incident start (PR #73) has
2 correct (payment-unreachable and ad-failure, with changes, at medium)
and 0 wrong.

**Two rows show no sign of their fault** (independent review of #64), so
they score the background noise, not wasitus on the flag:
product-catalog-failure's window (18:08–18:38) has no product-catalog
errors and no alert, and homepage-flood's has no traffic symptom at all. In
this setup `EXTERNAL / traffic` could not be reached. Pass 2 checks that
each flag takes effect before scoring it.

**The windows overlap.** The 15-minute lead equals the gap between runs, so
each window starts at the previous run's "off" flip, and the 60-minute
lookback reaches the two runs before. Every run read one change log with all
the flips, so in the with-changes reports the top change candidate was the
previous run's flag (payment-unreachable: "set paymentFailure to off",
0.72; catalog-lock-contention: "set adFailure to off", 0.79). That is the
bench's layout, not wasitus picking a wrong change. Pass 2 fixes it (below).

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
   verdict in every run. The start of an incident should probably be where
   errors rise, not the first error. This changes the verdict, so it needs
   a decision first ([docs/PLAN.md §5c](../../docs/PLAN.md)). A related
   message is wrong too: payment-failure says "no changes recorded in the
   lookback window" although its flip is in the log; it was dropped, not
   missing.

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
- **Not exactly reproducible from these scripts.** Runs 1–3 ran under an
  earlier `run.sh` (its first log line, "waiting 60m for a traffic
  baseline", differs); resume support was added before runs 4–6. The
  baseline lasted 63m47s, not 60m (16:29:51 to 17:33:38), most likely
  because the Mac slept: that run had no `caffeinate`. Not verified. The
  labels and config were written before the first flag, but they are
  committed together with the results, so the history cannot show that
  order. Pass 2 commits `expected.yaml` and `wasitus.yaml` first.

## Second pass

### Already changed (after the reviews of #64)

- **Each run's own flips only.** `score.sh` gives each run's with-changes
  config only that run's flips, so a window no longer sees the previous
  run's flag in the change log.
- **A blamed change must be this run's flag.** A verdict of `OUR_SIDE /
  change` that does not name the run's own flip scores `wrong-change`.
- **No change logged for an external cause.** A run labelled `EXTERNAL`
  (the homepage flood) gets an empty change log: a real customer surge has
  no change-log entry. In pass 1 the flip was logged as a load-generator
  change, so blaming it would have scored `wrong-side` although the log
  said so. The label is unchanged.
- **`run.sh` turns a flag off if stopped while it is on**, logs that, and
  refuses a flag or variant the flags file does not define. `reset` only
  touches flags with an `off` variant, and does not log (use it only with
  no run going).
- **`score.sh` runs on Linux too** (times shifted with Ruby, no `sed -i`),
  and stamps the commit the wasitus binary was built from (Go build info).
  The pass 1 binary reports `b771c7a`, with uncommitted changes in the
  working tree (the bench files).

### Changed for pass 2 (4 Dec 2026, before its first run)

1. **`productCatalogFailure` actually turns on.** The demo ships it with a
   targeting rule, `if product_id == OLJCESPC7Z then off else off`, and
   flagd reads the rule before `defaultVariant`, so in pass 1 `run.sh` never
   turned it on (the load generator does request that product). `set_flag`
   now sets the rule's matched branch too. No other bench flag has a rule.
2. **Each flag's symptom is checked before scoring.** Each run in
   `expected.yaml` names its `signal` (errors, latency or traffic of one
   service). `score.sh` compares the time the flag was on with the 15
   minutes before, by rules fixed in `score.sh` before the run; a run
   without its symptom is reported as **no signal** and not scored.
3. **No `agent` noise.** The load generator runs `locustfile_bench.py`: the
   demo's own locustfile without its `ask_agent` task, which failed about
   110 times per window in pass 1. Starting the agent instead would need its
   MCP, chatbot and LLM replay services in the same 8 GB Docker VM. Its
   Playwright browser user is off too: with every flag off it switched
   between working and stuck on "add to cart" timeouts, and frontend-proxy
   traffic between about 995 and 158 Server spans/min. In its place, 10 HTTP
   users (demo: 5), so a flag that fails 10% of ad requests clears the
   symptom check's floor of 10 errors.
4. **Higher memory limits** in `compose.bench.yaml` for the services that
   restarted in pass 1 (product-catalog, checkout) or ran above 85% of
   their limit at start-up (flagd, frontend-proxy, astronomy-db), and
   frontend. The demo's own files stay unchanged.
5. **Restarts recorded.** `run.sh flags` writes every container start to
   `out/starts.tsv`; `score.sh` marks a run **mixed** when a demo container
   started inside its window.
6. **Each flag twice, in a shuffled order.** `run.sh flags` writes
   `out/plan.tsv` once (the order and its seed: `REPEATS`, `SEED`) and
   follows it on resume. Each round runs every flag once, so a flag never
   follows itself. A run is named `ID.rN`. The with-changes config
   reads only the flips within a minute of that attempt.
7. **Both passes kept**: pass 2 goes to `results/pass2/`.
8. **Windows no longer start on the previous run's "off" flip.** The gap
   between runs is 20 minutes (pass 1: 15), so the 15-minute lead starts 5
   minutes after it and the previous fault's recovery tail stays out of the
   symptom check's "before" period. A with-changes verdict that blames this
   run's "off" flip instead of its "on" flip now scores `wrong-change`.
9. **Still to do: a start dry-run tool.** ADR-0016's dry run was a
   throwaway test (its output is in `results/pass1/dryrun-adr0016.txt`). It
   becomes a bench tool, not a unit test, as unit tests must not query
   SigNoz. It reads stored telemetry, so it can follow the run.

The labels and config (`expected.yaml`, `wasitus.yaml`) are committed on
their own before the run, so the history shows they came first.

Changes to wasitus itself that these runs suggest are listed in
[docs/PLAN.md §5c](../../docs/PLAN.md). They wait for the scorecard.

`run.sh` must not be edited while `run.sh flags` is running: bash reads a
script as it runs, so an edit can break the loop.

## Pass 2 results (run 4 Dec 2026, scored 5 Dec)

Files: [`results/pass2/`](results/pass2/) (`scorecard.md`, each run's JSON
report and configs, `run.log`, `plan.tsv` seed 7189, `starts.tsv`). wasitus
built from `f33bec8`. `starts.tsv` is empty: no demo container started
during the pass. Docker's `StartedAt` agrees, including after the sleep
below: every demo container last started at about 14:03Z, before the run
(flagd-ui was restarted by Docker at 04:26Z on 5 Dec, after the pass).

| config | correct | wrong | abstained (UNKNOWN) | no signal |
|---|---|---|---|---|
| with-changes | 4 | 0 | 7 | 1 |
| no-changes | 0 | 0 | 11 | 1 |

- **Correct, both rounds:** `payment-unreachable` and
  `product-catalog-failure`, each `OUR_SIDE / change` (medium) naming the
  run's own "on" flip, 2 to 10 seconds before the first symptom.
  `payment-unreachable.r1` also started early at first. It is correct only
  because ADR-0016 moved the start later, which caps it at medium.
- **No wrong verdicts.** Nothing blamed a provider, and no run blamed the
  wrong change.
- **No signal:** `ad-failure.r2` (8 errors while on, floor 10). Not scored.
- **Main reason for abstaining: incident start before the flag.** In
  `ad-failure.r1` and `payment-failure` r1/r2, wasitus started the incident
  7 to 10 minutes before the flag went on, at errors already happening
  in the window's lead. The flip then comes after the start and is "not
  considered as a cause". `catalog-lock-contention.r1` also started early.
- **Second reason: no error class reached 60%.** In both
  `catalog-lock-contention` runs, code was 52% and dependency 48%. So r1
  would have stayed UNKNOWN even with an on-time start. r2 started on time
  and ranked its own flip first (score 0.60), but stayed UNKNOWN.
- **`homepage-flood` (EXTERNAL / traffic): UNKNOWN in both rounds.** The
  traffic rose about 15 times. (r2's scorecard row says 24 times because
  its 15-minute lead includes about 5 minutes of the sleep gap below.) The
  verdict followed 15 or 16 background errors instead (top group: flagd
  stream timeouts, 6). wasitus does not yet blame an external traffic
  surge in this bench.
- **Without a change log nothing is decided**, as designed.

### Re-scored with ADR-0018 (5 Dec 2026)

The early starts above came from a background `flagd` timeout that each
demo service logs about every 10 minutes: a 1-to-3-error group whose
service had the share from the flag's own errors.
[ADR-0018](../../docs/adr/0018-group-burst-start.md) starts a group at its
first burst (5 errors within 5 minutes) instead of its first error (#86).
The same runs, labels, windows and change logs, scored with `cab4961`
([`results/pass2/rescore-adr0018/`](results/pass2/rescore-adr0018/)):

| config | correct | wrong | abstained (UNKNOWN) | no signal |
|---|---|---|---|---|
| with-changes | 7 (was 4) | 0 | 4 (was 7) | 1 |
| no-changes | 0 | 0 | 11 | 1 |

- **New correct ones:** `ad-failure.r1` and `payment-failure` r1/r2, each
  `OUR_SIDE / change` (medium, ADR-0016 rule 7 cap) naming the run's own
  "on" flip, 10 to 21 seconds before the first symptom.
- **Still UNKNOWN:** `catalog-lock-contention` r1/r2 (no error class reaches
  60%: code 52%, dependency 48%) and `homepage-flood` r1/r2 (external
  traffic).
- No verdict changed in the no-changes config, and none became wrong. The
  ADR's dry run (`results/pass2/dryrun-adr0018/`) predicted the same.

Notes on how the pass ran:

- **The Mac slept from 17:53 to 20:00Z** (lid closed on battery; caffeinate
  cannot stop clamshell sleep). All of round 1 had finished. Round 2 started
  at 20:09Z, so the hour before `homepage-flood.r2` is mostly missing
  telemetry: its window starts at 19:54, about 5 minutes before the wake. Keep
  the Mac on power with the lid open for a pass.
- **SigNoz ran out of memory while scoring in an 8 GB Docker VM.** The
  first three scorings each had one to three runs where ClickHouse refused a
  query (`(total) memory limit exceeded ... 6.97 GiB`), even with the demo
  stopped. wasitus still gave a verdict, the same as in the other scorings,
  but exited non-zero, so the run scored `error`. With Docker at 12 GB the
  scoring had no errors, and every verdict matched the earlier ones. The
  committed scorecard is that clean one.

### Re-scored with ADR-0019 (5 Dec 2026)

`homepage-flood` was `UNKNOWN` in every run. The SigNoz traffic query fills
gaps with zeros, so the days before the lab existed made a 7-day baseline
of 0, and the near-idle guard cancelled the flood's spike.
[ADR-0019](../../docs/adr/0019-traffic-baseline-and-surge-share.md) (#90)
makes three changes:
- it leaves out buckets in which no service had data, so a fresh lab falls
  back to the 2 hours before the window;
- an error class blocks a surge only if it rose above its pre-window rate;
- the services that spiked must carry at least half of the window's added
  requests.

The same runs, labels, windows and change logs, scored with `bce2269`
([`results/pass2/rescore-adr0019/`](results/pass2/rescore-adr0019/),
[`results/pass1/rescore-adr0019/`](results/pass1/rescore-adr0019/)):

| pass, config | correct | wrong | abstained (UNKNOWN) | no signal |
|---|---|---|---|---|
| pass 2, with-changes | 8 (was 7) | 0 | 3 (was 4) | 1 |
| pass 2, no-changes | 1 (was 0) | 0 | 10 (was 11) | 1 |
| pass 1, with-changes | 2 | 0 | 3 | 1 |
| pass 1, no-changes | 0 | 0 | 5 | 1 |

- **New correct ones:** `homepage-flood.r1`, both configs, `EXTERNAL /
  traffic` (medium: the baseline is the recent 2 hours, not 7 days).
  `frontend` (5.21x) and `frontend-proxy` (5.03x, from ADR-0019's dry run;
  the JSON gives only the strongest) spiked and carried 99.8% of the added
  requests.
- **Still UNKNOWN:**
  - `homepage-flood.r2`: the 2 hours before its window fall in the Mac's
    sleep (above), so `frontend` has no usable baseline.
  - Pass 1's `homepage-flood`: its flood was weak (1372 server spans a
    minute against 838 before), and 98% of its errors were the load
    generator's `agent` lookups.
- **Pass 1's verdicts are unchanged** since its ADR-0016 re-score
  (`results/pass1/rescore-adr0016/scorecard-0785a81.md`).
  `product-catalog-failure` now scores "no signal" instead of "abstained"
  because of pass 2's `score.sh` signal check (the flag never took effect),
  not because of ADR-0019. `payment-failure` is `UNKNOWN` because its start
  is early: the first symptom is 17:19, from the ongoing `agent`-lookup
  errors, and the flag went on at 17:33:38. The surge share only keeps it
  from going wrong. Without the share it was `EXTERNAL / traffic`, the
  wrong side. Every service had about doubled against a low baseline right
  after the lab started, and only `flagd` crossed 3x. The spiking services
  carried 19% of the added requests (from ADR-0019's dry run; an `UNKNOWN`
  verdict writes no share line).
- Both passes match the ADR's dry run (`results/pass2/dryrun-adr0019/`) row
  for row. The scoring had no errors (Docker at 12 GB).

## How the demo is connected

- `otelcol-config-extras.yml` is the demo collector's documented extension
  point: it also exports traces and logs to the lab's SigNoz and tags them
  `deployment.environment.name=otel-demo`.
- `compose.bench.yaml` joins the demo's collector to the lab's
  `signoz-network`.
- `alerts/otel-demo-error-rate.json` is the lab's error-rate rule for the
  demo's services, created by `demo/signoz/setup.sh` through
  `EXTRA_ALERT_RULES`.
