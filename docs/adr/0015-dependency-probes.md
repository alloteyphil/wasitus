# ADR-0015: Synthetic dependency probes

Date: 2 Dec 2026 · Status: accepted

Implementation notes: notes (blips, live results, no history, gaps) go in the
timeline's warnings, as the output has no separate notes section. Live probes
are not sent at all when the window does not reach now. A run ended by a gap
ends one step after its last failing step, moved back like any other. A run
whose first failing step has no sample in the 2 steps before it (the first
sample, or the first after a longer gap) is "already failing". When two runs start in
the deciding range without failing together, the earliest decides. Rule 3's
match is evidence only, so it keeps any run that overlaps the range. The
comparison probe is read from the run's start to its end (or the end of the
history). A change source that failed keeps rule 4 at low, since "no change
before or during the rise" is then unknown. Changes are ranked against the
end of the rise bucket once per service whose errors rose, keeping each
change's best score. Live probes run at the same time (at most 16 at once).
`probes.targets` must not be empty, and a live probe's URL (`live_url` is
checked even with `live` off) must be http or https without user info.
Review fixes (2 Dec 2026): a deciding run must start in the deciding range,
and changes inside the rise bucket count. Second review (2 Dec 2026), each
case of which gave `EXTERNAL / dependency` at medium on evidence that did
not support it: a failing stretch right after a gap of more than 2 steps
has an unknown start (R1); the rise must last two buckets (R2); the
deciding run must still be failing in the rise bucket (R3); any recorded
change in the hour before the end of the rise bucket keeps rule 4 at low,
whatever its score or service (R4); and so does having no change source
configured.

## Context

Status pages (ADR-0013) cover providers that publish one, and only for the
outages they choose to declare. Many providers in our markets have no status
page, or update it late. `docs/PLAN.md` adds "synthetic dependency probes" to
v0.2: a regular request to a provider's endpoint that records whether it
answered.

The ADR-0014 problem applies here too: wasitus runs **now**, but the question
is usually about **then**. There are two ways to get probe results, and they
answer different questions:

| Probe | Can tell | Cannot tell |
|---|---|---|
| History: a prober that ran during the window (Prometheus `blackbox_exporter`, whose `probe_success` series is 1 or 0 per probe) | whether the provider answered, minute by minute, *during the incident*, from the network the prober runs in | anything before the prober was set up; minutes the prober itself was down |
| Live: wasitus sends one request when it runs | whether the provider answers *now*, from the machine running wasitus | anything about the past; anything about the servers' network (a laptop on office Wi-Fi is not the payment service's network) |

A failed probe also does not always mean the provider is down. If our own
outbound network fails (NAT gateway, DNS, firewall, proxy), every probe fails
at the same time, and the cause is on our side. A single probe cannot tell
these two cases apart. A second probe that stayed healthy can.

Two limits from earlier ADRs apply. First, without error messages wasitus cannot
tell our bug from a provider failure using 5xx alone (ADR-0012). Second, with no
error samples, "first symptom" falls back to the first alert or the window
start (`symptomTargets` in `cmd/wasitus/analyze.go`). So a probe rule that
decides cannot rely on overlap with the first symptom alone.

## Decision

### Config

```yaml
probes:
  probe_label: instance        # default: blackbox_exporter's target label
  range: 2m                    # default 2m; at least twice the scrape interval
  targets:
    - provider: mockpay        # the name used in evidence (as in status_pages)
      target: https://api.mockpay.example/v1/ping
      hosts: [api.mockpay.example]   # optional; default: the target URL's host
      live: false              # optional: also probe once now (evidence only)
      live_url: ""             # optional; default: target (when the label is not a reachable URL)
    - provider: smsgw
      target: https://api.smsgw.example/health
```

- **Validation.** `probe_label` must match the existing label-name pattern
  (`labelPattern` in `internal/config`). Targets must not be empty or contain
  control characters, and provider/target pairs must not repeat. `range` must
  be a whole number of minutes, at least 1m. The probes config gets fuzz seeds like the rest of the
  config.
