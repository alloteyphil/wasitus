# pm08-quota-throttle — observables only

Sealed before the bundle (ADR-0020). No root-cause narrative here.

## Shop (invented names)

- Services: `control-plane`, `filer-agent`, `ops-console` (all internal)
- External storage API host: `api.filestore.cloud.example` (provider `nimbusfs`)
- No change source configured

## Window

- Incident window: `2026-09-13T14:30:00Z` … `2026-09-13T17:45:00Z`
- Lookback: 60 minutes
- Analysis `now`: `2026-09-13T18:15:00Z` (after the window)

## Timeline observables

- From about `14:38:10Z`, `filer-agent` fails outbound List/Get calls to
  `api.filestore.cloud.example` with HTTP 429 and messages containing
  `QuotaExceeded` / `Too many requests` / `rate limit`.
- `control-plane` and `ops-console` show cascaded HTTP 502 failures wrapping
  those 429 responses.
- Alert `Filer-agent error rate` on `filer-agent` fires around `14:41Z`
  (`state: firing`).
- Nimbusfs status page shows a **major** incident overlapping the window
  (title like “Filestore list API throttled”), marked relevant, hosts
  `api.filestore.cloud.example`.
- Lookback: no error samples.
- Traffic: normal volume, high error share on the three services; baseline
  healthy. No surge.

## Not in this facts card

Published root cause text from the label source stays out of this file.
