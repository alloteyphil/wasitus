# pm07-traffic-surge — observables only

Sealed before the bundle (ADR-0020). No root-cause narrative here.

## Shop (invented names)

- Services: `ingest-api`, `dashboard`, `queue-worker` (all internal)
- No third-party payment host in this reconstruction
- No change source configured

## Window

- Incident window: `2026-12-10T10:00:00Z` … `2026-12-10T13:00:00Z`
- Lookback: 60 minutes
- Analysis `now`: `2026-12-10T13:30:00Z` (after the window)

## Timeline observables

- From about `10:00Z`, request volume on `ingest-api`, `dashboard`, and
  `queue-worker` rises to roughly **10×** the recent baseline, lasting
  through the window.
- Error counts stay near zero in traffic buckets (steady near-zero error
  rate while volume is high).
- No error samples recorded for these services in the window or lookback.
- Alert `Ingest-api latency` on `ingest-api` fires around `10:12Z`
  (`state: firing`) — latency, not error-rate.
- No status-page incident in this reconstruction.
- Baseline (days before): healthy request rate (~1/10 of the window),
  errors near zero.

## Not in this facts card

Published root cause text from the label source stays out of this file.
