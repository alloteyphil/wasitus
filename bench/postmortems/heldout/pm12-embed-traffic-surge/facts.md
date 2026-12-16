# pm12-embed-traffic-surge — observables only

Sealed before the bundle (ADR-0020). Held-out: never used to tune rules.
No root-cause narrative here.

## Shop (invented names)

- Services: `embed-api`, `scheduler`, `web` (all internal)
- No third-party payment host in this reconstruction
- No change source configured

## Window

- Incident window: `2026-06-20T14:00:00Z` … `2026-06-20T16:00:00Z`
- Lookback: 60 minutes
- Analysis `now`: `2026-06-20T16:30:00Z` (after the window)

## Timeline observables

- From about `14:00Z`, request volume on `embed-api`, `scheduler`, and
  `web` rises to roughly **8–10×** the recent baseline through the window.
- Error counts stay near zero in traffic buckets (steady near-zero error
  rate while volume is high).
- No error samples recorded for these services in the window or lookback.
- Alert `Embed-api latency` on `embed-api` fires around `14:10Z`
  (`state: firing`) — latency, not error-rate.
- No status-page incident in this reconstruction.
- Baseline (days before): healthy request rate (~1/10 of the window),
  errors near zero.

## Not in this facts card

Published root cause text from the label source stays out of this file.
