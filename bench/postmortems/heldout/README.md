# Held-out postmortem cases

Cases here are scored like `train/`, but they **must not** be used to tune
thresholds, fingerprint rules or verdict logic (ADR-0020, PLAN §5c). A
change motivated by the train scorecard is re-scored on held-out before it
is accepted.

| id | accept | label source |
|---|---|---|
| `pm05-cdn-outage` | `EXTERNAL/dependency` | [Cloudflare 21 Jun 2022](https://blog.cloudflare.com/cloudflare-outage-on-june-21-2022/) |
| `pm06-root-ca-expiry` | `EXTERNAL/expiry` | [Let’s Encrypt DST Root CA X3 expiration](https://letsencrypt.org/docs/dst-root-ca-x3-expiration-september-2021/) |
| `pm10-flags-rate-limit` | `EXTERNAL/limit` | [PostHog feature-flags postmortem (Oct 2025)](https://posthog.com/handbook/company/post-mortems/2025-10-21-feature-flags-recurring-outages) |
| `pm11-account-shutdown` | `EXTERNAL/account` | [DigitalOcean customer shutdown update](https://www.digitalocean.com/blog/an-update-on-last-weeks-customer-shutdown-incident) |
| `pm12-embed-traffic-surge` | `EXTERNAL/traffic` | [Cal.com June 20 traffic surge](https://cal.com/blog/today-s-(june-20)-downtime-explained-root-cause-and-next-steps) |

Add a case the same way as train: seal its row in `../expected.yaml` and
its `facts.md` first, then the `bundle.json`.
