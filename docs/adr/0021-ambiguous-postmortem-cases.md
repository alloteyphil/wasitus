# ADR-0021: Report ambiguous postmortem cases as a separate group

Date: 17 Dec 2026 · Status: accepted

## Context

[PLAN §5c](../PLAN.md) says ambiguous incidents are reported as a separate
group, not forced into right or wrong. The example is a provider rate-limiting
us after our own retry loop flooded it: the failure was external, but our code
caused it.

[ADR-0020](0020-postmortem-fixtures.md) scores each public postmortem case as
`correct`, `abstained`, `wrong-cause` or `wrong-side` against one `accept` list.
That vocabulary would mark one of two defensible answers wrong for an
ambiguous incident, and counting it in the train/held-out totals would distort
wrong-side and cause-accuracy rates.

## Decision

1. An ambiguous case sets `ambiguous: true` in `expected.yaml`. Its `accept`
   list holds the cause-specific verdicts that are defensible from the
   published evidence (on both sides when both apply). Its `side` is
   `AMBIGUOUS`; it is never listed as `correct` by itself.
2. `bench/postmortems/score.sh` writes ambiguous rows with `group: ambiguous`
   and scores them as:
   - `accepted`: the replayed verdict is one of the listed `accept` entries;
   - `abstained`: `UNKNOWN` or an empty side;
   - `outside-accept`: any other verdict, without calling it wrong-side or
     wrong-cause.
3. Ambiguous rows are excluded from the train and held-out totals and summed
   separately in the scorecard. The same sealed-label and held-out rules as
   ADR-0020 apply: labels and facts are committed before the bundle, and
   held-out cases are never used to tune rules.
4. A case is marked ambiguous only when the published account itself leaves
   more than one verdict defensible. It is not a place to put a case whose
   verdict was merely surprising after scoring.

## Consequences

- The scorecard reports ambiguous incidents without inflating either the
  correct or the wrong-side rate.
- Readers can see the actual verdict (side, cause, confidence) on every
  ambiguous row and judge whether it falls in the defensible set.
- Changing which outcomes are defensible still requires the same frozen-label
  discipline as ADR-0020.
