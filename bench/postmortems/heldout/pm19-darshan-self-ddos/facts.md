# pm19-darshan-self-ddos — observables only

Sealed before the bundle (ADR-0020). Held-out: never used to tune rules.
No root-cause narrative here.

## Shop (invented names)

- Services: `mobile-api`, `gateway-edge`, `ledger-db` (all internal)
- No third-party host in this reconstruction
- Change source: a changes file is configured

## Window

- Incident window: `2026-09-03T14:00:00Z` … `2026-09-03T14:45:00Z`
- Lookback: 60 minutes
- Analysis `now`: `2026-09-03T15:15:00Z` (after the window)

## Timeline observables

- The changes file records an infrastructure change on `ledger-db` at
  `14:01:00Z` (change type `infra`): “Planned failover of ledger-db
  primary to replica”.
- At about `14:02:10Z` writes begin failing for roughly 20 seconds.
- Request volume on `mobile-api` and `gateway-edge` then climbs to about
  4x its 7-day baseline by `14:03Z` and about 11x by `14:06Z`. Health
  checks time out, and `gateway-edge` returns intermittent HTTP 503s.
  Volume returns to normal around `14:41Z`.
- From about `14:02:10Z` through `14:40:55Z`, about 60 error samples are
  spread across the window:
  - `mobile-api` logs internal calls to `ledger-db` timing out, and
    inbound HTTP 503s (“HTTP 503 ServiceUnavailable: request queue full”).
  - `gateway-edge` logs inbound HTTP 503s (“HTTP 503 ServiceUnavailable:
    upstream mobile-api timed out”).
  - `ledger-db` logs write-ahead log flush deadline failures.
- Alert `Mobile-api health check latency` on `mobile-api` fires around
  `14:07Z` (`state: firing`).
- Traffic: window buckets show the 4x–11x volume rise with elevated error
  counts. Baseline days are healthy with zero errors.
- No status-page incident or external host appears in this reconstruction.

## Not in this facts card

Published root cause text from the label source stays out of this file.
