# pm02-expired-cert — observables only

Sealed before the bundle (ADR-0020). No root-cause narrative here.

## Shop (invented names)

- Services: `shopfront`, `checkout`, `pay-gateway` (all internal)
- External payment host: `api.payco.example:8443` (provider name `payco`)
- No change source configured
- Expiry checks configured for `api.payco.example:8443`

## Window

- Incident window: `2026-03-16T14:00:00Z` … `2026-03-16T14:30:00Z`
- Lookback: 60 minutes
- Analysis `now`: `2026-03-16T14:25:00Z` (window reaches now)

## Timeline observables

- From about `14:00:10Z`, `pay-gateway` cannot complete TLS to
  `https://api.payco.example:8443/...` with messages containing
  `tls: failed to verify certificate` and `x509: certificate has expired
  or is not yet valid` (current time after the cert’s not-after).
- `checkout` and `shopfront` show cascaded HTTP 502 “provider unreachable”
  errors wrapping that TLS failure.
- Alert `Pay-gateway error rate` on `pay-gateway` fires around `14:02Z`
  (`state: firing`).
- Expiry finding: certificate subject `api.payco.example:8443`, expired
  `2026-03-15T00:00:00Z`, checked at analysis `now` (`14:25Z`).
- Lookback: no error samples.
- Traffic: normal volume, high error share on the three services; baseline
  healthy. No surge.
- TLS error text uses the window’s clock (`2026-03-16T14:00:10Z` after the
  cert’s not-after), not a leftover lab timestamp.

## Not in this facts card

Published root cause text from the label source stays out of this file.
