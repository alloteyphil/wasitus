# pm05-cdn-outage — observables only

Sealed before the bundle (ADR-0020). Held-out: never used to tune rules.
No root-cause narrative here.

## Shop (invented names)

- Services: `shopfront`, `assets`, `edge-proxy` (all internal)
- External CDN host: `cdn.swiftcdn.example` (provider name `swiftcdn`)
- No change source configured

## Window

- Incident window: `2026-06-21T06:27:00Z` … `2026-06-21T07:42:00Z`
- Lookback: 60 minutes
- Analysis `now`: `2026-06-21T08:15:00Z` (after the window)

## Timeline observables

- From about `06:27:10Z`, `edge-proxy` fails fetches to
  `cdn.swiftcdn.example` with HTTP 503 and messages naming the host
  (service unavailable / temporarily unavailable).
- `assets` and `shopfront` show cascaded HTTP 502 failures wrapping the
  proxy error.
- Alert `Edge-proxy error rate` on `edge-proxy` fires around `06:29Z`
  (`state: firing`).
- Swiftcdn’s status page shows a **major** incident overlapping the window
  (title like “CDN edge unavailable”), marked relevant, hosts
  `cdn.swiftcdn.example`.
- Lookback: no error samples.
- Traffic: steady volume, high error share; baseline healthy. No surge.

## Not in this facts card

Published root cause text from the label source stays out of this file.
