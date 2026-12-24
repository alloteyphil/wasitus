# ADR-0026: Without request counts, do not blame a change for older errors

Date: 24 Dec 2026 · Status: accepted

## Context

Loki is the first error source with no request counts (ADR-0024). Without
Prometheus next to it, wasitus cannot see a traffic surge. Ten times the
requests with ten times the usual errors, just after a harmless deploy, gave
`OUR_SIDE / change` at medium. With Prometheus the same incident is
`EXTERNAL / traffic`. The evidence said that no surge was checked, but the
verdict was still on the wrong side, and that is the costlier mistake
(`docs/PLAN.md` §5c).

The same happens when Prometheus is configured but fails, or its query matches
nothing.

## Decision

When nothing compared the window's requests with earlier ones, a change is
blamed only for errors that are new since it.

1. **When.** There is no traffic source, it failed, or it had no data for the
   window or before it. When traffic was compared, nothing changes.
2. **What is old.** An error is old when the same service logged the same
   signature before the change, in the lookback or in the window. A surge makes
   such errors grow. It does not explain a kind of error that was never there.
3. **The rule.** The errors that are not old must still be at least 3 and hold
   the 60% dominance share. Without client spans, those that could be a
   provider's (ADR-0024) do not count as new either. Otherwise the verdict is
   `UNKNOWN`, and the evidence says how many errors were there before which
   change. The change is still listed.
4. **What is not known is not new.** The verdict is also `UNKNOWN` when the
   lookback's errors could not be read, or when fewer than 30 minutes before the
   change were read. With the default lookback of 60 minutes there is always
   enough.

It applies wherever a change is blamed for errors: the `code` class, and
`AccessDenied`. External verdicts do not change, so a surge can still read as
`EXTERNAL / account` when the usual errors are of that kind. That is the right
side, with the wrong cause.

## Measured

- **Stored cases.** With their traffic, all verdicts are as before. Without it,
  S1, pm13, pm14, pm15 and pm18 keep `OUR_SIDE / change` from logs alone. One
  is lost: the OpenTelemetry Demo's payment-failure, read from logs without
  traffic, goes from a correct `OUR_SIDE / change` to `UNKNOWN`, because 11 of
  its 20 errors were there before.
- **With other errors in the background.** The stored cases have none, so S1,
  pm13, pm14, pm15 and pm18 were replayed from logs without traffic, with an
  unrelated error every 20, 10, 5 and 2 minutes. For the surge, only those
  errors were kept, 3 or 10 times as often after the deploy:

| | Before | Per class | Per kind (this ADR) |
|---|---|---|---|
| bad deploy: blamed, which is right | 20 of 20 | 0 of 20 | 17 of 20 |
| surge after a harmless deploy: blamed, which is wrong | 16 of 40 | 0 of 40 | 0 of 40 |

The three lost are the cases with few errors and one background error every 2
minutes. They are now `UNKNOWN`.

## Alternatives considered

- **Compare the error mix per class**, as the surge rule does (ADR-0019). One
  old `code` error is enough to make the mix look unchanged, so it would never
  blame a change in a system with any background errors. See the table.
- **Never blame a change without traffic.** As safe, but it loses every correct
  verdict in the table, as the per-class rule does.
- **Count only old errors that rose.** It keeps the payment-failure case. But in
  a surge the error rate can fall while requests grow, and then the old errors
  hardly rise. It also adds a threshold to tune.
- **Lower the confidence to low instead.** It would still name the wrong side.

## Consequences

- Loki alone can still blame a deploy that brings a new error. A deploy that
  makes an old error more common is `UNKNOWN` until Prometheus is added.
- **Known limit: overload.** A surge that causes a kind of error that was not
  there before, just after a harmless deploy, is still blamed on the deploy, at
  medium.
- **Known limit: rare errors.** An old error so rare that it was not logged in
  the lookback before the change looks new.
- **Known limit: other services' traffic.** Traffic counts as compared when any
  service has it. If the failing service has another name in Prometheus, its
  surge is missed, as before (ADR-0024).
- With no traffic, the lookback's errors are read also when it is shorter than
  30 minutes. A bundle recorded before this ADR, with such a lookback and no
  traffic, does not hold them, so its replay reports a missing answer.
- With SigNoz as the error source, the rule applies only when the traffic could
  not be read or is empty.
