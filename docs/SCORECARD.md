# v0.3 scorecard: verdicts on incidents we did not write

17 Dec 2026, postmortems last re-scored 2 Jan 2027. This is the
[PLAN §5c](PLAN.md#5c-v03-testing-verdicts-on-real-incidents) scorecard. It combines two sources:

- **Public postmortems, reconstructed:** 20 cases (11 train, 9 held-out;
  3 of them ambiguous), built from observables and sealed labels under
  [ADR-0020](adr/0020-postmortem-fixtures.md); ambiguous cases follow
  [ADR-0021](adr/0021-ambiguous-postmortem-cases.md). First scored on 17 Dec
  (commit `2913f6e`), and re-scored after the verdict changes of
  [ADR-0022](adr/0022-evidence-that-must-not-mislead.md), on 22 Dec for v0.3.0
  (commit `80d557d`) and on 23 Dec for v0.3.1 (commit `227ad80`), and after those
  of [ADR-0024](adr/0024-loki-errors.md) and
  [ADR-0026](adr/0026-older-errors-without-traffic.md), on 2 Jan for v0.4.0
  (commit `280398e`). Every verdict and confidence is the same
  ([scorecard](../bench/postmortems/results/scorecard.md)).
- **OpenTelemetry Demo 3.1.0, pass 2:** 12 flag attempts, each re-scored with
  and without its flag flips in the change log after
  [ADR-0019](adr/0019-traffic-baseline-and-surge-share.md), built from commit
  `bce2269`
  ([scorecard](../bench/otel-demo/results/pass2/rescore-adr0019/scorecard.md)).
  One attempt had no flag symptom and is not scored.

The local scenario lab (S1–S8) is not part of this scorecard: its incidents
and the rules were written together.

## Summary

| source | group / config | scored | correct | abstained | wrong | UNKNOWN rate | wrong-side rate |
|---|---|---:|---:|---:|---:|---:|---:|
| postmortems | train, standard | 10 | 10 | 0 | 0 | 0% | 0% |
| postmortems | held-out, standard | 7 | 7 | 0 | 0 | 0% | 0% |
| postmortems | **standard total** | **17** | **17** | **0** | **0** | **0%** | **0%** |
| postmortems | ambiguous (train + held-out) | 3 | 3 accepted | 0 | 0 outside-accept | 0% | — |
| OpenTelemetry Demo, pass 2 | with-changes | 11 | 8 | 3 | 0 | 27.3% | 0% |
| OpenTelemetry Demo, pass 2 | no-changes | 11 | 1 | 10 | 0 | 90.9% | 0% |
| **combined** | **standard postmortems + demo with-changes** | **28** | **25** | **3** | **0** | **10.7%** | **0%** |

`no-changes` is the counterfactual run without the change log: code errors
cannot be tied to a change, so abstaining is expected. The combined row uses
the with-changes demo runs, where the shop recorded its flag flips.

Across the two sources, 20 postmortem cases and 11 scored demo runs are
reported (plus the 11 counterfactual no-changes runs). Ambiguous cases are
kept separate and are not in the combined totals.

## PLAN §5c measures

- **Wrong-side rate: 0 of 28 (0%)** in the combined standard scorecard, and
  0 of 3 ambiguous cases outside their acceptable set. No wrong-side verdict
  occurred, so there is no wrong-side write-up or regression fixture from
  this scorecard.
- **UNKNOWN rate: 3 of 28 (10.7%)** combined; 0 of 17 on standard
  postmortems and 3 of 11 on the demo with changes. The three demo
  abstentions are both `catalog-lock-contention` runs (no error class reached
  60%; code 52%, dependency 48%) and `homepage-flood.r2` (the Mac slept
  before its window, leaving no usable traffic baseline). Without a change
  log, the demo UNKNOWN rate is 10 of 11 (90.9%).
- **Cause accuracy: 25 of 25 (100%)** among correct-side verdicts: all 17
  standard postmortems and all 8 correct demo runs named the expected
  side-specific cause (`dependency`, `expiry`, `limit`, `account`, `traffic`
  or `change`).
- **Confidence calibration**, over the same 28 combined verdicts (ambiguous
  cases and the no-changes runs are left out):

  | confidence | decided | right | wrong | UNKNOWN |
  |---|---:|---:|---:|---:|
  | high | 5 | 5 (100%) | 0 | 0 |
  | medium | 20 | 20 (100%) | 0 | 0 |
  | low | 0 | — | — | 3 |

  High and medium are both 100% right on decided verdicts, so the ordering
  required by §5c is **not yet demonstrated**: there are no wrong high or
  medium verdicts to compare. High appears only on postmortem cases (5) and
  medium on the rest. Low appears only on UNKNOWN verdicts in the demo runs.
  This needs more decided cases before confidence levels can be judged; the
  levels are kept as they are for now.
- **Ambiguous cases (separate group):**

  | case | expected acceptable outcomes | verdict | score |
  |---|---|---|---|
  | `pm16-certant-retry-storm` | `EXTERNAL/limit`, `OUR_SIDE/change` | `EXTERNAL/limit` (high) | accepted |
  | `pm19-darshan-self-ddos` | `OUR_SIDE/change`, `EXTERNAL/traffic` | `OUR_SIDE/change` (high) | accepted |
  | `pm20-kameleo-unlimited-load` | `OUR_SIDE/change`, `EXTERNAL/traffic` | `OUR_SIDE/change` (high) | accepted |

  All three are accepted and none abstained. They are reported here rather
  than counted in train/held-out or combined totals.

## Sources at a glance

- **Postmortems:** train 10/10 correct, held-out 7/7 correct, 3/3 ambiguous
  accepted. The 17 standard cases are 12 `EXTERNAL` outcomes
  (`dependency`, `expiry`, `limit`, `account`, `traffic`) and 5
  `OUR_SIDE/change` outcomes; the 3 ambiguous cases are reported separately.
  Held-out cases were never used to tune thresholds or rules.
- **OpenTelemetry Demo pass 2, with changes:** 8 correct, 0 wrong, 3
  abstained, 1 no signal (`ad-failure.r2`). Correct by flag:
  `ad-failure` r1, `payment-failure` r1/r2, `payment-unreachable` r1/r2,
  `product-catalog-failure` r1/r2 (`OUR_SIDE/change`) and `homepage-flood`
  r1 (`EXTERNAL/traffic`) — the last one newly correct through ADR-0019.
  No demo run blamed the wrong change or blamed a provider.
- **OpenTelemetry Demo pass 2, no changes:** 1 correct (`homepage-flood.r1`),
  0 wrong, 10 abstained, 1 no signal.

## Limits

- **10 of the 11 scored demo runs were not re-scored after 5 Dec.** Their
  verdicts come from commit `bce2269` (5 Dec), before ADR-0022 changed which
  evidence may decide a verdict. Re-scoring them needs the bench's stored
  SigNoz data, not only the files in this repository. The exception is
  `homepage-flood.r1`, kept as an evidence bundle: replayed with `280398e` it
  still gives `EXTERNAL/traffic` (medium). The combined row therefore mixes
  two builds.
- **Six postmortem bundles were edited after they were first scored**, when
  review found that they did not match their sealed facts or reused lab data:
  `pm01`, `pm02`, `pm07`, `pm08`, `pm09` and the held-out `pm12` (commits
  `8c44970`, `5f0a2cd`, `a18248f`). No side or cause changed, but `pm07` and
  `pm12` went from medium to high once they held the traffic history their
  facts describe. They are 2 of the 5 high verdicts above. The same commits
  edited the facts of three cases (alert names in `pm01` and `pm02`, exact
  times in `pm02`, the host and status title in `pm08`), and made the accepted
  verdicts of `pm01` and `pm02` stricter: a bare `EXTERNAL` no longer counts.
- The postmortem bundles are hand-built from observables to match the
  published cause class, not line-by-line replays of real telemetry. They
  test the rules on more independent shapes and external causes, but they are
  still reconstructions.
- **Two verdicts depend on fixture details that differ from the published
  account.** Both were found in review, after scoring. The sealed facts,
  labels and bundles of these two cases are unchanged (ADR-0020), and so are
  the totals above.
  - `pm14-gitlab-data-removal` (standard) records the maintenance change on
    `repo-api`, the service that ran the job. In GitLab's account the removal
    ran on the primary database host. With the change recorded on `repo-db`,
    replay gives `UNKNOWN` instead of `OUR_SIDE/change`. The combined row
    would then be 24 correct and 4 abstained of 28 (UNKNOWN rate 14.3%),
    still with 0 wrong-side.
  - `pm20-kameleo-unlimited-load` (ambiguous) records the rate limits being
    disabled 2 minutes before the window. Kameleo's account says they had
    been removed about 4 months earlier
    ([archived copy](https://web.archive.org/web/20260712123919/https://kameleo.io/blog/post-mortem-what-caused-our-service-disruption-on-april-30-2025);
    the original link was dead on 22 Dec 2026). With no change in the
    lookback, replay gives `UNKNOWN`, so the case would be abstained, not
    accepted. It is outside the combined totals.
- The sample is small: 17 standard postmortem cases plus 11 demo runs, with
  duplicate flag attempts in the demo. Shadow mode on a real team's
  incidents (the strongest §5c source) is not represented here.
- In the demo, every flag failure is `OUR_SIDE` except the homepage flood;
  the postmortems supply most external causes and the `OUR_SIDE/change`
  cases.
- Confidence ordering is untested because no decided verdict was wrong.

## Reproduce

```sh
go build -o wasitus ./cmd/wasitus
bench/postmortems/score.sh
```

The postmortem run is offline and writes
`bench/postmortems/results/scorecard.md`. The OpenTelemetry Demo scorecard
and its rescore after ADR-0019 are in
`bench/otel-demo/results/pass2/rescore-adr0019/`.
