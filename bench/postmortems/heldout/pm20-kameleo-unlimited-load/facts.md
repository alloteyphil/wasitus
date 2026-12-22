# pm20-kameleo-unlimited-load — observables only

Sealed before the bundle (ADR-0020). Held-out: never used to tune rules.
No root-cause narrative here.

## Shop (invented names)

- Services: `browser-api`, `session-pool` (all internal)
- No third-party host in this reconstruction
- Change source: a changes file is configured

## Window

- Incident window: `2026-04-30T10:00:00Z` … `2026-04-30T11:15:00Z`
- Lookback: 60 minutes
- Analysis `now`: `2026-04-30T11:45:00Z` (after the window)

## Timeline observables

- The changes file records a configuration change on `browser-api` at
  `09:58:00Z` (change type `config`): “Disabled request rate limits on
  browser-api for launch window”.
- From about `10:02:10Z` through `10:56:50Z`, about 36 error samples are
  spread across the window:
  - `browser-api` logs inbound HTTP 503s (“HTTP 503 ServiceUnavailable:
    session pool exhausted”).
  - `session-pool` logs inbound HTTP 503s (“HTTP 503 ServiceUnavailable:
    worker queue full”).
- Alert `Browser-api 503 rate` on `browser-api` fires around `10:06Z`
  (`state: firing`).
- Traffic: request volume on `browser-api` and `session-pool` rises to
  roughly 3–4x its 7-day baseline for this time of day during the window;
  window buckets carry elevated error counts. Baseline days are healthy
  with zero errors.
- No status-page incident or external host appears in this reconstruction.

## Not in this facts card

Published root cause text from the label source stays out of this file.
