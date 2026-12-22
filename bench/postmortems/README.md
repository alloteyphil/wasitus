# Bench: public postmortem fixtures

Second source for the v0.3 real-incident scorecard ([PLAN §5c](../../docs/PLAN.md),
[ADR-0020](../../docs/adr/0020-postmortem-fixtures.md)).

Each case is a hand-built [evidence bundle](../../docs/adr/0017-evidence-bundles.md)
shaped from observables consistent with a published cause class (not a
line-by-line reconstruction of that postmortem’s timeline). Telemetry uses
invented names; `expected.yaml` cites the real write-up only as the
**label source**.

These bundles are **not** under `cmd/wasitus/testdata/bundles/`: CI must not
assert a gold verdict here (abstaining is a valid scorecard outcome).

## Layout

| Path | Role |
|---|---|
| `expected.yaml` | Sealed labels (`side`, `accept`, `source_url`) for every case |
| `train/<id>/facts.md` | Observables only — sealed before the bundle |
| `train/<id>/bundle.json` | Evidence bundle for `wasitus replay` |
| `heldout/` | Same shape; never used to tune rules |
| `score.sh` | Replay every case; write `results/scorecard.md` |
| `results/` | Committed scorecards |

## Add a case

1. Add a row to `expected.yaml` (`set: train` or `heldout`) and write
   `facts.md`. Commit those before the bundle.
2. Build `bundle.json` from the facts (events, error samples, traffic, and
   any status-page / expiry / probe inputs the facts name). Invented service
   and provider names only.
3. Check decode and replay: `wasitus replay --format json path/to/bundle.json`
4. Run `./score.sh`. Do **not** edit the label or the bundle to improve the
   score. Record the scorecard under `results/`.

## Score

```sh
go build -o wasitus ./cmd/wasitus
bench/postmortems/score.sh
# writes results/scorecard.md and results/<id>.json
```

Needs `jq`, `ruby` (to read `expected.yaml`) and `python3` (to total the
scorecard). No network, no lab, no config file.

The first line of `results/scorecard.md` records the commit the binary was
built from and the minute it ran, so re-running changes that line even when
every verdict is identical. The rows are the record; the header is not
meant to be byte-stable.

| score | meaning |
|---|---|
| correct | replay matches an `accept` entry (`SIDE/cause` preferred; bare `SIDE` only if listed) |
| abstained | `UNKNOWN` or empty |
| wrong-cause | right side, but cause not in `accept` |
| wrong-side | opposite side |
| accepted | ambiguous case: replay matches one of its defensible `accept` verdicts |
| outside-accept | ambiguous case: verdict is not in its defensible `accept` list |

Train and held-out cases list **cause-specific** `accept` values only (for
example `EXTERNAL/dependency`), so a different external cause scores
`wrong-cause` rather than `correct`.

Cases marked `ambiguous: true` in `expected.yaml` are a separate group
([ADR-0021](../../docs/adr/0021-ambiguous-postmortem-cases.md)). They use
`accepted`, `abstained` or `outside-accept` and are excluded from the
train/held-out totals.

## Train cases

| id | group | accept | label source |
|---|---|---|---|
| `pm01-provider-outage` | standard | `EXTERNAL/dependency` | [Fastly 8 Jun 2021](https://www.fastly.com/blog/summary-of-june-8-outage) |
| `pm02-expired-cert` | standard | `EXTERNAL/expiry` | [OpenTelemetry go.opentelemetry.io cert expiry](https://opentelemetry.io/blog/2025/go-opentelemetry-io-expired-certificate/) |
| `pm03-rate-limit` | standard | `EXTERNAL/limit` | [OpenAI elevated 429s (25 Mar 2025)](https://status.openai.com/incidents/01JQ78FH8SGRMX71XJ9Q1PZDWW/write-up) |
| `pm04-account-suspended` | standard | `EXTERNAL/account` | [Twilio billing incident (18 Jul 2013)](https://www.twilio.com/blog/2013/07/billing-incident-post-mortem-breakdown-analysis-and-root-cause.html) |
| `pm07-traffic-surge` | standard | `EXTERNAL/traffic` | [TelemetryDeck Dec 2024 traffic spike](https://telemetrydeck.com/blog/incident-2024-12-10/) |
| `pm08-quota-throttle` | standard | `EXTERNAL/limit` | [Google Cloud Filestore 429 (13 Sep 2022)](https://status.cloud.google.com/incidents/X8SNkK2BPyCrc1sveeiu) |
| `pm09-dns-lookup-failure` | standard | `EXTERNAL/dependency` | [Cloudflare 1.1.1.1 lookup failures (4 Oct 2023)](https://blog.cloudflare.com/1-1-1-1-lookup-failures-on-october-4th-2023/) |
| `pm13-medium-deploy-outage` | standard | `OUR_SIDE/change` | [Medium outage of 11 Jul 2017](https://medium.com/postmortems/draft-for-the-public-postmortem-for-outage-of-july-11th-2017-8190e503df7d) |
| `pm14-gitlab-data-removal` | standard | `OUR_SIDE/change` | [GitLab database outage of 31 Jan 2017](https://about.gitlab.com/blog/2017/02/10/postmortem-of-database-outage-of-january-31/) |
| `pm15-npm-config-outage` | standard | `OUR_SIDE/change` | [npm outage of 28 Jan 2014](https://blog.npmjs.org/post/74949623024/2014-01-28-outage-postmortem) |
| `pm16-certant-retry-storm` | ambiguous | `EXTERNAL/limit`, `OUR_SIDE/change` | [Certant instant-retry 429 storm](https://certant.ai/blog/three-instant-retries-turned-one-rate-limit-into-an-overnight-429-storm) |

Held-out cases are listed in [`heldout/README.md`](heldout/README.md).

Bundles use invented sample/event ids and clocks that match `facts.md` (not
renamed lab `synthetic-S*` fixtures).