- **History source.** Probe history is read from `sources.prometheus`
  (ADR-0012), so it needs no new source or credential. Without a Prometheus
  source, only live probes run, and the timeline says so.
- **No discovery.** wasitus probes and queries only the targets listed, as
  with expiry checks.

### Reading history

- **Query.** One query per target, with a 1-minute step over the collection
  window (window plus lookback):
  `min by (<probe_label>) (min_over_time(probe_success{<probe_label>="<target>"}[<range>]))`.
  The target is written as a quoted PromQL string literal, so `"` or `\` in a
  URL cannot change the query. `min by` combines several probers or modules
  for one target, so a failure seen by any of them counts. Range queries use
  the existing chunking.
- **Step values.** Each step reads 0 (at least one probe failed in the range),
  1 (every probe passed), or no sample (no data). Because `range` is at least
  twice the scrape interval, normal scrape jitter does not leave empty steps.
- **Failure runs.** Failing steps are joined into a stretch, allowing gaps of
  up to 2 steps between them. A passing step ends the stretch, and so does a
  gap longer than 2 steps. Because each sample is seen by `range/step` steps
  (2 by default), one failed probe makes 2 failing steps. So a stretch is a
  **run** only when it has at least `range/step + 1` failing steps (3 by
  default), which means at least two failed probes. A shorter stretch is a
  blip: it is counted in a note but is not an event. A provider that fails
  half its probes still forms a run, because each range then contains a
  failure.
- **Run events.** Each run becomes one event: kind `external`, source
  `probe`, title `<provider> probe failing (<target>)`.
  - **Time:** the first failing step.
  - **End:** the first passing step after the run, moved back by
    `range - step` (1 minute by default). Without that, the range would make
    every run end late by that much. If the run is still open, there is no
    end.
  - **Unknown start:** if the first step of the query is already failing,
    or the first failing step comes right after a gap of more than 2 steps,
    the title says "already failing at <time>". A probe failing all along
    (a wrong URL) is otherwise split by a scrape gap into a run that seems
    to start after it; the gap is likely during an incident, when the same
    failure restarts Prometheus or the exporter.
- **Gaps are not failures.** A target with no samples in the collection
  window gets a warning ("no probe history for mockpay"), never the message
  "healthy". A target missing samples on more than 20% of its steps gets a
  warning too ("mockpay probe history has gaps; is `range` at least twice
  the scrape interval?"), because wasitus cannot read the scrape interval.
- **Failed queries.** A query that fails is a collector failure. The verdict
  input marks probe history as missing (`Missing.Probes`, like
  `Missing.StatusPages`), the evidence says "probe history could not be
  read", and that target counts as unknown, never as healthy. Like
  `Missing.StatusPages`, it does not cap confidence and is not part of
  `Missing.Any()`.

### Live probe

- **The request.** One `GET` to `live_url` (default `target`) per target with
  `live: true`. It does not follow redirects, sends no credentials, reads no
  body, and times out after 5 seconds.
- **The result.** Any HTTP answer below 500 counts as **reachable**, and the
  status code is shown, so an auth-protected health endpoint does not read as
  down. A 5xx answer, a timeout or no connection counts as **failed**.
- **When it is shown.** The result is a note, shown only when the window
  reaches now (ends at most 10 minutes before the run, as in ADR-0014):
  "mockpay probe from this machine now: failed (503)".
- **It never decides.** Live probes never become events and never change the
  verdict, so the verdict stays deterministic. Tests inject the HTTP client
  and the clock.

### Verdict

**Definitions:**
- **Rise:** the start of the earliest *rise bucket*. Traffic analysis today
  keeps only window-wide error rates, so it gains a per-service field,
  `FirstRiseBucket`. It is computed only for services that pass the
  existing `risingErrors` test (`rateComparable` floor, rate at least 5
  points over baseline). It is that service's first window bucket that,
  together with the bucket right after it, has a volume (the larger of its
  requests and its expected requests, as in `rateComparable`) of at least
  10 and an error rate at least 5 points over that service's own
  `BaselineErrorRate`. The rise must last two buckets: a single noisy
  bucket (2 errors in 20 requests during a short provider blip) would
  otherwise become the rise and hide a later, real one, with the change
  that caused it. A rise only in the window's last bucket is therefore not
  seen yet. The rise is the earliest of these
  across services. A nearly idle service cannot set it: it fails the volume
  floor, both for the window and for the bucket.
- **Deciding range:** where a probe failure must fall to be counted.
  - Without an error source: from 5 minutes before the rise to the end of
    the rise bucket.
  - With error samples: from 5 minutes before the first symptom to 15
    minutes after it.
- **Several providers fail together:** the probes of two or more providers
  each have a failure run that starts in the deciding range (as in rule 4)
  and overlaps the same 5-minute bucket. Unrelated failures later in the
  window do not count, and neither does a probe that was failing long
  before.
- **Healthy comparison probe:** another provider's probe whose steps during
  the deciding run are present for at least 80% of the run and all read 1.

**Rules:**
1. **Evidence on every verdict.** Every verdict lists failure runs that
   overlap the window from 5 minutes before the first symptom to the
   window's end.
   Probe times come from a machine, so the allowance is shorter than the 15
   minutes for status pages. Example: "mockpay probe failed from 10:31 to
   10:52".
2. **Several providers failing together.** The evidence says "probes to
   several providers failed together; check our outbound network", and
   probes decide nothing:
   - With error samples, an `EXTERNAL / dependency` verdict is capped at
     **low**, because failing outbound calls look like dependency errors.
   - Without an error source, rule 4 does not apply. The status-page rule
     (ADR-0013 rule 3) still may, since it is independent of our network.
     Otherwise the verdict is `UNKNOWN`.
   - Two providers in one cloud region that fail together for that reason
     also end here. That is conservative on purpose.
3. **With error samples.** When the verdict is already `EXTERNAL /
   dependency` and the failing probe's provider matches the failing peer
   (`hosts`, as in ADR-0013), the evidence says so. Confidence is unchanged:
   the class rules already decided.
4. **Without an error source** (Prometheus only). The verdict is `EXTERNAL /
   dependency` when all of these hold:
   - there is a rise;
   - one provider's failure run **starts** in the deciding range, at a known
     time. A run that starts later in the window does not count, so a
     provider blip after our own deploy broke things is only evidence. A
     run that started earlier, or that was already failing when the
     history began, does not count either: a permanently broken probe (a
     wrong URL) or an unrelated long outage would otherwise be blamed for
     any later rise. Such runs stay evidence (rule 1).
   - that run is still failing during the rise bucket. A provider that
     recovered before our errors rose cannot have caused them.

   Confidence is:
   - **medium** when a healthy comparison probe exists, a change source is
     configured and was read, and no recorded change of any service, whatever
     its score, falls in the hour before the end of the rise bucket. A
     score threshold is not enough: the ranking gives a change to another
     service than the one whose errors rose no same-service weight, so a
     deploy of a backend five minutes before the rise of its caller scored
     below `MinChangeScore`, and the probe alone cannot tell the provider's
     failure from ours. For this check, changes are ranked against the end of the rise
     bucket, not the first symptom. Today's ranking drops changes made
     after the first symptom, and with no alert the first symptom is the
     window start, so a deploy just before the rise would otherwise never be
     seen; and the rise is known only to its bucket, so a deploy inside the
     rise bucket may have caused it too;
   - **low** otherwise: no comparison, a comparison with gaps or failed
     queries, no change source configured or one that failed, or a
     recorded change in the hour before the end of the rise bucket. When such a
     change is the reason for low, the evidence names it ("deploy
     orders-service v1.4.0 at 10:00 came before or during the rise"), even
     if the first-symptom ranking shows no changes.
5. **Order without an error source.** Surge, then expiry (ADR-0014), then
   rule 4, then the status page (ADR-0013 rule 3), then `UNKNOWN`. Expiry
   comes before rule 4 because an HTTPS probe also fails on an expired
   certificate. When the window reaches now and the certificate is listed
   under `expiry`, the verdict is still `EXTERNAL / expiry`. For a past
   window the expiry check cannot decide (ADR-0014), so a probe failing on a
   certificate gives `dependency`. blackbox_exporter's
   `probe_ssl_earliest_cert_expiry` could separate the two later; that is
   out of scope here. When rule 4 and a status-page incident both apply,
   rule 4 decides and the status page adds an evidence line.
6. **Never from a probe:** account, limit and expiry causes.

### Lab

- **mockpay's probe endpoint.** mockpay gets `GET /v1/ping` on its HTTP port
  (8090): 503 in `outage`, a 6-second delay in `slow` (the existing
  `MOCKPAY_SLOW_DELAY`), 200 otherwise, including `badcert`, `suspended`
  and `ratelimit`. `/healthz` stays healthy in every mode, so that Docker's
  health check keeps working.
- **The prober.** The compose file adds `prom/blackbox-exporter` (pinned
  version) next to the existing Prometheus service. Its HTTP module times out
  after 4 seconds, below mockpay's slow delay. The scrape timeout is 10
  seconds, so a slow provider shows as a failure, not a gap.
- **Scrape config.** Prometheus gets a blackbox `scrape_configs` job with the
  standard relabelling (`__param_target` to `instance`). The `instance` label
  then equals the probed URL, and wasitus's default `probe_label` works.
- **What it probes.** It probes `http://mockpay:8090/v1/ping` (provider
  `mockpay`) and, as the comparison, Prometheus's own `/-/healthy` (provider
  `lab-control`). The lab comparison runs inside
  the Docker network, so it never tests an outbound path. In real setups the
  comparison must be an external host reached over the same outbound path
  (the README says so).
