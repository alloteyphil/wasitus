# pm13-medium-deploy-outage — observables only

Sealed before the bundle (ADR-0020). No root-cause narrative here.

## Shop (invented names)

- Services: `publisher`, `story-api`, `image-proxy` (all internal)
- No third-party payment host in this reconstruction
- Change source: a GitHub repository `storywire/publisher` is configured

## Window

- Incident window: `2026-07-11T16:05:00Z` … `2026-07-11T16:25:00Z`
- Lookback: 60 minutes
- Analysis `now`: `2026-07-11T17:00:00Z` (after the window)

## Timeline observables

- GitHub records a deployment on `publisher` at `16:07:00Z`
  (change type `deploy`, title “Deployed publisher v8.42.0 to production”).
- From about `16:10:05Z` through `16:14:50Z`, about 48 error samples are
  spread across the outage:
  - `publisher` logs inbound HTTP 500s with template render failures
    (“template render failed: HTTP 500 InternalError: template “story” not
    defined”).
  - `story-api` logs inbound HTTP 500s.
  - `image-proxy` logs inbound HTTP 502s wrapping a failed render call.
- Alert `Publisher error rate` on `publisher` fires around `16:11Z`
  (`state: firing`).
- Traffic: request volume stays near a normal ~420 requests per 5-minute
  bucket (about 1x the 7-day baseline for this time of day). Error counts
  rise during `16:10Z`–`16:15Z`; there is no volume surge. Baseline days
  are healthy with zero errors.
- No status-page incident or external host appears in this reconstruction.

## Not in this facts card

Published root cause text from the label source stays out of this file.
