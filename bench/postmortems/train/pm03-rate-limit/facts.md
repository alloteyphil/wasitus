# pm03-rate-limit — observables only

Sealed before the bundle (ADR-0020). No root-cause narrative here.

## Shop (invented names)

- Services: `shopfront`, `assistant`, `llm-gateway` (all internal)
- External model host: `api.orionai.example` (provider name `orionai`)
- No change source configured for this reconstruction

## Window

- Incident window: `2026-03-25T14:15:00Z` … `2026-03-25T17:00:00Z`
- Lookback: 60 minutes
- Analysis `now`: `2026-03-25T17:30:00Z` (after the window)

## Timeline observables

- From about `14:15:20Z`, `llm-gateway` fails outbound calls to
  `api.orionai.example` with HTTP 429 and messages containing `RateLimited`
  / `Too many requests. Slow down.`
- `assistant` and `shopfront` show cascaded HTTP 502 failures wrapping the
  gateway’s 429 responses.
- Alert `LLM-gateway error rate` on `llm-gateway` fires around `14:18Z`
  (`state: firing`).
- No overlapping status-page incident recorded for `orionai` in this
  reconstruction (errors alone carry the class).
- Lookback (hour before the window): no error samples for these services.
- Traffic in the window: steady request rate with a high error share on
  `llm-gateway`, `assistant`, and `shopfront`. Recent baseline is healthy
  (errors near zero). No traffic surge (roughly 1x expected volume).

## Not in this facts card

Published root cause text from the label source stays out of this file and
out of the bundle messages beyond the error shapes above.
