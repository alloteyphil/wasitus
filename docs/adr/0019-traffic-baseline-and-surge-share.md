# ADR-0019: Unobserved traffic is no data, and a surge must carry the growth

Date: 5 Dec 2026 · Status: accepted (5 Dec 2026, #89, after one review
round; implemented in the pull request that follows it)

Implementation notes: decision 1 lives in the SigNoz collector, which
already promises (`collector.TrafficSource`) to leave out buckets with no
data; no source property was needed. Decision 3 also applies to the surge
without an error source (traffic only), which reads the same per-service
results. The "no traffic data" note is a run warning.

## Context

Bench pass 2 has one flag that should be `EXTERNAL / traffic`:
`loadGeneratorFloodHomepage` (homepage-flood). Its four scored runs are all
`UNKNOWN` today (`results/pass2/rescore-adr0018`). A replay of
homepage-flood.r1's evidence bundle (window 16:48:29 to 17:18:29 UTC on
4 Dec, lookback 60 minutes) shows three things in the way.

1. **Zero traffic where nothing was observed.** The SigNoz traffic query
   asks for `fillGaps` (`internal/collector/signoz/traffic.go`). Every
   bucket with no spans then comes back as 0 requests. The lab has run since
   2 Dec, so the 7-day same-time-of-day baseline is mostly days before the
   lab existed: a median of 0. The near-idle guard in
   `cmd/wasitus/analyze.go` (`minSpikeExpectedPerBucket`, 10 expected
   requests per bucket) then cancels the spike on `frontend`: "42587x …
   (ignored: under 10 expected requests per bucket)". `internal/traffic`
   already says what a missing bucket means ("no data, not zero requests";
   a collector must send zero buckets only for quiet periods it observed),
   and with no daily data it falls back to the median of the 2 hours before
   the window (the recent baseline). The zeros stop it from doing so.
2. **The error mix check reads shares only.** With a recent baseline the
   flood is a spike: `frontend` 5.21x (48422 requests against 9300
   expected), `frontend-proxy` 5.03x. Rule 1 then needs the error mix to be
   stable (`MixTolerance`, 15 points). The lookback held 1054 errors (code
   688, dependency 366: code 65%); the window held 16 (code 13: 81%). Code
   rose 16 points, so the mix "changed", and the run is `UNKNOWN`. Yet the
   window had 13 code errors in 30 minutes against 344 expected at the
   lookback's rate: code errors fell. The flood added traffic, not a new
   failure mode.
3. **A spike anywhere is taken as the surge.** With 1 and 2 fixed,
   pass 1's payment-failure run (2 Dec 17:18:38 to 17:48:38 UTC) became
   `EXTERNAL / traffic` (medium): **wrong side**. Its recent baseline sits
   just after the lab started, when traffic was low, so every service was
   about 2x (`frontend` 1.92x, `frontend-proxy` 1.99x, `product-catalog`
   2.05x). Only `flagd` (5.11x, 9966 against 1950), `quote` (4.29x) and
   `shipping` (3.29x) crossed 3x, and the strongest of those, `flagd`, an
   internal service, was picked as the surge. The payment error rate rose
   from 0% to 11%, but `payment` had 62 requests in 30 minutes, too few for
   the error-rate check (`rateComparable`), so nothing stopped it.

Found from evidence bundles (ADR-0017) replayed with debug output; bundles
and patch were made with main at `fd44d8c`.

## Options

### For 1 (zeros)

**A. Turn off `fillGaps`.** *Rejected*: SigNoz would then also leave out a
real zero, a bucket where one service had no requests while others had
spans. That is a quiet period the source observed, and `internal/traffic`
needs it as a zero.

