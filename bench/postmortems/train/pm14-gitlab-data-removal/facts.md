# pm14-gitlab-data-removal — observables only

Sealed before the bundle (ADR-0020). No root-cause narrative here.

## Shop (invented names)

- Services: `repo-api`, `repo-db`, `web-console` (all internal)
- No third-party host in this reconstruction
- Change source: a changes file is configured

## Window

- Incident window: `2026-08-19T21:55:00Z` … `2026-08-19T22:40:00Z`
- Lookback: 60 minutes
- Analysis `now`: `2026-08-19T23:00:00Z` (after the window)

## Timeline observables

- The changes file records a maintenance change on `repo-api` at
  `21:47:00Z` (change type `config`): “Maintenance: clear primary data
  directory on repo-db (job run from repo-api)”.
- From about `21:58:15Z` through `22:30:45Z`, about 32 error samples are
  spread across the window:
  - `repo-api` makes outbound calls to internal host `repo-db` that fail
    with “could not read repository: connection refused”.
  - `web-console` logs inbound HTTP 502s wrapping “could not load repository:
    HTTP 502 RepoApiFailed: upstream repo-api returned HTTP 502”.
- Alert `Repo-api error rate` on `repo-api` fires around `22:01Z`
  (`state: firing`).
- Traffic: request volume stays near ~300 requests per 5-minute bucket
  (about 1x the 7-day baseline for this time of day). Error counts rise
  from `21:58Z`; there is no volume surge. Baseline days are healthy with
  zero errors.
- No status-page incident or external host appears in this reconstruction.

## Not in this facts card

Published root cause text from the label source stays out of this file.
