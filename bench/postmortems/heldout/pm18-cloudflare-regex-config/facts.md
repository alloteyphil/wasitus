# pm18-cloudflare-regex-config — observables only

Sealed before the bundle (ADR-0020). Held-out: never used to tune rules.
No root-cause narrative here.

## Shop (invented names)

- An edge-network operator with services: `edge-proxy`, `dns-router`,
  `control-api` (all internal)
- No third-party host in this reconstruction
- Change source: a changes file is configured

## Window

- Incident window: `2026-07-02T13:40:00Z` … `2026-07-02T14:30:00Z`
- Lookback: 60 minutes
- Analysis `now`: `2026-07-02T15:00:00Z` (after the window)

## Timeline observables

- The changes file records a configuration change on `edge-proxy` at
  `13:41:00Z` (change type `config`): “Deployed firewall rule with regex
  pattern to edge-proxy”.
- From about `13:44:10Z` through `14:21:40Z`, about 64 error samples are
  spread across the window:
  - `edge-proxy` logs inbound HTTP 500s (“HTTP 500 InternalError: regex
    engine exhausted CPU budget”).
  - `dns-router` logs inbound HTTP 500s.
  - `control-api` logs inbound HTTP 502s (“edge config API unavailable:
    HTTP 502”).
- Alert `Edge-proxy error rate` on `edge-proxy` fires around `13:47Z`
  (`state: firing`).
- Traffic: request volume stays near ~1000 requests per 5-minute bucket
  (about 1x the 7-day baseline for this time of day). Error counts rise
  from `13:44Z`; there is no volume surge. Baseline days are healthy with
  zero errors.
- No status-page incident or external host appears in this reconstruction.

## Not in this facts card

Published root cause text from the label source stays out of this file.
