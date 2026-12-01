# Recorded Prometheus responses

Real `POST /api/v1/query_range` answers from the demo lab's Prometheus
(prom/prometheus v3.16.0, `make lab-up`), recorded on 1 Dec 2026 while
scenario S2 ran (`make scenario ID=S2 MINUTES=5`: mockpay outage from 10:31:43
to 10:36:43 UTC). Lab data only: service names and the lab's own alert rules.
`lab_test.go` replays them and checks that the client asks for exactly the
recorded query and range.

| File | Query | start → end (UTC), step |
|---|---|---|
| `lab-s2-alerts.json` | `ALERTS{alertstate="firing"}` | 10:29 → 10:50, 60s |
| `lab-s2-requests.json` | default requests query (`by (job)`) | 10:30 → 10:40, 300s |
| `lab-s2-errors.json` | default errors query (5xx) | 10:30 → 10:40, 300s |

Prometheus started at about 10:28, so the 10:25 traffic bucket has no data:
a real "missing bucket". To re-record, run the scenario again and use the same
form fields with `curl --data-urlencode`.