**B. For a source that fills gaps, treat a bucket as unobserved when no
service had any request or error in it, and drop it for every service.**
*Chosen.* A bucket with spans from any service shows the source was
receiving data; there a service's 0 is a real 0. Only a gap-filling source
(SigNoz) needs it: its zeros cannot be told from a quiet period. Prometheus
fills no gaps, so an all-zero bucket there is an observed quiet period (a
small app at night) and is kept; dropping it would change that source's
daily baselines (review of #89).

### For 2 (mix)

**C. Raise `MixTolerance`.** *Rejected*: a new class (S4, rate limits)
must still fail the check; a wider tolerance only moves the edge.

**D. Skip the mix check when the window has few errors.** *Rejected*: the
number is arbitrary, and a few errors of a new class is exactly the signal
S4 looks for.

**E. A class counts as changed only if it rose: its share grew by more
than `MixTolerance` and its window count is above its baseline count scaled
to the window's length** (`baseline × window / lookback`). *Chosen.* A
class whose share grew only because others fell no longer fails. A class
that is new in the window fails exactly as today: always when the lookback
had no errors, otherwise when its share is above 15 points (its count is
always above a scaled 0). So S4 is kept as it is now, no stronger: 1 new
error among 16 (6%) is still "stable", today and with this rule. Making a
new class fail at any share is a separate change with its own dry run.

**K. Compare against a robust baseline rate**: a class's median count per
10-minute slice of the lookback (ADR-0016's slices) × the window's slice
count, not its total × scale. *Deferred* (review of #89): one earlier fault
inside the hour raises the total far more than the median, which is the
risk under decision 2 below. It needs its own dry run.

### For 3 (which spike is a surge)

**F. Only the busiest service may be the surge.** *Rejected*: busiest by
expected requests is `flagd` in homepage-flood.r1 (10959 against
`frontend`'s 9300), which did not spike; busiest by window requests works
here but only because a surge makes its service the busiest, and a surge on
one API next to a larger idle frontend would be missed.

**G. Name the entry services in the config.** *Rejected for now*: every
user must keep a list, and a missing entry silently turns surges off.

**H. Require a steady recent baseline.** *Deferred*: it targets the
cause here (a ramp after the lab started) but needs its own measure of
steadiness and does not help when the 7-day baseline is in use.

**I. The services that spiked must carry at least half of the window's
added requests**: over every service, added = Σ max(0, window − expected),
and the spiking services' share of it must be 50% or more. *Chosen.* A real
surge is where the extra traffic is; a downstream service that crossed 3x
while everything doubled is not. It needs no per-user list and no new
config. It counts every service's added requests, internal calls
included, so it is biased against a surge that fans out (see Risks).

**J. Count added requests at entry points only**: root server spans,
whose parent is not a span of another of our services. *Deferred* (review
of #89): this is G without a config list and fixes both fan-out (a deep
call graph adds downstream requests) and fan-in (`flagd`, called by every
service) on principle. It needs a new query (root spans per service) and
its own dry run.

## Decision

1. **Unobserved buckets** (option B). For a traffic source that fills
   gaps (a property of the source; today only SigNoz), a bucket start at
   which no service has a request or an error is removed from every
   service's window and baseline buckets before traffic is analysed.
   `internal/traffic` then treats it as no data, as it already documents.
   Its daily coverage and recent fallback are unchanged. If every window
   bucket is unobserved (telemetry lost, or nothing at all received),
   there is no traffic result and the evidence says "no traffic data in
   the window", not that traffic was quiet: wasitus cannot tell telemetry
   loss from a total outage.
2. **Mix by growth** (option E). `errorMixStable` passes unless some
   class in the window has a share rise above `MixTolerance` **and** a
   count above its baseline count × (window length / lookback). With no
   baseline errors any window class fails, as today; a new class among
   baseline errors fails only above 15 points of share, as today. It is
   never stricter than today's check. The evidence line
   changes from "error mix stayed within 15% of baseline" to say no class
   rose above its baseline rate. When the window has no errors the check
   passes, as today.
3. **Surge share** (option I). Rule 1 also needs the spiking services
   to carry at least **50%** of the window's added requests, counted over
   `ServiceTraffic`. With no per-service results, or no added requests,
   the check passes (today's behaviour). The evidence line gives the share
   ("frontend, frontend-proxy carried 99.8% of the added requests").
4. Rule 1 is otherwise unchanged: spike, mix, error rates steady
   (`SurgeMaxErrorRateIncrease`), and a recent baseline still caps the
   verdict at medium.

Why 50%: it is a majority, the least share at which the spiking services
are where most of the extra traffic went. The bench does not pin it: any
value from about 20% to 99% gives the same results (99.8% and 19%). A
constant in `verdict.Config` like `MixTolerance`.

## Consequences

- **Dry run** (5 Dec 2026, patched build `results/pass2/dryrun-adr0019/
  adr0019.patch` on `fd44d8c`, not applied; it also prints debug lines;
  scorecards next to it):

  | | today | with this ADR |
  |---|---|---|
  | pass 2, with changes | 7 correct / 4 abstained / 0 wrong | 8 / 3 / 0 |
  | pass 2, no change log | 0 / 11 / 0 | 1 / 10 / 0 |
  | pass 1 | 2 correct / 0 wrong | unchanged |

  - New: homepage-flood.r1, both configs, `EXTERNAL / traffic` (medium,
    recent baseline). Its spiking services carried 99.8% of added requests
    (58671 of 58760).
  - pass 1 payment-failure stays `UNKNOWN`: its spiking services carried
    19% (8526 of 45094). Without decision 3 it is `EXTERNAL / traffic`, the
    wrong side, in both configs (first dry run).
  - Still `UNKNOWN`: homepage-flood.r2, whose 2 hours before the window
    fall in the Mac's sleep (4 Dec 17:53 to 20:00 UTC), so `frontend` has
    no usable baseline; and pass 1 homepage-flood, whose flood was weak
    (1372 server spans a minute against 838 before) and whose errors were
    98% the load generator's `agent` lookups.
  - pass 1's "today" scorecard was re-scored on main `fb9ae33` (the same
    code as `fd44d8c`; #88 removed only an editor folder) so both columns
    share a base; its rows match the patched build's exactly.
  - The bench's traffic source is SigNoz only, so limiting decision 1 to
    gap-filled sources does not change the dry run.
  - `go test ./...` passes unchanged with the patch, S1 to S8 included.
- **Risks.**
  - **A fault in the lookback hides a new class's rise** (decision 2).
    Pass 1's runs are 30 minutes apart, so payment-failure's lookback held
    the previous run's code errors (633), and the window's 230 were "below
    the baseline rate". Decision 3 stopped that run, by chance. The same
    holds for any incident that follows another within the lookback.
    Option K is the mitigation.
  - **A surge into a deep call graph** (decision 3): an edge surge whose
    requests fan out adds requests to many downstream services, each under
    3x. Together they can outweigh the edge's own increase, the share
    falls under 50%, and a real surge abstains. homepage-flood passes only
    because its downstream barely grew. Option J is the fix.
  - **A surge spread thin**: if extra traffic lands on many services each
    under 3x, decision 3 does not help and the run stays `UNKNOWN`, as
    today.
  - **A surge on one small service while others grow for another
    reason** (a deploy, a cron) fails decision 3 and abstains. That is
    under-calling, the safe side.
  - **Unobserved means no service at all.** A source that drops one
    service's data while others flow still reports that service as 0; the
    near-idle guard covers the common case.
- **Tests with the implementation:**
  - gap-filled source: buckets with no data from any service in the 7-day
    baseline → recent baseline used, spike kept;
  - a bucket where one service has 0 and another has traffic stays a 0;
  - Prometheus (no gap fill): an all-zero bucket is kept;
  - every window bucket unobserved → no spike, "no traffic data" reason;
  - mix: share up 16 points with count below the scaled baseline → stable;
    a new class with no baseline errors → unstable; a new class at a small
    share (1 of 16) among baseline errors → stable, as today; scale 0 or
    NaN → unstable;
  - mix: an earlier fault in the lookback and a new rise of the same
    class in the window: pin today's result (stable), to change with K;
  - surge share: 99.8% → surge; 19% → no surge; no `ServiceTraffic` →
    unchanged; 50% exactly → surge;
  - fan-out surge: edge 4x, downstream services 2.5x each adding more in
    total → no surge (documents the limit);
  - fuzz `ErrorMixStableGrowth` with the existing mix seeds, with the
    invariant: for any scale above 0, whenever `ErrorMixStable` passes, it passes too;
  - the dry run's debug output (environment variable, stderr) is not
    shipped;
  - replay fixtures from the two bench bundles (scrubbed) for
    homepage-flood.r1 and pass 1 payment-failure;
  - invariant: more added requests on a service that did not spike never
    turn a non-surge into a surge; decision 3 only ever removes a surge
    that decisions 1 and 2 allow.
- After merge, pass 1 and pass 2 are re-scored with the same labels,
  windows and change logs, and reported next to their scorecards.

## Review

First draft (5 Dec 2026) reviewed in #89: APPROVE WITH CHANGES. The
diagnosis and dry run were confirmed. Changes made: decision 1 limited
to gap-filled sources, with the no-data window case stated; the claim that
a new class always fails corrected (it fails as today, never more often),
with tests for it; the 50% stated as a majority the bench does not pin;
the fan-out bias named as a risk with a fixture, and options J (entry
points only) and K (median rate per slice) listed as deferred; pass 1's
"today" re-scored on main.
