# pm15-npm-config-outage — observables only

Sealed before the bundle (ADR-0020). No root-cause narrative here.

## Shop (invented names)

- Services: `package-api`, `edge-router`, `storage-mirror` (all internal)
- No third-party host in this reconstruction
- Change source: a changes file is configured

## Window

- Incident window: `2026-01-28T08:10:00Z` … `2026-01-28T09:00:00Z`
- Lookback: 60 minutes
- Analysis `now`: `2026-01-28T09:30:00Z` (after the window)

## Timeline observables

- The changes file records a configuration change on `edge-router` at
  `08:12:00Z` (change type `config`): “Updated VCL routing table on
  edge-router (tarball route to legacy pool)”.
- From about `08:15:10Z` through `08:52:50Z`, about 56 error samples are
  spread across the window:
  - `edge-router` logs inbound HTTP 403s (“request blocked: HTTP 403
    Forbidden: route table mismatch”).
  - `package-api` logs inbound HTTP 502s wrapping the rejected route.
  - `storage-mirror` logs inbound HTTP 403s from the legacy route.
- Alert `Edge-router error rate` on `edge-router` fires around `08:17Z`
  (`state: firing`).
- Traffic: request volume stays near ~600 requests per 5-minute bucket
  (about 1x the 7-day baseline for this time of day). Error counts rise
  from `08:15Z`; there is no volume surge. Baseline days are healthy with
  zero errors.
- No status-page incident or external host appears in this reconstruction.

## Not in this facts card

Published root cause text from the label source stays out of this file.
