# Public postmortem bench: scorecard

wasitus 0.0.0-dev (built from commit 8c44970+dirty), scored 2026-12-15T16:44Z.
Each case: `wasitus replay` on `train|heldout/<id>/bundle.json` vs `expected.yaml` (ADR-0020).

| id | set | expected | verdict | score |
|---|---|---|---|---|
| pm01-provider-outage | train | EXTERNAL/dependency | EXTERNAL/dependency (medium) | correct |
| pm02-expired-cert | train | EXTERNAL/expiry | EXTERNAL/expiry (medium) | correct |

Train: 2 scored — 2 correct, 0 abstained, 0 wrong-cause, 0 wrong-side, 0 error.
