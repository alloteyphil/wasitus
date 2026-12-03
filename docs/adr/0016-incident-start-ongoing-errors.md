# ADR-0016: The incident starts at new errors, not ongoing ones

Date: 2 Dec 2026 · Status: accepted (2 Dec 2026, after the pass 1 dry run;
rule 0 clarified 3 Dec 2026; implemented 3 Dec 2026)

## Context

A change made after the incident began cannot be its cause: a responder's
rollback or hotfix must never be blamed. So `rankChanges` drops every change
made after the **incident start**, and `FirstSymptom` reports the same
instant. Today `symptomTargets` takes, across **all** services, the
earliest of:

- every symptom event in the window: alerts that **fired**, alerts that
  **resolved**, and other symptom events, and
- the first error of each error group, for services with at least 10% of
  the window's errors.

Errors that were already happening before the window, such as a client
calling a service that is not running or a noisy retry, have a first error
at the window's first minute. They set the incident start there, every
change made later is dropped, and a code incident with a recorded change
becomes `UNKNOWN`.

Evidence: OpenTelemetry Demo bench, pass 1 (`bench/otel-demo/results/pass1`).
The load generator's failed calls to `agent` ran all day. In every run the
flag flip was dropped, and with and without the change log gave the same
verdict. Three mechanisms combined:

1. **Ongoing errors.** In payment-failure (window 17:18–17:48 UTC), the flag
   flipped at 17:33:38 and the checkout and payment alerts fired at 17:37:06,
   but the start used was 17:18:38.
2. **Resolved alerts.** In payment-unreachable, the previous run's alerts
   *resolved* at 17:50:06, before the 17:58:38 flip, and set the start.
3. **Noise in the share.** In payment-failure, payment had 17 and checkout 15
   of 248 errors. Both are below 10% (24.8) because the load generator's 101
   count in the total, so the flag's own service never counted as a symptom.

#65 made the evidence say that changes were left out; this ADR is about which
ones are.

## Options

**A. Each service's own start.** Drop a change only if it came after the
first symptom of the service being ranked. *Rejected:* a rollback of service
X, made after X failed, would be blamed for a later cascade in Y.

**B. The error-rate rise.** Take the start from the first sustained rise
bucket per service (`traffic.FirstRiseBucket`, as ADR-0015 rule 4 does).
*Deferred:* it needs per-service error rates from a traffic source, and it
knows the start only to a 5-minute bucket.

**C. Ignore ongoing error groups (chosen, with the guards below).** A group
that was happening continuously, at about the same rate, through the
lookback is background. It still counts in the error mix and
classification. It no longer sets the incident start or counts in the
symptom share.

**D. Alerts only.** *Rejected:* alerts fire on background noise too, and
many teams have no alert on the failing service.

**E. Background means "also there on previous days".** Compare with the same
hour on earlier days (the traffic check's `BaselineDays`). This is the
strongest guard against an incident older than the lookback. *Not now:*
it needs an error query per earlier day, and it never applies to a fresh
deployment or the bench (the demo did not run the day before). It can be
added later as an extra condition.

## Decision

0. **Only fired alerts set a start.** A `RESOLVED` alert is the end of
   something, never a symptom start. This applies whether or not any group
   is ongoing. Among symptom events, only those with the attribute `state`
   equal to `firing` set a start. Events with `state` `resolved` or
   `nodata`, or with no `state` at all (such as the per-service error
   summaries, "N error span(s)"), do not: they stay on the timeline, but
   errors set a start only through the error groups, so the 10% share, the
   5-error minimum and the ongoing test (rules 2–3) cannot be bypassed.
   The rule 0 start is the **later** of the start before this ADR and the
   start from fired alerts and error groups alone, so rule 0 never moves
   the start earlier. This also covers no target being left (the start
   before this ADR is used; that is the window's start only when the window
   had no events at all, as today) and an unattributed alert left alone
   once the service-attributed events it hid are gone. That is the only
   place a resolved alert or a summary still counts.
1. **Baseline error groups.** When there is an error source and a lookback
   of at least 30 minutes, fetch the lookback's error samples **always**,
   not only on a traffic spike as today. That is one more error query when
   there is no spike. Group them as the window is grouped
   (`fingerprint.Group`: class, service, normalised message), keeping counts
   per 10-minute slice and per 5-minute bucket.
2. **Ongoing group.** A window error group is ongoing only if:
   - its signature appears in **every** 10-minute slice of the lookback,
     with at least 2 errors in each (continuity, not just "seen twice"); and
   - no alert for its service is firing at the window's start (fired in the
     lookback with no later resolve). If one is, the incident is already
     under way.
