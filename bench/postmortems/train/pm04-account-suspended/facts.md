# pm04-account-suspended — observables only

Sealed before the bundle (ADR-0020). No root-cause narrative here.

## Shop (invented names)

- Services: `shopfront`, `notify`, `sms-gateway` (all internal)
- External messaging host: `api.relayco.example` (provider name `relayco`)
- No change source configured for this reconstruction

## Window

- Incident window: `2026-07-18T11:30:00Z` … `2026-07-18T14:00:00Z`
- Lookback: 60 minutes
- Analysis `now`: `2026-07-18T15:00:00Z` (after the window)

## Timeline observables

- From about `11:30:15Z`, `sms-gateway` fails outbound calls to
  `api.relayco.example` with HTTP 402 and messages containing
  `AccountSuspended` / `This account is suspended because an invoice is
  overdue. Contact billing.`
- `notify` and `shopfront` show cascaded HTTP 502 failures wrapping the
  gateway’s 402 responses.
- Alert `SMS-gateway error rate` on `sms-gateway` fires around `11:33Z`
  (`state: firing`).
- No overlapping status-page incident recorded for `relayco` in this
  reconstruction.
- Lookback: no error samples.
- Traffic: normal volume, high error share on the three services; baseline
  healthy. No surge.

## Not in this facts card

Published root cause text from the label source stays out of this file.
