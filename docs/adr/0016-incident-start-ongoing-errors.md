# ADR-0016: The incident starts at new errors, not ongoing ones

Date: 2 Dec 2026 · Status: proposed (revised after review)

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
   is ongoing.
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
3. **Incident start.** An ongoing group's symptom start is the first
   5-minute bucket of the window in which its count exceeds **twice** its
   mean baseline count per 5 minutes: a change can make background errors
   worse, and that is a symptom from then on. If no bucket does, it sets no
   start, and it is left out of the 10% symptom share. Fired alerts still
   set a start. Everything else stays as it is: the earliest start across
   services, and changes after it dropped.
4. **Fallback.** If every group is ongoing and no alert fired in the window,
   the start is computed as today (after rule 0).
5. **Off** when the baseline errors failed to load (`Missing.BaselineErrors`)
   or were not fetched, or the lookback is under 30 minutes. Nothing is
   ongoing then.
6. **One start.** `FirstSymptom` uses the same start, so the evidence line
   from #65 and the probe evidence (ADR-0015) agree with the ranking.
7. **Capped and visible.** A change that is a candidate **only** because
   ongoing groups were left out (it would have been dropped under today's
   start) can raise a verdict to **medium** at most, never high. The
   evidence says so: "N error groups were already happening through the
   lookback and do not set the incident start (start used: T UTC)".

## Consequences

- The start can only move **later**, so more changes can be candidates.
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
- Verdicts change, so the rules in docs/PLAN.md §5c apply, in this order:
  1. **A dry run on pass 1 before any verdict code.** A script computes
     today's start and the proposed start for each run from pass 1's
     samples in SigNoz, and lists which flips each start admits. This needs
     the lab running again.
  2. **Invariant tests:** the proposed start is never earlier than today's
     (after rule 0), and equals it when no group is ongoing.
  3. **Fixtures:**
     - a late window with a rollback (must stay dropped);
     - a resolved alert before the flip;
     - noise that hides the flag's service from the share.
  4. Scenario contracts S1–S8 keep passing.
  5. Pass 1 is re-scored with the same labels, windows and per-run change
     logs, and reported next to the original scorecard.
- **How long pass 1's data lasts is not known yet.** The lab's SigNoz
  retention is not set in this repo (the 15 days in `demo/compose.yaml` is
  Prometheus's). It is checked when the lab is next started, before the
  dry run.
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
