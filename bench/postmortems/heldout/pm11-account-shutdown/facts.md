# pm11-account-shutdown — observables only

Sealed before the bundle (ADR-0020). Held-out: never used to tune rules.
No root-cause narrative here.

## Shop (invented names)

- Services: `shopfront`, `billing-bridge`, `cloud-agent` (all internal)
- External cloud API host: `api.dropletcloud.example` (provider `dropletcloud`)
- No change source configured

## Window

- Incident window: `2026-05-29T14:00:00Z` … `2026-05-29T18:00:00Z`
- Lookback: 60 minutes
- Analysis `now`: `2026-05-29T18:30:00Z` (after the window)

## Timeline observables

- From about `14:05:20Z`, `cloud-agent` fails outbound calls to
  `api.dropletcloud.example` with HTTP 402 and messages containing
  `AccountSuspended` / `This account is suspended` / `account is suspended`.
- `billing-bridge` and `shopfront` show cascaded HTTP 502 failures wrapping
  those 402 responses.
- Alert `Cloud-agent error rate` on `cloud-agent` fires around `14:08Z`
  (`state: firing`).
- No overlapping status-page incident in this reconstruction.
- Lookback: no error samples.
- Traffic: normal volume, high error share; baseline healthy. No surge.

## Not in this facts card

Published root cause text from the label source stays out of this file.
