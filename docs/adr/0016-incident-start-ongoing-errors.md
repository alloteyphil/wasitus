# ADR-0016: The incident starts at new errors, not ongoing ones

Date: 2 Dec 2026 · Status: proposed

## Context

A change made after the incident began cannot be its cause: a responder's
rollback or hotfix must never be blamed. So `rankChanges` drops every change
made after the **incident start**, and `FirstSymptom` reports the same
instant. Today that start is the earliest of:

- each fired alert in the window, and
- the first error of each error group in the window (for services with at
  least 10% of the window's errors),

taken across **all** services.

Errors that were already happening before the window, such as a client
calling a service that is not running or a noisy retry, have a first error
at the window's first minute. They set the incident start there, every
change made later is dropped, and a code incident with a recorded change
becomes `UNKNOWN`.

Evidence: OpenTelemetry Demo bench, pass 1 (`bench/otel-demo/results/pass1`).
The load generator's failed calls to `agent` (about 110 per window) ran all
day. In every run the flag flip was dropped, and with and without the change
log gave the same verdict. In payment-failure (window 17:18–17:48 UTC), the
flag flipped at 17:33:38 and the error-rate alerts for checkout and payment
fired at 17:37:06, but the incident start was 17:18:38. #65 made the
evidence say that changes were left out; this ADR is about which ones are.

## Options

**A. Each service's own start.** Drop a change only if it came after the
first symptom of the service being ranked. *Rejected:* it undoes the reason
for the shared start. A rollback of service X, made after X failed, would
be blamed for a later cascade in Y.

**B. The error-rate rise.** Take the start from the first sustained rise
bucket per service (`traffic.FirstRiseBucket`, as ADR-0015 rule 4 does when
there is no error source). *Not now:* it needs a traffic source with
per-service error rates, and it knows the start only to a 5-minute bucket,
so a change inside the bucket is ambiguous (rule 4 needed a review fix for
exactly that). It stays a candidate for a later ADR, as a second signal.

**C. Ignore ongoing error groups (chosen).** An error group that was already
happening, at about the same rate, through the lookback before the window
is background, not a symptom. It still counts in the error mix and
classification; it no longer sets the incident start.

**D. Alerts only.** Use the first fired alert. *Rejected:* alerts fire on
background noise too (pass 1's baseline hour had several that resolved on
their own), and many teams have no alerts on the failing service.

## Decision

1. **Ongoing group.** A window error group is ongoing when its signature
   (same service, class and normalised message) appears in the baseline
   samples, the lookback before the window, **in both halves** of the
   lookback, and its window rate (errors per minute) is **at most twice**
   its baseline rate.
   - Both halves: errors that began partway through the lookback, as when
     someone starts the window late in an incident, are not ongoing. Their
     start stays the incident's, so a rollback is still never blamed.
   - At most twice: an existing error that a change made much worse is
     treated as new, as today.
2. **Incident start.** Ongoing groups do not set a service's symptom
   start. Fired alerts still do. Everything else stays as it is: the
   earliest start across services, and changes after it dropped.
3. **Fallback.** If every group is ongoing and no alert fired, the start is
   computed as today. There is nothing new to anchor on, and moving it
   later would only make more changes look like causes.
4. **Off when the baseline is unreliable.** With no error source, with
   baseline errors that failed to load (`Missing.BaselineErrors`), or a
   lookback shorter than 20 minutes, nothing is ongoing.
5. **One start.** `FirstSymptom` uses the same start, so the evidence line
   from #65 and the probe evidence (ADR-0015) agree with the ranking.
6. **Visible.** When ongoing groups are left out of the start, the evidence
   says so: "N error groups were already happening before the window and
   do not set the incident start", with the start used.

The baseline samples are already fetched for the error-mix comparison, so
this adds no query.

## Consequences

- The start can only move **later**, never earlier, so more changes can be
  candidates. Each later start must come from a new group or an alert, and
  the two-halves rule keeps a late window from hiding the real start.
- Verdicts change, so the rules in docs/PLAN.md §5c apply:
  - Before the change: an invariant test that the start with ongoing groups
    ignored is never earlier than today's, and equals it when no group is
    ongoing.
  - Scenario contracts S1–S8 keep passing (their lab has no constant
    background errors).
  - Pass 1 is re-scored with the same labels, windows and per-run change
    logs (`bench/otel-demo/score.sh`) and reported next to the original
    scorecard. Pass 1's data stays in the lab's SigNoz for about two weeks
    (until about 16 Dec 2026).
- An error that a change made only slightly worse (less than twice) is
  still background, so that change can stay `UNKNOWN`. This is the cautious
  side: no wrong blame, at the cost of an abstention.
- Baseline signatures need the same normalisation as window groups
  (`fingerprint.Group`), so a message with a different request ID still
  matches.

## Open questions for review

- Is "both halves of the lookback" enough, or should an ongoing group also
  need errors in the last 10 minutes before the window?
- Should a fired alert on a service whose only errors are ongoing still set
  the start? (Proposed: yes, alerts are declared symptoms. The bench's own
  noise alerts argue against.)
