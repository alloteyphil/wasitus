# pm17-circleci-waf-rule — observables only

Sealed before the bundle (ADR-0020). Held-out: never used to tune rules.
No root-cause narrative here.

## Shop (invented names)

- Services: `edge-gateway`, `build-console`, `runner-api` (all internal)
- No third-party host in this reconstruction
- Change source: a changes file is configured

## Window

- Incident window: `2026-04-04T00:10:00Z` … `2026-04-04T02:00:00Z`
- Lookback: 60 minutes
- Analysis `now`: `2026-04-04T02:30:00Z` (after the window)

## Timeline observables

- The changes file records a configuration change on `edge-gateway` at
  `00:15:00Z` (change type `config`): “Applied WAF rule waf-4107 to
  edge-gateway”.
- From about `00:16:10Z` through `01:48:50Z`, about 42 error samples are
  spread across the window:
  - `build-console` makes outbound calls to internal host `edge-gateway`
    that receive HTTP 403 Forbidden (“request blocked by WAF rule
    waf-4107”).
  - `runner-api` makes outbound calls to internal host `edge-gateway` that
    receive the same HTTP 403 Forbidden response.
- Alert `Build-console error rate` on `build-console` fires around `00:20Z`
  (`state: firing`).
- Traffic: request volume stays near ~800 requests per 5-minute bucket
  (about 1x the 7-day baseline for this time of day). Error counts rise
  from `00:16Z`; there is no volume surge. Baseline days are healthy with
  zero errors.
- No status-page incident or external host appears in this reconstruction.

## Not in this facts card

Published root cause text from the label source stays out of this file.
