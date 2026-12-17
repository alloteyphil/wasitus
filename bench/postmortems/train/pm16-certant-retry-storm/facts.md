# pm16-certant-retry-storm — observables only

Sealed before the bundle (ADR-0020). No root-cause narrative here.

## Shop (invented names)

- Services: `prompt-gateway`, `chat-ui` (internal)
- External provider host: `api.modelbroker.example` (provider `modelbroker`)
- Change source: a changes file is configured

## Window

- Incident window: `2026-06-19T21:45:00Z` … `2026-06-19T23:00:00Z`
- Lookback: 60 minutes
- Analysis `now`: `2026-06-19T23:30:00Z` (after the window)

## Timeline observables

- The changes file records a configuration change on `prompt-gateway` at
  `21:46:00Z` (change type `config`): “Set num_retries to 3 with zero
  backoff on prompt-gateway”.
- From about `21:48:10Z` through `22:50:50Z`, about 48 error samples are
  spread across the window:
  - `prompt-gateway` outbound calls to `api.modelbroker.example` return
    HTTP 429 TooManyRequests (“rate limit exceeded”) — repeated attempts
    arrive back-to-back.
  - `chat-ui` logs prompt failures wrapping the HTTP 429 (“rate limit
    exceeded”) as HTTP 502.
- Alert `Prompt-gateway 429 rate` on `prompt-gateway` fires around `21:52Z`
  (`state: firing`).
- Traffic: request volume on `prompt-gateway` rises to roughly 2.5–3x its
  7-day baseline for this time of day during the window and `chat-ui`
  follows; error counts in the window buckets are elevated. Baseline days
  are healthy with zero errors.
- No provider status-page incident appears in this reconstruction.

## Not in this facts card

Published root cause text from the label source stays out of this file.
