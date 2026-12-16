# pm06-root-ca-expiry — observables only

Sealed before the bundle (ADR-0020). Held-out: never used to tune rules.
No root-cause narrative here.

## Shop (invented names)

- Services: `shopfront`, `checkout`, `pay-gateway` (all internal)
- External payment host: `api.vaultpay.example:443` (provider name `vaultpay`)
- No change source configured
- Expiry checks configured for `api.vaultpay.example:443`

## Window

- Incident window: `2026-09-30T00:00:00Z` … `2026-09-30T00:45:00Z`
- Lookback: 60 minutes
- Analysis `now`: `2026-09-30T00:40:00Z` (window reaches now)

## Timeline observables

- From about `00:00:12Z`, `pay-gateway` cannot complete TLS to
  `https://api.vaultpay.example:443/...` with messages containing
  `tls: failed to verify certificate` and `x509: certificate has expired
  or is not yet valid` (current time after the cert’s not-after).
- `checkout` and `shopfront` show cascaded HTTP 502 “provider unreachable”
  errors wrapping that TLS failure.
- Alert `Pay-gateway error rate` on `pay-gateway` fires around `00:03Z`
  (`state: firing`).
- Expiry finding: certificate subject `api.vaultpay.example:443`, expired
  `2026-09-30T00:00:00Z`, checked at analysis `now` (`00:40Z`).
- Lookback: no error samples.
- Traffic: normal volume, high error share; baseline healthy. No surge.
- TLS error text uses the window’s clock (`2026-09-30T00:00:12Z` after the
  cert’s not-after).

## Not in this facts card

Published root cause text from the label source stays out of this file.
