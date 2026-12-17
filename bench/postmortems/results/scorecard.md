# Public postmortem bench: scorecard

wasitus 0.0.0-dev (built from commit 2913f6e), scored 2026-12-17T02:35Z.
Each case: `wasitus replay` on `train|heldout/<id>/bundle.json` vs `expected.yaml` (ADR-0020).
Ambiguous cases (ADR-0021) are a separate group, not counted in train/heldout totals.

| id | set | group | expected | verdict | score |
|---|---|---|---|---|---|
| pm01-provider-outage | train | standard | EXTERNAL/dependency | EXTERNAL/dependency (medium) | correct |
| pm02-expired-cert | train | standard | EXTERNAL/expiry | EXTERNAL/expiry (medium) | correct |
| pm03-rate-limit | train | standard | EXTERNAL/limit | EXTERNAL/limit (medium) | correct |
| pm04-account-suspended | train | standard | EXTERNAL/account | EXTERNAL/account (medium) | correct |
| pm07-traffic-surge | train | standard | EXTERNAL/traffic | EXTERNAL/traffic (high) | correct |
| pm08-quota-throttle | train | standard | EXTERNAL/limit | EXTERNAL/limit (medium) | correct |
| pm09-dns-lookup-failure | train | standard | EXTERNAL/dependency | EXTERNAL/dependency (medium) | correct |
| pm13-medium-deploy-outage | train | standard | OUR_SIDE/change | OUR_SIDE/change (high) | correct |
| pm14-gitlab-data-removal | train | standard | OUR_SIDE/change | OUR_SIDE/change (medium) | correct |
| pm15-npm-config-outage | train | standard | OUR_SIDE/change | OUR_SIDE/change (high) | correct |
| pm16-certant-retry-storm | train | ambiguous | EXTERNAL/limit, OUR_SIDE/change | EXTERNAL/limit (high) | accepted |
| pm05-cdn-outage | heldout | standard | EXTERNAL/dependency | EXTERNAL/dependency (medium) | correct |
| pm06-root-ca-expiry | heldout | standard | EXTERNAL/expiry | EXTERNAL/expiry (medium) | correct |
| pm10-flags-rate-limit | heldout | standard | EXTERNAL/limit | EXTERNAL/limit (medium) | correct |
| pm11-account-shutdown | heldout | standard | EXTERNAL/account | EXTERNAL/account (medium) | correct |
| pm12-embed-traffic-surge | heldout | standard | EXTERNAL/traffic | EXTERNAL/traffic (high) | correct |
| pm17-circleci-waf-rule | heldout | standard | OUR_SIDE/change | OUR_SIDE/change (medium) | correct |
| pm18-cloudflare-regex-config | heldout | standard | OUR_SIDE/change | OUR_SIDE/change (high) | correct |
| pm19-darshan-self-ddos | heldout | ambiguous | OUR_SIDE/change, EXTERNAL/traffic | OUR_SIDE/change (high) | accepted |
| pm20-kameleo-unlimited-load | heldout | ambiguous | OUR_SIDE/change, EXTERNAL/traffic | OUR_SIDE/change (high) | accepted |

Train: 10 scored — 10 correct, 0 abstained, 0 wrong-cause, 0 wrong-side, 0 error.
Heldout: 7 scored — 7 correct, 0 abstained, 0 wrong-cause, 0 wrong-side, 0 error.
Ambiguous: 3 scored (1 train, 2 heldout) — 3 accepted, 0 abstained, 0 outside-accept, 0 error (reported separately, not in train/heldout totals).
