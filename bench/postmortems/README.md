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
| `heldout/` | Same shape later; never used to tune rules |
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

Needs `jq`. No network, no lab, no config file.

| score | meaning |
|---|---|
| correct | replay matches an `accept` entry (`SIDE/cause` preferred; bare `SIDE` only if listed) |
| abstained | `UNKNOWN` or empty |
| wrong-cause | right side, but cause not in `accept` |
| wrong-side | opposite side |

Train cases list **cause-specific** `accept` values only (for example
`EXTERNAL/dependency`), so a different external cause scores `wrong-cause`
rather than `correct`.

## First train cases

| id | accept | label source |
|---|---|---|
| `pm01-provider-outage` | `EXTERNAL/dependency` | [Fastly 8 Jun 2021](https://www.fastly.com/blog/summary-of-june-8-outage) |
| `pm02-expired-cert` | `EXTERNAL/expiry` | [OpenTelemetry go.opentelemetry.io cert expiry](https://opentelemetry.io/blog/2025/go-opentelemetry-io-expired-certificate/) |

Bundles use invented sample/event ids and clocks that match `facts.md` (not
renamed `synthetic-S2` / `synthetic-S5` fixtures).
