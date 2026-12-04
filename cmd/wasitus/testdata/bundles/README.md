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

Bundles recorded from the live lab come later; only bundles from our own
lab or the OpenTelemetry Demo go here (ADR-0002).

When a verdict change is intended, fix the `want` file by hand and say why
in the pull request. To rewrite the bundles themselves (after a format
change), run the producing tests with `WASITUS_WRITE_BUNDLES` set to this
directory's absolute path, then regenerate each `want` file and review the
diff:

```sh
WASITUS_WRITE_BUNDLES=$PWD/cmd/wasitus/testdata/bundles go test ./cmd/wasitus -count=1 \
  -run 'TestScenario$|TestBundleWithoutAnalysis|TestBundleRedactsAndStillMatches|TestBundleRecordsReplayMismatch|TestTimelineSigNozFailureIsPartial|TestPrometheusBadCredentials'
```
