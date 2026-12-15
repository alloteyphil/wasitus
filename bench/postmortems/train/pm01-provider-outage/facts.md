# pm01-provider-outage — observables only

Sealed before the bundle (ADR-0020). No root-cause narrative here.

## Shop (invented names)

- Services: `shopfront`, `checkout`, `pay-gateway` (all internal)
- External payment host: `api.payco.example` (provider name `payco`)
- No change source configured for this reconstruction

## Window

- Incident window: `2026-06-08T15:45:00Z` … `2026-06-08T16:15:00Z`
- Lookback: 60 minutes
- Analysis `now`: `2026-06-08T17:00:00Z` (after the window)

## Timeline observables

- From about `15:45:10Z`, `pay-gateway` fails calls to `api.payco.example`
  with HTTP 503 and messages naming the host (service unavailable /
  temporarily unavailable).
- `checkout` and `shopfront` show cascaded HTTP 502 payment failures that
  wrap the pay-gateway error.
- Alert `Pay-gateway error rate` on `pay-gateway` fires around `15:47Z`
  (`state: firing`).
- Payco’s status page shows a **major** incident overlapping the window
  (title like “Payments API unavailable”), marked relevant, hosts
  `api.payco.example`.
- Lookback (hour before the window): no error samples for these services.
- Traffic in the window: steady request rate with a high error share on
  `pay-gateway`, `checkout`, and `shopfront`. Recent baseline (days before)
  is healthy (errors near zero at a normal request rate). No traffic surge
  (roughly 1x expected volume).

## Not in this facts card

Published root cause text from the label source stays out of this file and
out of the bundle messages beyond the error shapes above.
