# Public postmortem bench: scorecard

wasitus 0.0.0-dev (built from commit 2bfeec6+dirty), scored 2026-12-15T17:29Z.
Each case: `wasitus replay` on `train|heldout/<id>/bundle.json` vs `expected.yaml` (ADR-0020).

| id | set | expected | verdict | score |
|---|---|---|---|---|
| pm01-provider-outage | train | EXTERNAL/dependency | EXTERNAL/dependency (medium) | correct |
| pm02-expired-cert | train | EXTERNAL/expiry | EXTERNAL/expiry (medium) | correct |
| pm03-rate-limit | train | EXTERNAL/limit | EXTERNAL/limit (medium) | correct |
| pm04-account-suspended | train | EXTERNAL/account | EXTERNAL/account (medium) | correct |
| pm05-cdn-outage | heldout | EXTERNAL/dependency | EXTERNAL/dependency (medium) | correct |
| pm06-root-ca-expiry | heldout | EXTERNAL/expiry | EXTERNAL/expiry (medium) | correct |

Train: 4 scored — 4 correct, 0 abstained, 0 wrong-cause, 0 wrong-side, 0 error.
Heldout: 2 scored — 2 correct, 0 abstained, 0 wrong-cause, 0 wrong-side, 0 error.