3. **Incident start.** An ongoing group's symptom start is the start of the
   first 5-minute bucket of the window (whole buckets, counted from the
   window's start) in which its count exceeds **twice** its mean baseline
   count per 5 minutes: a change can make background errors worse, and
   that is a symptom from then on. If no bucket does, it sets no
   start, and it is left out of the total that the 10% symptom share is
   taken of. With noise gone from that total, 10% can be a handful of
   errors, so a service also needs **at least 5** window errors (from
   groups that are not ongoing) for its first error to count. Fired alerts
   still set a start. Everything else stays as it is: the earliest start
   across services, and changes after it dropped.
4. **Never earlier.** The start is never earlier than the start rule 0
   alone gives. If rules 2 and 3 give an earlier one (a service that only
   the smaller total let in, or no target left at all), the rule 0 start
   is used. So this ADR can only move the start later, and if every group is
   ongoing and no alert fired, the start is the same as with rule 0
   alone.
5. **Off** when the baseline errors failed to load (`Missing.BaselineErrors`)
   or were not fetched, or the lookback is under 30 minutes. Nothing is
   ongoing then.
6. **One start.** `FirstSymptom` uses the same start, so the evidence line
   from #65 and the probe evidence (ADR-0015) agree with the ranking.
7. **Capped and visible.** A change that is a candidate **only** because
   the start moved later (it would have been dropped under the start
   before this ADR, whether rule 0 or ongoing groups moved it) can raise a
   verdict to **medium** at most, never high. The evidence says so: "N
   error groups were already happening through the lookback and do not set
   the incident start (start used: T UTC)", or that a resolved or no-data
   alert, or an error summary, was not used as the start.

## Consequences

- The start can only move **later** (rule 4 makes that hold by
  construction), so more changes can be candidates.
  Rule 2's continuity test keeps a late window from hiding the real start.
  In the reviewer's case (deploy 08:00, window from 08:45, rollback 08:55
  creating a new group), the deploy's errors are missing from the
  07:45–07:55 slice, so they are not ongoing, and the rollback stays
  dropped.
- **Remaining risk:** an incident older than the whole lookback looks like
  background. A rollback that then creates a new group can be blamed, where
  today the verdict is `UNKNOWN`. Bounds on this:
  - change blame applies only when code errors dominate (a provider outage
    stays a dependency verdict);
  - such a verdict is capped at medium (rule 7) and the evidence names the
    left-out groups;
  - option E would close it.

  Rule 2's alert check has the same blind spot: an alert that fired
  before the lookback, and is still firing, is not seen, so it cannot keep
  a group from counting as ongoing.
- Verdicts change, so the rules in docs/PLAN.md §5c apply, in this order:
  1. **A dry run on pass 1 before any verdict code.** Done; see "Dry run"
     below.
  2. **Invariant tests:** the start is never earlier than the start before
     this ADR, nor than the start with rule 0 alone, and equals the rule 0
     start when no group is ongoing.
  3. **Fixtures:**
     - a late window with a rollback (must stay dropped);
     - a resolved alert before the flip;
     - noise that hides the flag's service from the share;
     - a one-error summary inside the window from a service under the
       share (catalog-lock-contention): it must not set a start;
     - only resolved alerts and summaries in the window: the start is the
       one before this ADR, not the window's start;
     - an unattributed fired alert before a service's summary: the start
       stays the one before this ADR (the summary's), not the alert's.
  4. Scenario contracts S1–S8 keep passing.
  5. Pass 1 is re-scored with the same labels, windows and per-run change
     logs, and reported next to the original scorecard.
- **How long pass 1's data lasts.** The lab's SigNoz keeps traces for 360
  hours (its TTL setting, read on 2 Dec 2026), so pass 1's traces last until
  about 17 Dec 2026, 16:30 UTC. Logs report no TTL (`-1`), so no date can
  be given for them. The 15 days in `demo/compose.yaml` is Prometheus's.
- An error that a change made only slightly worse (under twice) is still
  background, so that change can stay `UNKNOWN`: an abstention rather than
  a wrong blame.

## Review

First review (2 Dec 2026, CHANGES NEEDED) found:
- two wrong code claims: baseline samples are fetched only on a spike, and
  resolved alerts set the start;
- "both halves" let a group that began 59 minutes before the window count as
  ongoing;
- the noise also hid the flag's service from the symptom share.

Its guards are in rules 0–3, 5 and 7, and option E is its suggestion. Its
open-question answers: require continuity (rule 2); fired alerts set the
start, resolved ones never (rule 0).

Second review (2 Dec 2026, APPROVE as proposed) asked for three
clarifications, added on acceptance: whole 5-minute buckets counted from the
window's start (rule 3); the medium cap also covers a start moved by rule 0
(rule 7); and an alert that fired before the lookback is not seen by rule
2's alert check (Remaining risk).

Review of the acceptance (2 Dec 2026, CHANGES NEEDED, docs only) found the
dry run faithful but the start moving earlier in homepage-flood (see Dry
run). Rule 4 and the 5-error minimum in rule 3 fix that; the dry run's raw
output is now kept with the pass 1 results.

Clarification of rule 0 (3 Dec 2026, before implementation). The SigNoz
collector also emits one symptom event per failing service, dated at its
first error span, and `symptomTargets` lets every symptom event in the
window set a start. That route skips the share, the 5-error minimum and the
ongoing test. It changed no start in pass 1: collectors read the window plus
the lookback (`timeline.go`, `win.WithLookback`), so each summary is dated
at the service's first error since 60 minutes before the window. In pass 1
all but one summary fell before the window and were ignored. The exception
is catalog-lock-contention: product-catalog's "1 error span (Product Not
Found)" at 19:16:51. Its only error group was 0.3% of the window's errors,
so it was a target only through the summary (the dry run lists it). It was
not the earliest target (a checkout alert fired at 19:01:06), so the dry
run's starts and kept/dropped flips stand. The route matters for a service
whose errors begin inside the window (a stray error or two can set the
start, as here) and with a lookback shorter than a noisy service's history.
Rule 0 now says that among symptom events only those with `state` `firing`
set a start, and that its start is the later of that and the start before
this ADR, so the start still never moves earlier (the re-review found that
a fallback for "nothing left" alone missed an unattributed alert). A fixture copies the
catalog-lock-contention case.

