# Held-out postmortem cases

Cases here are scored like `train/`, but they **must not** be used to tune
thresholds, fingerprint rules or verdict logic (ADR-0020, PLAN §5c). A
change motivated by the train scorecard is re-scored on held-out before it
is accepted.

| id | group | accept | label source |
|---|---|---|---|
| `pm05-cdn-outage` | standard | `EXTERNAL/dependency` | [Cloudflare 21 Jun 2022](https://blog.cloudflare.com/cloudflare-outage-on-june-21-2022/) |
| `pm06-root-ca-expiry` | standard | `EXTERNAL/expiry` | [Let’s Encrypt DST Root CA X3 expiration](https://letsencrypt.org/docs/dst-root-ca-x3-expiration-september-2021/) |
| `pm10-flags-rate-limit` | standard | `EXTERNAL/limit` | [PostHog feature-flags postmortem (Oct 2025)](https://posthog.com/handbook/company/post-mortems/2025-10-21-feature-flags-recurring-outages) |
| `pm11-account-shutdown` | standard | `EXTERNAL/account` | [DigitalOcean customer shutdown update](https://www.digitalocean.com/blog/an-update-on-last-weeks-customer-shutdown-incident) |
| `pm12-embed-traffic-surge` | standard | `EXTERNAL/traffic` | [Cal.com June 20 traffic surge](https://cal.com/blog/today-s-(june-20)-downtime-explained-root-cause-and-next-steps) |
| `pm17-circleci-waf-rule` | standard | `OUR_SIDE/change` | [CircleCI UI/build incident 4 Apr 2025](https://discuss.circleci.com/t/post-incident-report-april-4-2025-circleci-ui-loading-build-triggering-issues/53208) |
| `pm18-cloudflare-regex-config` | standard | `OUR_SIDE/change` | [Cloudflare outage of 2 Jul 2019](https://blog.cloudflare.com/details-of-the-cloudflare-outage-on-july-2-2019/) |
| `pm19-darshan-self-ddos` | ambiguous | `OUR_SIDE/change`, `EXTERNAL/traffic` | [Darshan self-DDoS](https://taillatency.net/posts/self-ddos.html) |
| `pm20-kameleo-unlimited-load` | ambiguous | `OUR_SIDE/change`, `EXTERNAL/traffic` | [Kameleo service disruption of 30 Apr 2025](https://kameleo.io/blog/post-mortem-what-caused-our-service-disruption-on-april-30-2025) |

Ambiguous held-out cases are scored as a separate group per
[ADR-0021](../../docs/adr/0021-ambiguous-postmortem-cases.md) and never used
to tune rules.

Add a case the same way as train: seal its row in `../expected.yaml` and
its `facts.md` first, then the `bundle.json`.
