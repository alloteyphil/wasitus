# Held-out postmortem cases

Cases here are scored like `train/`, but they **must not** be used to tune
thresholds, fingerprint rules or verdict logic (ADR-0020, PLAN §5c). A
change motivated by the train scorecard is re-scored on held-out before it
is accepted.

| id | accept | label source |
|---|---|---|
| `pm05-cdn-outage` | `EXTERNAL/dependency` | [Cloudflare 21 Jun 2022](https://blog.cloudflare.com/cloudflare-outage-on-june-21-2022/) |
| `pm06-root-ca-expiry` | `EXTERNAL/expiry` | [Let’s Encrypt DST Root CA X3 expiration](https://letsencrypt.org/docs/dst-root-ca-x3-expiration-september-2021/) |

Add a case the same way as train: seal its row in `../expected.yaml` and
its `facts.md` first, then the `bundle.json`.
