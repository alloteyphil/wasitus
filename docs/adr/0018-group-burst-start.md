# ADR-0018: An error group starts where its errors come in a burst

Date: 5 Dec 2026 · Status: accepted (5 Dec 2026, #85, after three review
rounds; implemented in the pull request that follows it)

## Context

ADR-0016 lets an error group set the incident start when its **service**
has at least 10% of the window's errors (rule 0), or 10% of the errors that
can set a start plus at least 5 errors from groups that are not ongoing
(rule 3). The share and the minimum are counted per service, but the start
is taken per **group**, at the group's first error.

So a group of one error can set the start if a different group of the same
service is large. Bench pass 2 (`bench/otel-demo/results/pass2`) shows this
in 4 of its 11 scored runs. Every demo service holds a stream to `flagd`
with a 600-second deadline, so **about every 10 minutes** each one logs a
single timeout error. When one of those falls into the window's 15-minute
lead, the service's share comes from the flag's own errors, and the
timeout starts the incident before the flag:

| run | flag on | start used | group that set it | errors in window | service share from |
|---|---|---|---|---|---|
| ad-failure.r1 | 15:03:29 | 14:53:34 | ad, "(no message)" (call to flagd) | 3 | ad UNAVAILABLE, 18 |
| payment-failure.r1 | 15:33:29 | 15:24:09 | payment, DEADLINE_EXCEEDED "…LB pick…" (flagd) | 2 | payment, 80 |
| payment-failure.r2 | 21:39:37 | 21:32:16 | payment, DEADLINE_EXCEEDED "…remote_addr…" (flagd) | 3 | payment, 82 |
| catalog-lock-contention.r1 | 16:03:29 | 15:54:23 | frontend-proxy and load-generator, HTTP 503 | 2 each | HTTP 504, 130 each |

