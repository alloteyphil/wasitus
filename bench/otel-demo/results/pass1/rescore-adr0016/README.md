# Pass 1 re-scored for ADR-0016 (3 Dec 2026)

ADR-0016 Consequences, step 5: pass 1 is re-scored with the same labels,
windows and per-run change files, against the data the lab kept from 2 Dec.
Nothing was re-run; only the wasitus binary changed.

| binary | correct | wrong | abstained |
|---|---|---|---|
| pass 1 as scored, `main` at b771c7a | 0 / 12 | 4 | 8 |
| `main` at 484fbea (#69 and #71, before ADR-0016) | 0 / 12 | 0 | 12 |
| ADR-0016, PR #73 at 0785a81 | **2 / 12** | **0** | 10 |

- The four wrong verdicts of pass 1 (product-catalog-failure and
  homepage-flood, EXTERNAL at high) went with #69 and #71, which stopped
  unrelated error samples from counting toward a decision. That is a
  separate fix, so it has its own row.
- ADR-0016 adds two correct verdicts and no wrong one:
  - **payment-unreachable, with changes**: OUR_SIDE / change, medium,
    blaming "flagd: set paymentUnreachable to on" (score 0.90).
  - **ad-failure, with changes**: OUR_SIDE / change, medium, blaming
    "flagd: set adFailure to on" (score 0.74).
- Both are medium, not high, because of rule 7: each flip is a candidate only
  because the start moved later, past an error group that was already
  happening through the lookback. Both verdicts say so in their evidence.
- The two runs match the two flips the dry run kept
  ([`../dryrun-adr0016.txt`](../dryrun-adr0016.txt)).
- Without a change file, every run stays UNKNOWN: the start moving later
  only helps when a change can be blamed.

Files: [`scorecard-main-484fbea.md`](scorecard-main-484fbea.md),
[`scorecard-0785a81.md`](scorecard-0785a81.md) and each ADR-0016 verdict
as JSON. The configs and change files are the ones in [`..`](..).
