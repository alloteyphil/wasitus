# pm09-dns-lookup-failure — observables only

Sealed before the bundle (ADR-0020). No root-cause narrative here.

## Shop (invented names)

- Services: `shopfront`, `checkout`, `pay-gateway` (all internal)
- External payment host: `api.paymesh.example` (provider `paymesh`)
- Public resolver used for outbound lookups: `resolver.skylookup.example`
  (provider `skylookup`)
- No change source configured

## Window

- Incident window: `2026-10-04T10:00:00Z` … `2026-10-04T12:00:00Z`
- Lookback: 60 minutes
- Analysis `now`: `2026-10-04T12:30:00Z` (after the window)

## Timeline observables

- From about `10:02:15Z`, `pay-gateway` fails outbound dials because DNS
  lookup of `api.paymesh.example` via `resolver.skylookup.example` fails
  (messages like `lookup api.paymesh.example on resolver.skylookup.example:53:
  no such host` / `dial tcp: lookup …: i/o timeout`).
- `checkout` and `shopfront` show cascaded HTTP 502 “provider unreachable”
  wrapping those lookup failures.
- Alert `Pay-gateway error rate` on `pay-gateway` fires around `10:05Z`
  (`state: firing`).
- Skylookup status page shows a **major** incident overlapping the window
  (title like “Public DNS lookups failing”), marked relevant, hosts
  `resolver.skylookup.example`.
- Lookback: no error samples.
- Traffic: normal volume, high error share; baseline healthy. No surge.

## Not in this facts card

Published root cause text from the label source stays out of this file.
