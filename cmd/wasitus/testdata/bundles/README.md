# Evidence bundle fixtures

`TestBundleFixtures` replays every `NAME.json` here and checks the verdict
against `NAME.want.json` (ADR-0017 decision 6):

```json
{"verdict": {"side": "OUR_SIDE", "cause": "change", "confidence": "high", "change_id": "…"}, "replay_matches": true}
```

`verdict` is what replay must give (`null`: the run did no analysis);
`replay_matches` is what the bundle itself records (`false`: its redacted
inputs already gave another verdict when it was written, so `verdict` is
the `replayed` one).

| Bundles | Where from |
|---|---|
| `synthetic-S1` … `synthetic-S8` | the scenario tests (docs/SCENARIOS.md) against their fake servers |
| `no-analysis` | `TestBundleWithoutAnalysis`: a changes file only |
| `redacted` | `TestBundleRedactsAndStillMatches`: emails, a card and a phone number redacted from the messages, verdict unchanged |
| `mismatch` | `TestBundleRecordsReplayMismatch`: a user rule that redaction defeats |
| `signoz-unauthorized` | `TestTimelineSigNozFailureIsPartial`: errors and traffic failed (`failed` source states) |
| `prometheus-unauthorized` | `TestPrometheusBadCredentials`: no error source, traffic failed |
| `bench-homepage-flood-r1` | OpenTelemetry Demo bench pass 2, homepage-flood.r1 (ADR-0019): a surge carried by `frontend` and `frontend-proxy`, `EXTERNAL / traffic` (medium) |
| `bench-pass1-payment-failure` | OpenTelemetry Demo bench pass 1, payment-failure (ADR-0019): a lone `flagd` spike while every service grew about 2x; without the surge share it was `EXTERNAL / traffic`, the wrong side |

Only bundles from our own lab or the OpenTelemetry Demo go here (ADR-0002).

The two `bench-` bundles were recorded before ADR-0019, when the SigNoz
collector still returned zero-filled buckets where nothing was observed.
Their `traffic_queries` were then filtered the way the collector records
traffic since (each bucket in which no service had a request or an error
left out), with:

```sh
jq -c '.traffic_queries |= map(. as $q
  | ([$q.buckets[]?[] | select(.requests > 0 or .errors > 0) | .start] | unique) as $seen
  | .buckets |= (with_entries(.value |= map(select(.start as $s | $seen | index($s))))
                | with_entries(select(.value | length > 0))))' IN.json > OUT.json
```

Everything else is as recorded, including the verdict they recorded then
(`UNKNOWN`, before this rule).

When a verdict change is intended, fix the `want` file by hand and say why
in the pull request. To rewrite the bundles themselves (after a format
change), run the producing tests with `WASITUS_WRITE_BUNDLES` set to this
directory's absolute path, then regenerate each `want` file and review the
diff:

```sh
WASITUS_WRITE_BUNDLES=$PWD/cmd/wasitus/testdata/bundles go test ./cmd/wasitus -count=1 \
  -run 'TestScenario$|TestBundleWithoutAnalysis|TestBundleRedactsAndStillMatches|TestBundleRecordsReplayMismatch|TestTimelineSigNozFailureIsPartial|TestPrometheusBadCredentials'
```
