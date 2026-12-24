# Recorded Loki responses

Real `GET /loki/api/v1/query_range` answers from Grafana Loki 3.7.11, recorded
on 24 Dec 2026. The lab's services ran with mockpay on one machine and sent
their logs straight to Loki's OTLP endpoint. Lab data only: service names,
messages and made-up trace IDs. `lab_test.go` replays them and checks that the
client asks for exactly the recorded query and range.

| File | What | start → end (UTC) |
|---|---|---|
| `lab-s2-errors.json` | default query, mockpay in `outage` mode (as in S2) | 01:15:51 → 01:15:55 |
| `lab-s3-errors.json` | default query, mockpay in `suspended` mode (as in S3) | 01:16:01 → 01:16:05 |
| `formats.json` | JSON, logfmt and plain lines, and structured metadata, sent to `/loki/api/v1/push` | 01:16:30 → 01:16:31 |
| `metric.json` | a metric query, which is not usable | 01:15:51 → 01:15:55 |

In `lab-s2-errors.json` one of the 11 failed calls is a timeout whose message
names mockpay as `127.0.0.1:8090`, because everything ran on one machine. A
loopback address counts as ours, so those 3 logs are classed `code`.

Two pushed lines are missing from `formats.json` on purpose: Loki gave no error
level to `just a line`, nor to an `ERROR` wrapped in terminal colours.

To re-record, start Loki, run the lab's services with
`OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:3100/otlp`, switch mockpay's mode,
and ask with the parameters above plus `limit=5000&direction=forward`. The end
is 1 ns after the time shown, because Loki leaves it out.
