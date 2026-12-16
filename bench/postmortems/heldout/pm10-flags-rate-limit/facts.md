# pm10-flags-rate-limit — observables only

Sealed before the bundle (ADR-0020). Held-out: never used to tune rules.
No root-cause narrative here.

## Shop (invented names)

- Services: `shopfront`, `experiment`, `flags-client` (all internal)
- External flags host: `flags.featurekit.example` (provider `featurekit`)
- No change source configured

## Window

- Incident window: `2026-10-24T18:00:00Z` … `2026-10-24T19:15:00Z`
- Lookback: 60 minutes
- Analysis `now`: `2026-10-24T19:45:00Z` (after the window)

## Timeline observables

- From about `18:01:05Z`, `flags-client` fails outbound calls to
  `flags.featurekit.example` with HTTP 429 and messages containing
  `RateLimited` / `Too many requests`.
- `experiment` and `shopfront` show cascaded HTTP 502 failures wrapping
  those 429 responses.
- Alert `Flags-client error rate` on `flags-client` fires around `18:04Z`
  (`state: firing`).
- No status-page update recorded for this reconstruction (rapid window).
- Lookback: no error samples.
- Traffic: normal volume, high error share; baseline healthy. No surge.

## Not in this facts card

Published root cause text from the label source stays out of this file.