The flag flip is then after the start and is dropped ("not considered as a
cause"), and the run is `UNKNOWN`. The rule 0 start has the same flaw, so
ADR-0016 rule 4 (never earlier than rule 0) cannot help.

Why ADR-0016's ongoing test (rule 2) does not catch them, from a replay of
the four runs' evidence bundles (`dryrun-adr0018/small-groups.txt`, which
lists each small group's count per 10-minute lookback slice):

- **One error per slice.** Rule 2 needs at least 2 in every slice.
- **Groups split.** The payment timeout's message ends in a different gRPC
  detail each time ("LB pick", "metadata filters", "remote_addr", "time to
  current attempt start"), so it falls into 3 or 4 groups. Each is in only
  some slices.
- **Alerts.** In payment-failure.r1 and catalog-lock-contention.r1, an alert
  for `ad` or `payment` was firing at the window's start, and rule 2 then
  calls nothing of that service ongoing.
- **Short history.** ad-failure.r1's lookback starts before the demo did,
  so its first slice is empty.
- **No history.** The 503s in catalog-lock-contention.r1 are not in the
  lookback at all: a one-off blip, not background.

Found from evidence bundles (ADR-0017) of those runs, written with main at
`e4f3e6a`.

## Options

**A. A minimum per group.** A group sets a start only if it has at least 5
errors in the window. *Rejected* (first draft's choice; review of #85): the
timeouts come every 10 minutes, so in a window of 50 minutes or more a
background group has 5 and sets the early start again. The window is the
user's `--from`/`--to`.

**B. A share per group.** Each group needs 10% of the total by itself.
*Rejected:* it depends on the other groups' sizes, not on the group's own
shape. In ad-failure.r1, 10% is 17.6 errors and the flag's groups have 18
each, so a fault slightly smaller, or split into one more group, loses its
start, while a long window can still give a background group 10% in a quiet
system.

**C. Ongoing with 1 error per slice.** Lower ADR-0016 rule 2's minimum from
2 to 1. *Rejected after a dry run:* it changed no verdict in pass 2, for the
reasons in the list above (split groups, firing alerts, short history, no
history).

**D. The group starts at its first burst (chosen).** A group's start is its
first error that begins **5 errors of the group within 5 minutes**. A group
with no such burst sets no start. Isolated errors (background every 10
minutes, a one-off blip, a stray error before a real fault) never make a
burst, whatever the window's length; a real fault does as soon as it is
dense enough.

**E. Seen in the lookback means "only a rise counts".** A group that
appears anywhere in the lookback sets a start only where it rises over its
lookback rate (ADR-0016's `riseStart`). *Rejected:* it drops ADR-0016's
continuity guard. In that ADR's late-window case (deploy at 08:00, window
from 08:45, rollback at 08:55 creating a new group), the deploy's errors
are in the lookback, never "rise", set no start, and the rollback is
blamed. It also misses the split payment groups and the 503 blip, which
have no lookback rate to rise over.

## Decision

1. **Burst start.** In ADR-0016 rule 0 (the `t0` targets) and in rule 3 for
   groups that are not ongoing, a group's start is the first error `e` of
   the group such that the group has at least **5 errors** (`burstMin`) in
   `[e, e + 5 minutes)` (`burstSpan`), its own samples in time order. A
   group with no such error sets no start. The service still needs its
   share, and rule 3's 5 errors per service still apply. "The group" is a
   `fingerprint.Group` (class, service and signature): grouping keeps each
   group's sample times, so the burst test never pools two groups that
   share a signature under different classes and never recomputes
   signatures. (The dry-run patch matches on service and signature only;
   the implementation must not.)
2. **A rising ongoing group** (rule 3, more than twice its baseline per
   5-minute bucket) keeps its start at the bucket where it rose. That can
   be about 3 errors, fewer than a burst: the rise over its own measured
   background is its evidence, which a fresh group does not have.
3. **Fired alerts** still set a start, whatever the error groups.
4. **Never earlier than today, by construction.** The start is computed
   twice: today's way (every group at its first error, ADR-0016 rules 0 to
   5 unchanged) and with burst starts. The burst model (its start and its
   targets) is used only when its start is **later** than today's; when
   the two are equal or the burst start is earlier, today's start and
   targets are used. On a tie the burst model may be on a floor path, whose
   targets come from every symptom event, so its target set could differ
   and change the ranking with the same start (review of #85, round 3).
   When the burst model is used, its start comes from bursts, fired alerts
   or rising groups, so no service's target is earlier than in today's
   model. A rule-by-rule fallback is not enough (review of #85): with burst
   starts, rule 0 can lose all targets and fall back to the start before
   ADR-0016; rule 3 can lose its fresh group's target and fall back to a
   rule 0 start set by an ongoing group's burst; and a lone unattributed
   alert, which `targets.list` drops when a service target exists, can
   become rule 0's only target. Each of these is earlier than today's
   start, and each is a fixture.
5. **The cap stays.** The start before ADR-0016 (`Before`) is unchanged and
   remains the reference for ADR-0016 rule 7, so a change that is a
   candidate only because the start moved later is capped at **medium**.
6. **Evidence.** When this rule moves the start, the verdict says so: "N
   error group(s) had no burst (5 errors in 5 minutes) before the start
   used and did not set it (ADR-0018)", next to ADR-0016's line. The line
   and any burst counts come from the model that was used, so a run where
   today's model is used does not mention bursts.

Why 5 in 5 minutes: it is the 5 that ADR-0016 rule 3 already asks of a
service, and 5 minutes is the bucket ADR-0016 rule 3 uses. A background
that repeats more often than once a minute can still make a burst; ADR-0016
rule 2 (2 or more errors in every 10-minute slice) is meant for that case.
Rule 2 is off for a service with an alert firing at the window's start, so
such a background then makes a burst at the window's first minute: the
same start as today, so no worse.

## Consequences

- **Dry run** (5 Dec 2026, patched build `dryrun-adr0018/adr0018.patch`, not
  applied; scorecards next to it):
  - pass 2, with changes logged: today 4 correct, 7 abstained, 0 wrong;
    with this rule 7 correct, 4 abstained, 0 wrong. The 3 new ones are
    ad-failure.r1 and payment-failure r1 and r2, each `OUR_SIDE / change`
    (medium) naming the run's own "on" flip, 10 to 21 seconds before the
    first symptom. catalog-lock-contention.r1 starts on time now but stays
    `UNKNOWN`: no error class reaches 60% (code 52%, dependency 48%).
  - pass 2, no change log: 11 abstained, unchanged.
  - pass 1: unchanged, 2 correct and 0 wrong.
  - `go test ./...` passes unchanged, scenarios S1 to S8 included, so no
    test pins this case today.
  - The first draft's rule (A) gave the same pass 2 result; it differs only
    for windows long enough to hold 5 background errors. The bench cannot
    show that: its runs are 30 minutes apart, so a 45-minute lead holds the
    previous run's fault, which sets the start in every version. A fixture
    covers it instead.
- **Remaining risks.** In each, the start is later than today's or the
  same (decision 4), and a change between the two can be blamed, capped at
  medium. A responder's rollback in that gap is the worst case.
  - **A ramping onset**, the common shape: a fault that trickles before it
    gets dense now starts at the dense point, not at its first error, so a
    change or rollback inside the trickle becomes a candidate.
  - **A sparse fault**: fewer than 5 errors in any 5 minutes in every
    group (a quiet service, a few failed checkouts) sets no start from
    errors.
  - **Sampled traces.** The bench keeps every span. With 10% head
    sampling, 5 sampled errors in 5 minutes is about 50 real ones, so a
    moderate fault may make no burst. wasitus does not know the sampling
    rate today; scaling `burstMin` by a configured rate is left until a
    sampled source is in the scorecard.
- **Tests with the implementation:**
  - fixture: one background error per 10 minutes over 60 minutes of window,
    a change, then a burst: the change is a candidate (capped medium), and
    under option A it would not be;
  - fixture: a stray early error in a large group before a change: the
    change is a candidate;
  - fixture: a burst before a change: the change stays dropped;
  - fixtures for decision 4's three cases: every over-share group without
    a burst and no fired alert; an ongoing dense group and a fresh sparse
    group of the same service; a fired unattributed alert before a service
    whose group has no burst. In each the start is today's;
  - fixture: one signature in two classes, neither with a burst alone,
    together 5 in 5 minutes: no burst;
  - fixture: equal starts in both models: today's targets are used;
  - invariant: the start is never earlier than in today's model, and no
    service's target is earlier than in today's model.
- After merge, pass 2 is re-scored with the same labels, windows and
  per-run change logs, and reported next to its scorecard.

## Review

First draft (5 Dec 2026, option A, 5 errors per group) reviewed in #85:
CHANGES NEEDED. Mechanism confirmed; the timeout period is 10 minutes, not
30, so A depends on the window's length; with no target left the start
could fall back earlier than today's; option E suggested; B's example was
wrong; the evidence did not say why the start moved. The second draft
answered each.

Second draft (option D) reviewed in #85: CHANGES NEEDED. D and the
rejections of A, B, C and E accepted; decision 4 covered only rule 0's empty
case (rule 3's floor and the unattributed alert could still move the start
earlier), so it is now structural; the burst test pooled groups that share
a signature across classes, so it now uses each group's own samples; the
ramping onset, sampled traces and the firing-alert background are named.
The dry run was redone with the structural decision 4 (same results).

Third draft reviewed in #85: APPROVE WITH CHANGES. On equal starts use
today's model (its targets), the invariant covers each service's target as
well as the start, and the evidence comes from the model used. All three
are in this version; the dry run was redone with the tie-break (same
results).