- **Lab config.** `wasitus.lab-prometheus.yaml` lists both probes without
  `live`, because the in-Docker URLs do not resolve from the host.
- **Expected results.**
  - S2 (provider outage) on Prometheus reaches `EXTERNAL / dependency` at
    **medium**, provided no deploy from an earlier S1 or S7 run is in
    `demo/scenarios/changes.yaml` within the lookback (otherwise low, by
    design). The scenario's instructions say so.
  - S1 (bad deploy) shows that a healthy probe adds nothing.
  - S5 (`badcert`) stays `EXTERNAL / expiry`, because the probe is plain
    HTTP.

The implementation updates `docs/SCENARIOS.md` (S2 on Prometheus becomes
medium) and the header comment of `demo/wasitus.lab-prometheus.yaml`.

## Consequences

- Provider outages can be detected with no status page and no SigNoz, using a
  prober many Prometheus setups already run.
- One new deciding rule (4), one guard (2) that can lower a verdict, and an
  explicit rule order. Everything else adds evidence only.
- Rule 4 decides only when a probe failure lines up with the error rise, and
  it reaches medium only with a healthy comparison and no likely change
  first. 5xx alone still cannot separate our bug from a provider failure
  (ADR-0012); a probe that was failing at that moment, while another provider
  answered, is the extra fact that justifies medium.
- A verdict from probes is only as good as the prober's network position.
  Rule 2 and the medium/low split make an outbound-network failure visible
  instead of blaming a provider.
- Teams without `blackbox_exporter` get only live probes, which can never
  explain a past incident. The README says this directly.
- Considered and rejected: wasitus running its own prober in the background.
  That would need a long-running process and stored state, against ADR-0003
  (read-only, local-first, run on demand).
- No new Go dependency: history uses the existing Prometheus client, and live
  probes use `net/http`.