## Dry run (2 Dec 2026)

A throwaway test in `cmd/wasitus` read pass 1's samples and events from the
lab's SigNoz with wasitus's own collectors and grouping. For each run it
computed today's start and the start under this ADR. It used each run's own
flips, as `bench/otel-demo/score.sh` does. It computed only the start, not
the verdict, and it ran rules 0–3 as first written, before the review of
this acceptance added the 5-error minimum and rule 4. Its raw output is in
[`bench/otel-demo/results/pass1/dryrun-adr0016.txt`](../../bench/otel-demo/results/pass1/dryrun-adr0016.txt).

| run | flip | start today | start under this ADR | flip |
|---|---|---|---|---|
| payment-failure | 17:33:38 | 17:19:35 | 17:19:35 | dropped |
| payment-unreachable | 17:58:38 | 17:43:54 | 17:58:44 | **kept** |
| product-catalog-failure | 18:23:38 | 18:08:39 | 18:08:53 | dropped |
| ad-failure | 18:49:15 | 18:34:20 | 18:51:43 | **kept** |
| catalog-lock-contention | 19:14:15 | 18:59:20 | 19:01:06 | dropped |
| homepage-flood | 19:39:15 | 19:24:32 | 19:24:20 | dropped |

- **The start moved earlier once (review finding).** In homepage-flood it
  went from 19:24:32 to 19:24:20. With the `agent` noise out of the total,
  10% fell from about 12.7 errors to about 1.6, so a service with two stray
  errors set the start. That broke "only later", so rule 4 (never earlier)
  and the 5-error minimum were added. Under rule 4 this row's start is
  19:24:32, as today. The minimum was not dry-run: it can only remove
  targets, which moves a start later, except when no target is left, where
  rule 4 gives the rule 0 start. Either way the two kept flips may change,
  so the re-score after implementation is what counts.
- **payment-unreachable is kept by 6 seconds.** The start is 17:58:44 and
  the flip 17:58:38. The margin is real, because new errors began right
  after the flip, but it is thin.
- **Fixed what it targets.** The only group found ongoing was the load
  generator's failed calls to `agent` (99–111 in each window, 152–215 in the
  lookback). Nothing else was hidden.
- **Rule 0 alone changed nothing** in pass 1. The resolved alerts were never
  the earliest symptom; errors were.
- **Why four runs still drop their flip.** These are not reasons to loosen the
  rules:
  - payment-failure: the demo had started only about an hour before, so a
    lookback slice had fewer than 2 `agent` errors. The continuity rule
    worked as designed.
  - product-catalog-failure and homepage-flood: the start comes from noise
    that comes and goes (the collector, ad, flagd and payment errors).
    These are also the two runs that showed no sign of their own fault.
  - catalog-lock-contention: a checkout alert fired at 19:01, two minutes
    after the previous run's flag went off. That is the previous run's
    recovery inside this window (the window lead equals the gap between
    runs), a bench layout problem.
- The bench's second pass removes the `agent` noise, raises memory limits
  and lengthens the gap. The re-score of pass 1 after implementation shows
  whether the two kept flips also change the verdict.
