# ADR-0018: An error group needs 5 errors of its own to set the start

Date: 5 Dec 2026 · Status: proposed

## Context

ADR-0016 lets an error group set the incident start when its **service**
has at least 10% of the window's errors (rule 0), or 10% of the errors that
can set a start plus at least 5 errors from groups that are not ongoing
(rule 3). The share and the minimum are counted per service, but the start
is taken per **group**: every group of a service that passes gives its
first error as a start.

So a group of one error can set the start, if a different group of the
same service is large. Bench pass 2 (`bench/otel-demo/results/pass2`)
shows it in 4 of 11 scored runs. About every 30 minutes, each demo service's
stream to `flagd` times out at once, and that one burst leaves a group
of 1 to 3 errors per service. When that burst falls into the window's
15-minute lead, the small group takes its service's share from the flag's
own errors and starts the incident before the flag:

| run | flag on | start used | group that set it | its size | service share from |
|---|---|---|---|---|---|
| ad-failure.r1 | 15:03:29 | 14:53:34 | ad, "(no message)" (call to flagd) | 3 | ad UNAVAILABLE, 18 |
| payment-failure.r1 | 15:33:29 | 15:24:09 | payment, DEADLINE_EXCEEDED (flagd) | 3 | payment, 80 |
| payment-failure.r2 | 21:39:37 | 21:32:16 | payment, DEADLINE_EXCEEDED (flagd) | 3 | payment, 82 |
| catalog-lock-contention.r1 | 16:03:29 | 15:54:23 | frontend-proxy and load-generator, HTTP 503 | 2 each | HTTP 504, 130 each |

The flag flip is then after the start and is dropped ("not considered as a
cause"), and each run is `UNKNOWN`. These groups are not ongoing under
ADR-0016 rule 2, which needs 2 errors in every 10-minute slice: a burst
every 30 minutes is background, but not continuous. The rule 0 start has
the same flaw, so ADR-0016 rule 4 (never earlier than rule 0) cannot help.

Found from evidence bundles (ADR-0017) of those runs, written with main at
`e4f3e6a`; each window's samples list the burst before the flag.

## Options

**A. A minimum per group (chosen).** A group sets a start only if it has at
least 5 errors in the window itself (the same 5 as ADR-0016 rule 3), on top
of its service's share. Simple, deterministic, and it applies to rule 0 and
rule 3 alike.

**B. A share per group.** Each group needs 10% of the total by itself.
*Rejected:* one fault often splits into several groups per service (the
frontend's "HTTP 500", "(no message)" and "UNAVAILABLE" in ad-failure), each
under 10%, so a real start could be lost.

**C. Periodic groups are background.** Extend rule 2 to call a group
ongoing when it recurs at a steady period. *Not now:* it needs a period
test and more lookback than an hour gives for a 30-minute period; A
already covers it in the bench.

**D. Start at the first burst of a group.** Take a group's start where its
errors become dense, not at its first error. *Not now:* it adds a density
threshold, and none of the pass 2 cases needs it (each early group is small
as a whole).

## Decision

1. In ADR-0016 rule 0 (the `t0` targets) and rule 3 (the targets after the
   ongoing test), a group's first error is a start only if the group has
   **at least 5 errors in the window** (`minServiceErrors`). Its service
   still needs the share, and rule 3's 5 errors per service still apply.
2. A rising ongoing group (rule 3, more than twice its baseline) keeps its
   rule as it is: it already needs a rise over its own background.
3. Fired alerts still set a start, whatever the error groups.
4. The start before ADR-0016 (`Before`, every group over the share) is not
   changed. It stays the reference for ADR-0016 rule 7, so a change that is
   a candidate only because this ADR moved the start later is capped at
   **medium**, with the evidence saying so.

The start can only move later than today's: the rule removes targets and
adds none, and rule 4 still applies.

## Consequences

- **Dry run** (5 Dec 2026, patched build, not committed; outputs kept with
  the PR):
  - pass 2, with changes logged: 4 correct, 7 abstained, 0 wrong today;
    7 correct, 4 abstained, 0 wrong with this rule. The 3 new ones are
    ad-failure.r1 and payment-failure r1 and r2, each `OUR_SIDE / change`
    (medium) naming the run's own "on" flip. catalog-lock-contention.r1
    starts on time now but stays `UNKNOWN`: no error class reaches 60%
    (code 52%, dependency 48%).
  - pass 2, no change log: 11 abstained, unchanged.
  - pass 1 (with the same score.sh): unchanged, 2 correct and 0 wrong in
    both configs.
  - `go test ./...` passes unchanged, scenarios S1 to S8 included, so no
    test pins this case today.
- **Remaining risk:** a real incident whose first errors fall in groups of
  fewer than 5 each (a quiet service, a short fault) gets a later start, or
  the start before ADR-0016 if no target is left. A change between the two
  starts can then be blamed, capped at medium by rule 4 above. A responder's
  rollback made in that gap is the worst case; ADR-0016 rule 2's continuity
  test does not help here, as the gap is inside the window.
- **Tests with the implementation:**
  - fixture: a 1-error group of a service whose other group has the
    share, before a change: the change stays a candidate (capped medium);
  - fixture: the same with a 5-error early group: the change stays dropped;
  - invariant: the start is never earlier than without this rule.
- After merge, pass 2 is re-scored with the same labels, windows and
  per-run change logs, and reported next to its scorecard.
