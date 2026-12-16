# Public postmortem bench: scorecard

wasitus 0.0.0-dev (built from commit 7e65faa+dirty), scored 2026-12-16T00:38Z.
Each case: `wasitus replay` on `train|heldout/<id>/bundle.json` vs `expected.yaml` (ADR-0020).

| id | set | expected | verdict | score |
|---|---|---|---|---|
| pm01-provider-outage | train | EXTERNAL/dependency | EXTERNAL/dependency (medium) | correct |
| pm02-expired-cert | train | EXTERNAL/expiry | EXTERNAL/expiry (medium) | correct |
| pm03-rate-limit | train | EXTERNAL/limit | EXTERNAL/limit (medium) | correct |
| pm04-account-suspended | train | EXTERNAL/account | EXTERNAL/account (medium) | correct |
| pm07-traffic-surge | train | EXTERNAL/traffic | EXTERNAL/traffic (medium) | correct |
| pm08-quota-throttle | train | EXTERNAL/limit | EXTERNAL/limit (medium) | correct |
| pm09-dns-lookup-failure | train | EXTERNAL/dependency | EXTERNAL/dependency (medium) | correct |
| pm05-cdn-outage | heldout | EXTERNAL/dependency | EXTERNAL/dependency (medium) | correct |
| pm06-root-ca-expiry | heldout | EXTERNAL/expiry | EXTERNAL/expiry (medium) | correct |
| pm10-flags-rate-limit | heldout | EXTERNAL/limit | EXTERNAL/limit (medium) | correct |
| pm11-account-shutdown | heldout | EXTERNAL/account | EXTERNAL/account (medium) | correct |
| pm12-embed-traffic-surge | heldout | EXTERNAL/traffic | EXTERNAL/traffic (medium) | correct |

Train: 7 scored — 7 correct, 0 abstained, 0 wrong-cause, 0 wrong-side, 0 error.
Heldout: 5 scored — 5 correct, 0 abstained, 0 wrong-cause, 0 wrong-side, 0 error.
