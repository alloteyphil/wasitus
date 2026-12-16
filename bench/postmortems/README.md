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

Train cases list **cause-specific** `accept` values only (for example
`EXTERNAL/dependency`), so a different external cause scores `wrong-cause`
rather than `correct`.

## Train cases

| id | accept | label source |
|---|---|---|
| `pm01-provider-outage` | `EXTERNAL/dependency` | [Fastly 8 Jun 2021](https://www.fastly.com/blog/summary-of-june-8-outage) |
| `pm02-expired-cert` | `EXTERNAL/expiry` | [OpenTelemetry go.opentelemetry.io cert expiry](https://opentelemetry.io/blog/2025/go-opentelemetry-io-expired-certificate/) |
| `pm03-rate-limit` | `EXTERNAL/limit` | [OpenAI elevated 429s (25 Mar 2025)](https://status.openai.com/incidents/01JQ78FH8SGRMX71XJ9Q1PZDWW/write-up) |
| `pm04-account-suspended` | `EXTERNAL/account` | [Twilio billing incident (18 Jul 2013)](https://www.twilio.com/blog/2013/07/billing-incident-post-mortem-breakdown-analysis-and-root-cause.html) |
| `pm07-traffic-surge` | `EXTERNAL/traffic` | [TelemetryDeck Dec 2024 traffic spike](https://telemetrydeck.com/blog/incident-2024-12-10/) |
| `pm08-quota-throttle` | `EXTERNAL/limit` | [Google Cloud Filestore 429 (13 Sep 2022)](https://status.cloud.google.com/incidents/X8SNkK2BPyCrc1sveeiu) |
| `pm09-dns-lookup-failure` | `EXTERNAL/dependency` | [Cloudflare 1.1.1.1 lookup failures (4 Oct 2023)](https://blog.cloudflare.com/1-1-1-1-lookup-failures-on-october-4th-2023/) |

Held-out cases are listed in [`heldout/README.md`](heldout/README.md).

Bundles use invented sample/event ids and clocks that match `facts.md` (not
renamed lab `synthetic-S*` fixtures).
